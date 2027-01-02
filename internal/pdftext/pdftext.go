// Package pdftext 抽取 PDF 文本层（PDFium，webassembly 内嵌运行时）。
//
// 在进程内抽取文本，不依赖外部解释器。
// 用于入队预检（页数与语言抽样）与拼写校准：原文本层是干净参照。
//
// 文本抽取遵循以下规范：
//   - 逐页抽取后以 "\n" 连接；
//   - 连字码点还原（ﬀ→ff 等 7 条；pdfium 通常直接输出展开字形，此处
//     为其它字体兜底）；
//   - "组合删除符+等号"（U+0338=）归一为 ≠；
//   - pdfium 特有差异归一：行尾 \r\n → \n；行尾断词被 pdfium 合并并以
//     U+FFFE 标记，还原为 "-\n"（供 repair 包的
//     断词校准遵循既有规则）。
package pdftext

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/enums"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/structs"
	"github.com/klippa-app/go-pdfium/webassembly"
)

var (
	poolOnce sync.Once
	pool     pdfium.Pool
	poolErr  error
)

func ensurePool() error {
	poolOnce.Do(func() {
		pool, poolErr = webassembly.Init(webassembly.Config{
			MinIdle:  1, // 常驻一个 worker，首次调用免冷启动
			MaxIdle:  1,
			MaxTotal: 2,
			// 打包版是 windowsgui 子系统：进程没有控制台句柄，WASI 默认
			// 挂接 os.Stdout/os.Stderr 会因句柄无效导致模块实例化失败
			//（GetFileType /dev/stdout: The handle is invalid），语言预检、
			// 页数预检与拼写校准在打包版全部失效。pdfium 自身的日志输出
			// 并不需要，丢弃即可。
			Stdout: io.Discard,
			Stderr: io.Discard,
		})
	})
	return poolErr
}

// withDocument 初始化 PDFium WASM 实例池并打开指定 PDF，把句柄与总页数传给回调后自动清理资源。
func withDocument(pdfPath string, fn func(instance pdfium.Pdfium, doc references.FPDF_DOCUMENT, pageCount int) error) error {
	if err := ensurePool(); err != nil {
		return err
	}
	pdfBytes, err := os.ReadFile(pdfPath)
	if err != nil {
		return err
	}
	instance, err := pool.GetInstance(2 * time.Minute)
	if err != nil {
		return err
	}
	defer instance.Close()
	doc, err := instance.OpenDocument(&requests.OpenDocument{File: &pdfBytes})
	if err != nil {
		return err
	}
	defer instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
	count, err := instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return err
	}
	return fn(instance, doc.Document, count.PageCount)
}

// extractPageText 抽取单页 PDF 的原生文本层内容；若该页无字符则返回空串。
func extractPageText(instance pdfium.Pdfium, doc references.FPDF_DOCUMENT, idx int) (string, error) {
	page, err := instance.FPDF_LoadPage(&requests.FPDF_LoadPage{Document: doc, Index: idx})
	if err != nil {
		return "", err
	}
	defer instance.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: page.Page})
	textPage, err := instance.FPDFText_LoadPage(&requests.FPDFText_LoadPage{
		Page: requests.Page{ByReference: &page.Page},
	})
	if err != nil {
		return "", err
	}
	defer instance.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: textPage.TextPage})
	nChars, err := instance.FPDFText_CountChars(&requests.FPDFText_CountChars{TextPage: textPage.TextPage})
	if err != nil {
		return "", err
	}
	if nChars.Count <= 0 {
		return "", nil
	}
	got, err := instance.FPDFText_GetText(&requests.FPDFText_GetText{
		TextPage: textPage.TextPage, StartIndex: 0, Count: nChars.Count,
	})
	if err != nil {
		return "", err
	}
	return got.Text, nil
}

// normalizePageText 按包规范清洗单页文本：统一换行、还原连字、替换 U+0338= 为 ≠，并还原 U+FFFE 断词。
func normalizePageText(text string) string {
	// pdfium 行尾为 \r\n；统一为 \n
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	// 连字码点还原；CM 字体还会把 ≠ 映射为"组合删除符+等号"，一并归一
	text = ligatures.Replace(text)
	text = strings.ReplaceAll(text, "\u0338=", "\u2260")
	// pdfium 的行尾断词合并标记还原为 "-\n"
	text = strings.ReplaceAll(text, "\uFFFE", "-\n")
	return text
}

