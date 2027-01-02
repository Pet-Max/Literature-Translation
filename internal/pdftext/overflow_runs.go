package pdftext

import (
	"context"
	"math"
	"regexp"
	"strings"
	"unicode"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
)

// OverflowRun 表示一条经字符墨迹边界复核确认越出页面边界的文字行记号集合。
type OverflowRun struct {
	Tokens []string
}

var overflowRunToken = regexp.MustCompile(`[^\s\x{200B}]+`)

// OverflowRuns 返回成品 PDF 中每条确认存在非空白字符越界的文字行记号，判定口径与
// CheckTextBounds 一致（先筛文字矩形越界超过 textBoundsTolerance，再用字符墨迹边界复核）。
// 结果仅在进程内供导出层决定是否补充换行机会，不进入任何错误信息。
func OverflowRuns(ctx context.Context, path string) ([]OverflowRun, error) {
	var out []OverflowRun
	err := withDocument(path, func(instance pdfium.Pdfium, doc references.FPDF_DOCUMENT, pageCount int) error {
		for i := 0; i < pageCount; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			page, err := instance.FPDF_LoadPage(&requests.FPDF_LoadPage{Document: doc, Index: i})
			if err != nil {
				return err
			}
			box, err := instance.FPDF_GetPageBoundingBox(&requests.FPDF_GetPageBoundingBox{Page: requests.Page{ByReference: &page.Page}})
			if err != nil {
				_, _ = instance.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: page.Page})
				return err
			}
			pb := textBounds{float64(box.Rect.Left), float64(box.Rect.Bottom), float64(box.Rect.Right), float64(box.Rect.Top)}
			textPage, err := instance.FPDFText_LoadPage(&requests.FPDFText_LoadPage{Page: requests.Page{ByReference: &page.Page}})
			if err != nil {
				_, _ = instance.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: page.Page})
				return err
			}
			rects, err := instance.FPDFText_CountRects(&requests.FPDFText_CountRects{TextPage: textPage.TextPage, Count: -1})
			if err == nil && rects.Count > 0 {
				var overflowRects []textBounds
				for r := 0; r < rects.Count; r++ {
					if err := ctx.Err(); err != nil {
						_, _ = instance.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: textPage.TextPage})
						_, _ = instance.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: page.Page})
						return err
					}
					rr, err := instance.FPDFText_GetRect(&requests.FPDFText_GetRect{TextPage: textPage.TextPage, Index: r})
					if err != nil {
						continue
					}
					b := textBounds{rr.Left, rr.Bottom, rr.Right, rr.Top}
					if b.valid() && b.overflow(pb) > textBoundsTolerance {
						overflowRects = append(overflowRects, b)
					}
				}
				if len(overflowRects) > 0 {
					// 与 CheckTextBounds 同口径：收集该页实际越界的非空白墨迹字符边界，
					// 过滤仅由尾随空白导致的越界矩形。
					var inkBoxes []textBounds
					if chars, err := instance.FPDFText_CountChars(&requests.FPDFText_CountChars{TextPage: textPage.TextPage}); err == nil && chars.Count > 0 {
						for j := 0; j < chars.Count; j++ {
							if err := ctx.Err(); err != nil {
								_, _ = instance.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: textPage.TextPage})
								_, _ = instance.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: page.Page})
								return err
							}
							c, err := instance.FPDFText_GetCharBox(&requests.FPDFText_GetCharBox{TextPage: textPage.TextPage, Index: j})
							if err != nil {
								continue
							}
							ink := textBounds{c.Left, c.Bottom, c.Right, c.Top}
							if !ink.valid() || ink.left == ink.right || ink.bottom == ink.top || ink.overflow(pb) <= textBoundsTolerance {
								continue
							}
							u, err := instance.FPDFText_GetUnicode(&requests.FPDFText_GetUnicode{TextPage: textPage.TextPage, Index: j})
							if err != nil || unicode.IsSpace(rune(u.Unicode)) {
								continue
							}
							inkBoxes = append(inkBoxes, ink)
						}
					}
					if len(inkBoxes) > 0 {
						for _, b := range overflowRects {
							hasInk := false
							for _, ink := range inkBoxes {
								if ink.top >= b.bottom-1 && ink.bottom <= b.top+1 {
									hasInk = true
									break
								}
							}
							if !hasInk {
								continue
							}
							// 沿该行左右同时扩展，确保左越界或被拆分的长串也能完整提取。
							left := math.Min(b.left, pb.left) - 2000
							right := math.Max(b.right, pb.right) + 2000
							txt, err := instance.FPDFText_GetBoundedText(&requests.FPDFText_GetBoundedText{
								TextPage: textPage.TextPage, Left: left, Top: b.top + 1, Right: right, Bottom: b.bottom - 1,
							})
							if err != nil {
								continue
							}
							text := strings.ReplaceAll(txt.Text, "\x00", "")
							if toks := overflowRunToken.FindAllString(text, -1); len(toks) > 0 {
								out = append(out, OverflowRun{Tokens: toks})
							}
						}
					}
				}
			}
			_, _ = instance.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: textPage.TextPage})
			_, _ = instance.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: page.Page})
		}
		return ctx.Err()
	})
	return out, err
}
