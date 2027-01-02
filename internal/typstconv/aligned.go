package typstconv

import (
	"strconv"
	"strings"
)

// Measure once per environment. The full column widths and the reserved
// number gutter are identical on every row, including rows without a tag.
// Keep fitdisp per row for its overflow checks and page break opportunities.
const sharedAlignment = `
#let celldims(cell) = {
  if cell == [] {
    return (body: [], w: 0pt, h: 0pt)
  }
  let bcell = if cell.func() == math.equation { math.equation(block: true, cell.body) } else { cell }
  let sz = measure(bcell)
  (body: bcell, w: sz.width, h: sz.height)
}
#let alignrows(rows, pairgap, raw: none) = context {
  let cols = range(calc.max(..rows.map(r => r.cells.len())))
  let grid = rows.map(r => cols.map(j => celldims(r.cells.at(j, default: []))))
  let widths = cols.map(j => calc.max(..grid.map(rc => rc.at(j).w)))
  let tagw = calc.max(..rows.map(r => measure(r.tag).width))
  let built = rows.enumerate().map(((i, row)) => {
    let rcells = grid.at(i)
    let body = box(cols.map(j => {
      let even = calc.rem(j, 2) == 0
      let gap = if j > 0 and even { h(pairgap) } else { [] }
      let d = rcells.at(j)
      let side = if even { right } else { left }
      let inner = if d.body != [] {
        box(width: widths.at(j), height: d.h, align(side, box(width: d.w, height: d.h, d.body)))
      } else {
        box(width: widths.at(j))
      }
      gap + inner
    }).join())
    let tag = if tagw > 0pt { box(width: tagw, align(right, row.tag)) } else { none }
    (before: row.before, body: body, tag: tag, after: row.after)
  })
  if raw != none {
    fitdisprows(built, raw)
  } else {
    for item in built {
      item.before
      fitdisp(item.body, tag: item.tag)
      item.after
    }
  }
}
`

func (c *docCtx) rowTag(row FormulaRow) string {
	if row.Number {
		c.eqSeq++
		c.stats.AutoNumberedFormulas++
		return "[" + escapeTypstMarkup("("+strconv.Itoa(c.eqSeq)+")") + "]"
	}
	if row.Tag != "" {
		c.stats.TaggedFormulas++
		return formatTagCode(row.Tag, row.Star)
	}
	return "none"
}

func (c *docCtx) emitAligned(b *strings.Builder, indent string, res FormulaResult, e texEnvSpec, raw string) bool {
	if e.kind != envAlign || len(res.Rows) < 2 {
		return false
	}
	width := 0
	for _, row := range res.Rows {
		if len(row.Cells) > width {
			width = len(row.Cells)
		}
	}
	if width < 2 {
		return false
	}
	// Do not turn a sparse, adversarial matrix into an unbounded rectangle.
	if width > 4096/len(res.Rows) {
		c.stats.Warnings = append(c.stats.Warnings, "多行公式过大，已保留逐行排版，未统一列宽")
		return false
	}
	c.aligned = true
	b.WriteString(indent + "#alignrows((\n")
	for i, row := range res.Rows {
		b.WriteString(indent + "  (cells: (")
		for _, cell := range row.Cells {
			if strings.TrimSpace(cell) == "" {
				cell = "#h(0pt)"
			}
			b.WriteString("$inline(" + envStrut(e, 0) + ") " + e.style.wrap(cell) + "$, ")
		}
		tag := c.rowTag(row)
		if tag == "none" {
			tag = "[]"
		}
		b.WriteString("), tag: " + tag + ", before: [")
		if i < len(res.Hlines) {
			emitEnvHlines(b, "", res.Hlines[i])
		}
		b.WriteString("], after: [")
		if i+1 < len(res.Rows) && row.Gap != 0 {
			b.WriteString("#v(" + emLength(row.Gap) + ")")
		}
		if i+1 == len(res.Rows) && len(res.Rows) < len(res.Hlines) {
			emitEnvHlines(b, "", res.Hlines[len(res.Rows)])
		}
		b.WriteString("]),\n")
	}
	rawArg := ""
	if c.opt.FormulaFallback && raw != "" {
		rawArg = ", raw: " + typstStringPreserveLF(raw)
	}
	b.WriteString(indent + "), " + emLength(envGapBefore(e, 2)) + rawArg + ")\n\n")
	return true
}