func normalizeText(pages []string) string {
	return normalizePageText(strings.Join(pages, "\n"))
}

// PageCount 返回 PDF 页数。不依赖文本层：扫描件同样可数。
// 供超限预检使用（MinerU 单次解析 ≤200 页 / ≤200MB）。
func PageCount(pdfPath string) (int, error) {
	var pages int
	err := withDocument(pdfPath, func(_ pdfium.Pdfium, _ references.FPDF_DOCUMENT, pageCount int) error {
		pages = pageCount
		return nil
	})
	return pages, err
}

// IsScannedPDF 通过检测前 8 页是否存在覆盖页内面积 ≥ 70% 的全页光栅图像（且缺乏显著可见原生文本层），
// 判定 PDF 是否为扫描件（含内嵌 OCR 隐藏文本层的扫描件）。当抽样页中至少 50% 符合扫描页特征时返回 true。
// 用途：扫描件的内嵌 OCR 文本层往往噪声较高，管线据此自动关闭词级拼写校准防反向污染。
func IsScannedPDF(pdfPath string) (bool, error) {
	scanned := false
	err := withDocument(pdfPath, func(instance pdfium.Pdfium, doc references.FPDF_DOCUMENT, pageCount int) error {
		scanned = inspectScannedPages(instance, doc, pageCount)
		return nil
	})
	return scanned, err
}

// ExtractTextForRepair 在单次打开文档内同时抽取全篇文本层与执行前 8 页扫描件判定，
// 供校准流水线复用，避免同一份 PDF 两次建库读盘。
func ExtractTextForRepair(pdfPath string) (string, bool, error) {
	var pages []string
	var scanned bool
	err := withDocument(pdfPath, func(instance pdfium.Pdfium, doc references.FPDF_DOCUMENT, pageCount int) error {
		var extractErr error
		pages, extractErr = extractAllPages(instance, doc, pageCount)
		if extractErr != nil {
			return extractErr
		}
		scanned = inspectScannedPages(instance, doc, pageCount)
		return nil
	})
	if err != nil {
		return "", false, err
	}
	return normalizeText(pages), scanned, nil
}

// extractAllPages 逐页抽取文本层并按统一规则归一化，返回按页序的文本切片。
func extractAllPages(instance pdfium.Pdfium, doc references.FPDF_DOCUMENT, pageCount int) ([]string, error) {
	raw := make([]string, pageCount)
	for i := 0; i < pageCount; i++ {
		txt, err := extractPageText(instance, doc, i)
		if err != nil {
			return nil, err
		}
		raw[i] = normalizePageText(txt)
	}
	return raw, nil
}

const maxFormObjScanDepth = 4

