package pdftext

import (
	"context"
	"fmt"
	"math"
	"unicode"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
)

// 容差 0.5 pt，用于吸收字形边界与坐标舍入的微小差异。
const textBoundsTolerance = 0.5

// TextBoundsError 表示页面上存在超出物理页边的可见文字。
// Page 从 1 起计数；错误信息不包含任何文档正文内容。
type TextBoundsError struct {
	Page     int
	Overflow float64
}

func (e *TextBoundsError) Error() string {
	return fmt.Sprintf("第 %d 页文字超出页面边界 %.2f pt", e.Page, e.Overflow)
}

// textBounds 表示 PDF 未旋转用户坐标系中的轴对齐矩形（原点在左下角，单位 pt）。
type textBounds struct{ left, bottom, right, top float64 }

func (b textBounds) valid() bool {
	for _, v := range []float64{b.left, b.bottom, b.right, b.top} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return b.right >= b.left && b.top >= b.bottom
}

func (b textBounds) overflow(page textBounds) float64 {
	return math.Max(0, math.Max(math.Max(page.left-b.left, page.bottom-b.bottom),
		math.Max(b.right-page.right, b.top-page.top)))
}

// CheckTextBounds 按 CropBox 与 MediaBox 交集校验页面文字边界；
// 不负责检测重叠、图片裁切或表格单元格内部溢出。坐标保持在 PDF 用户空间（含旋转页）。
func CheckTextBounds(ctx context.Context, pdfPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return withDocument(pdfPath, func(instance pdfium.Pdfium, doc references.FPDF_DOCUMENT, pageCount int) error {
		if pageCount < 1 {
			return fmt.Errorf("PDF 没有可检查的页面")
		}
		for i := 0; i < pageCount; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := checkPageTextBounds(ctx, instance, doc, i); err != nil {
				return fmt.Errorf("PDF 文字边界检查未通过：%w", err)
			}
		}
		return ctx.Err()
	})
}

// checkPageTextBounds 检查第 idx 页（0 起）的文字矩形是否超出页面边界框：
// 任一矩形越界超过 textBoundsTolerance 时，再用该页字符的墨迹边界复核，
// 仅当非空白字符确实越界时返回 *TextBoundsError。
func checkPageTextBounds(ctx context.Context, instance pdfium.Pdfium, doc references.FPDF_DOCUMENT, idx int) error {
	page, err := instance.FPDF_LoadPage(&requests.FPDF_LoadPage{Document: doc, Index: idx})
	if err != nil {
		return err
	}
	defer instance.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: page.Page})
	box, err := instance.FPDF_GetPageBoundingBox(&requests.FPDF_GetPageBoundingBox{Page: requests.Page{ByReference: &page.Page}})
	if err != nil {
		return err
	}
	pageBox := textBounds{float64(box.Rect.Left), float64(box.Rect.Bottom), float64(box.Rect.Right), float64(box.Rect.Top)}
	if !pageBox.valid() || pageBox.right == pageBox.left || pageBox.top == pageBox.bottom {
		return fmt.Errorf("第 %d 页的页面边界无效", idx+1)
	}
	textPage, err := instance.FPDFText_LoadPage(&requests.FPDFText_LoadPage{Page: requests.Page{ByReference: &page.Page}})
	if err != nil {
		return err
	}
	defer instance.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: textPage.TextPage})
	rects, err := instance.FPDFText_CountRects(&requests.FPDFText_CountRects{TextPage: textPage.TextPage, Count: -1})
	if err != nil {
		return err
	}
	if rects.Count < 0 {
		return fmt.Errorf("第 %d 页的文字矩形数量无效", idx+1)
	}
	for i := 0; i < rects.Count; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := instance.FPDFText_GetRect(&requests.FPDFText_GetRect{TextPage: textPage.TextPage, Index: i})
		if err != nil {
			return err
		}
		b := textBounds{r.Left, r.Bottom, r.Right, r.Top}
		if !b.valid() {
			return fmt.Errorf("第 %d 页的文字矩形无效", idx+1)
		}
		if b.overflow(pageBox) <= textBoundsTolerance {
			continue
		}
		// 用非空白字符的墨迹边界复核越界矩形，避免尾随空白或换行符导致误判。
		chars, err := instance.FPDFText_CountChars(&requests.FPDFText_CountChars{TextPage: textPage.TextPage})
		if err != nil {
			return err
		}
		if chars.Count < 0 {
			return fmt.Errorf("第 %d 页的字符数量无效", idx+1)
		}
		for j := 0; j < chars.Count; j++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			c, err := instance.FPDFText_GetCharBox(&requests.FPDFText_GetCharBox{TextPage: textPage.TextPage, Index: j})
			if err != nil {
				return err
			}
			ink := textBounds{c.Left, c.Bottom, c.Right, c.Top}
			if !ink.valid() {
				return fmt.Errorf("第 %d 页的字符边界无效", idx+1)
			}
			if ink.left == ink.right || ink.bottom == ink.top || ink.overflow(pageBox) <= textBoundsTolerance {
				continue
			}
			u, err := instance.FPDFText_GetUnicode(&requests.FPDFText_GetUnicode{TextPage: textPage.TextPage, Index: j})
			if err != nil {
				return err
			}
			if unicode.IsSpace(rune(u.Unicode)) {
				continue
			}
			return &TextBoundsError{Page: idx + 1, Overflow: ink.overflow(pageBox)}
		}
		return nil
	}
	return nil
}