// inspectScannedPages 检查前 8 页（不足则全部）：某页存在覆盖面积 ≥ 70% 页面的光栅图像、
// 且未被后续不透明全页光栅图遮挡的可见文本对象少于 15 个时计为扫描页；抽样页中至少半数符合即判为扫描件。
// 页面边界通过 FPDF_GetPageBoundingBox 获取（位于未旋转页面用户坐标系，天然兼容 /Rotate 90°/270°
// 与非零 MediaBox/CropBox 原点），按 PDF 绘制顺序（Z-order）跟踪底层 OCR 文本被不透明扫描图遮盖的情形，
// Form XObject 最多递归 maxFormObjScanDepth 层。
func inspectScannedPages(instance pdfium.Pdfium, doc references.FPDF_DOCUMENT, pageCount int) bool {
	if pageCount <= 0 {
		return false
	}
	checkPages := pageCount
	if checkPages > 8 {
		checkPages = 8
	}
	scannedPages := 0
	validPages := 0
	for i := 0; i < checkPages; i++ {
		page, err := instance.FPDF_LoadPage(&requests.FPDF_LoadPage{Document: doc, Index: i})
		if err != nil {
			continue
		}
		byRef := requests.Page{ByReference: &page.Page}
		var pageBox textBounds
		if bb, err := instance.FPDF_GetPageBoundingBox(&requests.FPDF_GetPageBoundingBox{Page: byRef}); err == nil {
			pageBox = textBounds{
				left:   float64(bb.Rect.Left),
				bottom: float64(bb.Rect.Bottom),
				right:  float64(bb.Rect.Right),
				top:    float64(bb.Rect.Top),
			}
		}
		if !pageBox.valid() || pageBox.right <= pageBox.left || pageBox.top <= pageBox.bottom {
			size, err := instance.FPDF_GetPageSizeByIndexF(&requests.FPDF_GetPageSizeByIndexF{Document: doc, Index: i})
			if err != nil {
				_, _ = instance.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: page.Page})
				continue
			}
			w, h := float64(size.Size.Width), float64(size.Size.Height)
			if rot, err := instance.FPDFPage_GetRotation(&requests.FPDFPage_GetRotation{Page: byRef}); err == nil &&
				(rot.PageRotation == enums.FPDF_PAGE_ROTATION_90_CW || rot.PageRotation == enums.FPDF_PAGE_ROTATION_270_CW) {
				w, h = h, w
			}
			pageBox = textBounds{left: 0, bottom: 0, right: w, top: h}
		}
		pageArea := (pageBox.right - pageBox.left) * (pageBox.top - pageBox.bottom)
		if pageArea <= 0 {
			_, _ = instance.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: page.Page})
			continue
		}
		validPages++
		objects, err := instance.FPDFPage_CountObjects(&requests.FPDFPage_CountObjects{Page: byRef})
		var state scanPageState
		identity := structs.FPDF_FS_MATRIX{A: 1, D: 1}
		if err == nil {
			for k := 0; k < objects.Count; k++ {
				obj, err := instance.FPDFPage_GetObject(&requests.FPDFPage_GetObject{Page: byRef, Index: k})
				if err != nil {
					continue
				}
				inspectPageObjectForScan(instance, obj.PageObject, identity, pageBox, pageArea, 0, false, &state)
			}
		}
		_, _ = instance.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: page.Page})
		if state.hasFullRaster && len(state.visibleTexts) < 15 {
			scannedPages++
		}
	}
	return validPages > 0 && scannedPages*2 >= validPages
}

type scanTextObj struct {
	box       textBounds
	hasBounds bool
}

type scanPageState struct {
	hasFullRaster bool
	visibleTexts  []scanTextObj
}

// mulMatrix 返回先应用 inner 再应用 outer 的复合矩阵（PDF 仿射矩阵乘法）。
func mulMatrix(outer, inner structs.FPDF_FS_MATRIX) structs.FPDF_FS_MATRIX {
	return structs.FPDF_FS_MATRIX{
		A: outer.A*inner.A + outer.C*inner.B,
		B: outer.B*inner.A + outer.D*inner.B,
		C: outer.A*inner.C + outer.C*inner.D,
		D: outer.B*inner.C + outer.D*inner.D,
		E: outer.A*inner.E + outer.C*inner.F + outer.E,
		F: outer.B*inner.E + outer.D*inner.F + outer.F,
	}
}

// transformBounds 用矩阵 m 变换矩形 b 的四个角点，返回变换后的轴对齐外接矩形（左、右、下、上）。
// 结果位于矩阵所映射到的坐标系；扫描件判定中即页面未旋转坐标系，原点在左下角。
func transformBounds(m structs.FPDF_FS_MATRIX, b structs.FPDF_FS_RECTF) (x0, x1, y0, y1 float64) {
	xs := [4]float64{
		float64(m.A*b.Left + m.C*b.Bottom + m.E),
		float64(m.A*b.Left + m.C*b.Top + m.E),
		float64(m.A*b.Right + m.C*b.Bottom + m.E),
		float64(m.A*b.Right + m.C*b.Top + m.E),
	}
	ys := [4]float64{
		float64(m.B*b.Left + m.D*b.Bottom + m.F),
		float64(m.B*b.Left + m.D*b.Top + m.F),
		float64(m.B*b.Right + m.D*b.Bottom + m.F),
		float64(m.B*b.Right + m.D*b.Top + m.F),
	}
	x0, x1 = xs[0], xs[0]
	y0, y1 = ys[0], ys[0]
	for i := 1; i < 4; i++ {
		if xs[i] < x0 {
			x0 = xs[i]
		}
		if xs[i] > x1 {
			x1 = xs[i]
		}
		if ys[i] < y0 {
			y0 = ys[i]
		}
		if ys[i] > y1 {
			y1 = ys[i]
		}
	}
	return x0, x1, y0, y1
}

// inspectPageObjectForScan 按绘制顺序（Z-order）递归检查页面对象与嵌套 Form XObject 内的
// 光栅图像与可见文本对象；遇到不透明的全页光栅图时，剔除其之前绘制且中心落入该图区域的被遮挡文本。
func inspectPageObjectForScan(
	instance pdfium.Pdfium,
	pageObj references.FPDF_PAGEOBJECT,
	ctm structs.FPDF_FS_MATRIX,
	pageBox textBounds,
	pageArea float64,
	depth int,
	inTransparentForm bool,
	state *scanPageState,
) {
	kind, err := instance.FPDFPageObj_GetType(&requests.FPDFPageObj_GetType{PageObject: pageObj})
	if err != nil {
		return
	}
	switch kind.Type {
	case enums.FPDF_PAGEOBJ_IMAGE:
		b, err := instance.FPDFPageObj_GetBounds(&requests.FPDFPageObj_GetBounds{PageObject: pageObj})
		if err != nil {
			return
		}
		x0, x1, y0, y1 := transformBounds(ctm, structs.FPDF_FS_RECTF{
			Left: b.Left, Top: b.Top, Right: b.Right, Bottom: b.Bottom,
		})
		if x0 < pageBox.left {
			x0 = pageBox.left
		}
		if y0 < pageBox.bottom {
			y0 = pageBox.bottom
		}
		if x1 > pageBox.right {
			x1 = pageBox.right
		}
		if y1 > pageBox.top {
			y1 = pageBox.top
		}
		if x1 > x0 && y1 > y0 && (x1-x0)*(y1-y0) >= 0.70*pageArea {
			state.hasFullRaster = true
			if !inTransparentForm && len(state.visibleTexts) > 0 {
				if tr, err := instance.FPDFPageObj_HasTransparency(&requests.FPDFPageObj_HasTransparency{PageObject: pageObj}); err == nil && !tr.HasTransparency {
					kept := state.visibleTexts[:0]
					for _, t := range state.visibleTexts {
						if t.hasBounds {
							cx := (t.box.left + t.box.right) / 2
							cy := (t.box.bottom + t.box.top) / 2
							if cx >= x0 && cx <= x1 && cy >= y0 && cy <= y1 {
								continue
							}
						}
						kept = append(kept, t)
					}
					state.visibleTexts = kept
				}
			}
		}
	case enums.FPDF_PAGEOBJ_TEXT:
		rm, err := instance.FPDFTextObj_GetTextRenderMode(&requests.FPDFTextObj_GetTextRenderMode{PageObject: pageObj})
		if err == nil &&
			rm.TextRenderMode != enums.FPDF_TEXTRENDERMODE_INVISIBLE &&
			rm.TextRenderMode != enums.FPDF_TEXTRENDERMODE_CLIP &&
			rm.TextRenderMode != enums.FPDF_TEXTRENDERMODE_UNKNOWN {
			entry := scanTextObj{}
			if b, err := instance.FPDFPageObj_GetBounds(&requests.FPDFPageObj_GetBounds{PageObject: pageObj}); err == nil {
				tx0, tx1, ty0, ty1 := transformBounds(ctm, structs.FPDF_FS_RECTF{
					Left: b.Left, Top: b.Top, Right: b.Right, Bottom: b.Bottom,
				})
				entry = scanTextObj{
					box:       textBounds{left: tx0, bottom: ty0, right: tx1, top: ty1},
					hasBounds: true,
				}
			}
			state.visibleTexts = append(state.visibleTexts, entry)
		}
	case enums.FPDF_PAGEOBJ_FORM:
		if depth >= maxFormObjScanDepth {
			return
		}
		formTransparent := inTransparentForm
		if !formTransparent {
			if tr, err := instance.FPDFPageObj_HasTransparency(&requests.FPDFPageObj_HasTransparency{PageObject: pageObj}); err == nil && tr.HasTransparency {
				formTransparent = true
			}
		}
		nextCTM := ctm
		if gm, err := instance.FPDFPageObj_GetMatrix(&requests.FPDFPageObj_GetMatrix{PageObject: pageObj}); err == nil {
			nextCTM = mulMatrix(ctm, gm.Matrix)
		}
		subCount, err := instance.FPDFFormObj_CountObjects(&requests.FPDFFormObj_CountObjects{PageObject: pageObj})
		if err != nil {
			return
		}
		for i := 0; i < subCount.Count; i++ {
			sub, err := instance.FPDFFormObj_GetObject(&requests.FPDFFormObj_GetObject{
				PageObject: pageObj,
				Index:      uint64(i),
			})
			if err != nil {
				continue
			}
			inspectPageObjectForScan(instance, sub.PageObject, nextCTM, pageBox, pageArea, depth+1, formTransparent, state)
		}
	}
}

const (
	// InspectPDF 的提前停止阈值：至少采满 3 个非空页且累计至少 4000 个非空白字符后
	// 即可稳定判定语言，避免对长篇文献无谓继续抽样。
	inspectMinNonEmptyPages = 3
	inspectMinNonSpaceRunes = 4000
)

// InspectPDF 在单次打开文档中返回总页数与前部/中部抽样文本，供入队时
// 同时预估分片与识别文献语言（扫描件或纯图 PDF 返回空串）。
func InspectPDF(pdfPath string) (int, string, error) {
	var pages int
	var sample string
	err := withDocument(pdfPath, func(instance pdfium.Pdfium, doc references.FPDF_DOCUMENT, pageCount int) error {
		pages = pageCount
		if pageCount <= 0 {
			return nil
		}
		indices := samplePageIndices(pageCount)
		collected := make([]string, 0, len(indices))
		nonEmptyPages := 0
		nonSpaceRunes := 0
		for _, idx := range indices {
			txt, err := extractPageText(instance, doc, idx)
			if err != nil {
				return err
			}
			collected = append(collected, txt)
			pageRunes := 0
			for _, r := range txt {
				if !unicode.IsSpace(r) {
					pageRunes++
				}
			}
			if pageRunes > 0 {
				nonEmptyPages++
				nonSpaceRunes += pageRunes
			}
			if nonEmptyPages >= inspectMinNonEmptyPages && nonSpaceRunes >= inspectMinNonSpaceRunes {
				break
			}
		}
		sample = normalizeText(collected)
		return nil
	})
	return pages, sample, err
}

// samplePageIndices 生成语言预检的抽样页码序列（0 基，去重）：
// 取前 12 页，总页数超过 12 时追加 1/4、1/2、3/4 处检查点（最多 17 页），兼顾英文前言与正文中文。
func samplePageIndices(pageCount int) []int {
	seen := make(map[int]struct{}, 18)
	indices := make([]int, 0, 18)
	add := func(idx int) {
		if idx < 0 || idx >= pageCount {
			return
		}
		if _, ok := seen[idx]; ok {
			return
		}
		seen[idx] = struct{}{}
		indices = append(indices, idx)
	}
	front := 12
	if pageCount < front {
		front = pageCount
	}
	for i := 0; i < front; i++ {
		add(i)
	}
	if pageCount > front {
		for _, idx := range []int{pageCount / 4, pageCount/4 + 1, pageCount / 2, pageCount/2 + 1, (3 * pageCount) / 4} {
			add(idx)
		}
	}
	return indices
}

// ligatures LaTeX CM 字体的连字码点：文本层里 "effects" 常以 ﬀ (U+FB00)
// 出现，按 ASCII 字母分词会把词切成 "e"+"ects" 毒化校准词表，先还原为
// 普通字母序列。
var ligatures = strings.NewReplacer(
	"\ufb00", "ff", "\ufb01", "fi", "\ufb02", "fl",
	"\ufb03", "ffi", "\ufb04", "ffl", "\ufb05", "st", "\ufb06", "st",
)

// ExtractText 抽取 PDF 文本层全文，供测试与离线脚本读取成品的文字层；
// 生产校准路径使用 ExtractTextForRepair，在同一次打开文档内一并完成扫描件判定。
func ExtractText(pdfPath string) (string, error) {
	pages, err := ExtractPages(pdfPath)
	if err != nil {
		return "", err
	}
	return normalizeText(pages), nil
}

// ExtractPages 逐页抽取 PDF 文本层内容并按统一规则归一化每页文本。
func ExtractPages(pdfPath string) ([]string, error) {
	var pages []string
	err := withDocument(pdfPath, func(instance pdfium.Pdfium, doc references.FPDF_DOCUMENT, pageCount int) error {
		var err error
		pages, err = extractAllPages(instance, doc, pageCount)
		return err
	})
	return pages, err
}

// Rect 是成品 PDF 里的矩形，单位 pt，原点在页面左上角。
type Rect struct {
	Left   float32
	Top    float32
	Right  float32
	Bottom float32
}

// PageGeometry 是一页成品的实际几何：阅读器显示的宽高、旋转角，
// 以及顶层 PATH 图形对象（含填充块与线条边框，不递归嵌套 Form XObject）的外接矩形。
type PageGeometry struct {
	Width    float32
	Height   float32
	Rotation int
	Fills    []Rect
}

// InspectGeometry 逐页读取成品的纸面尺寸与顶层 PATH 路径图形的外接矩形范围。
// 目前只处理未旋转的页面；遇到带旋转的页直接返回错误，不给出未经核对的坐标。
func InspectGeometry(pdfPath string) ([]PageGeometry, error) {
	var pages []PageGeometry
	err := withDocument(pdfPath, func(instance pdfium.Pdfium, doc references.FPDF_DOCUMENT, pageCount int) error {
		pages = make([]PageGeometry, pageCount)
		for i := 0; i < pageCount; i++ {
			g, err := pageGeometry(instance, doc, i)
			if err != nil {
				return err
			}
			pages[i] = g
		}
		return nil
	})
	return pages, err
}

func pageGeometry(instance pdfium.Pdfium, doc references.FPDF_DOCUMENT, idx int) (PageGeometry, error) {
	var g PageGeometry
	size, err := instance.FPDF_GetPageSizeByIndexF(&requests.FPDF_GetPageSizeByIndexF{Document: doc, Index: idx})
	if err != nil {
		return g, err
	}
	page, err := instance.FPDF_LoadPage(&requests.FPDF_LoadPage{Document: doc, Index: idx})
	if err != nil {
		return g, err
	}
	defer instance.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: page.Page})
	byRef := requests.Page{ByReference: &page.Page}
	rot, err := instance.FPDFPage_GetRotation(&requests.FPDFPage_GetRotation{Page: byRef})
	if err != nil {
		return g, err
	}
	g.Width, g.Height, g.Rotation = size.Size.Width, size.Size.Height, int(rot.PageRotation)
	if g.Rotation != 0 {
		return g, fmt.Errorf("第 %d 页带旋转（%d°），暂不读取其几何", idx+1, g.Rotation*90)
	}
	objects, err := instance.FPDFPage_CountObjects(&requests.FPDFPage_CountObjects{Page: byRef})
	if err != nil {
		return g, err
	}
	for i := 0; i < objects.Count; i++ {
		obj, err := instance.FPDFPage_GetObject(&requests.FPDFPage_GetObject{Page: byRef, Index: i})
		if err != nil {
			return g, err
		}
		kind, err := instance.FPDFPageObj_GetType(&requests.FPDFPageObj_GetType{PageObject: obj.PageObject})
		if err != nil || kind.Type != enums.FPDF_PAGEOBJ_PATH {
			continue
		}
		b, err := instance.FPDFPageObj_GetBounds(&requests.FPDFPageObj_GetBounds{PageObject: obj.PageObject})
		if err != nil {
			continue
		}
		// pdfium 的原点在左下角，换成左上角原点。
		g.Fills = append(g.Fills, Rect{Left: b.Left, Top: g.Height - b.Top, Right: b.Right, Bottom: g.Height - b.Bottom})
	}
	return g, nil
}
