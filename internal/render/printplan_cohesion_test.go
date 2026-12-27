package render

import (
	"context"
	"strings"
	"testing"
)

func TestPrintPlanHeadingAndFigureTableCohesion(t *testing.T) {
	// 1. TargetBytes 边界处的 ## Section + img + Figure 1. 不得把图注拆到下一段。
	lim := DefaultPrintLimits()
	prefix := strings.Repeat("a", lim.TargetBytes-110) + "\n\n"
	md1 := prefix + "## Section\n\n![](cell.png)\n\nFigure 1. Caption next to image."
	plan1, err := BuildPrintPlan(context.Background(), md1, Options{NoCoverTitle: true}, lim)
	if err != nil {
		t.Fatalf("md1 BuildPrintPlan failed: %v", err)
	}
	foundGroup1 := false
	for _, p := range plan1.Parts {
		hasImg := strings.Contains(p.HTML, "cell.png")
		hasCap := strings.Contains(p.HTML, "Figure 1. Caption next to image.")
		if hasImg != hasCap {
			t.Fatalf("Figure caption split across parts! part=%+v\nHTML=%s", p.BodyBytes, p.HTML)
		}
		if hasImg && hasCap {
			foundGroup1 = true
		}
	}
	if !foundGroup1 {
		t.Fatal("missing image+caption unit")
	}

	// 2. 标题 + 表注 + 表格 边界不得拆散表注与表格
	md2 := strings.Repeat("b", 120) + "\n\n## Section\n\nTable 1. Data summary.\n\n| K | V |\n| --- | --- |\n| 1 | 2 |"
	plan2, err := BuildPrintPlan(context.Background(), md2, Options{NoCoverTitle: true}, PrintLimits{TargetBytes: 140, MaxBlockBytes: 4096, MaxParts: 64})
	if err != nil {
		t.Fatalf("md2 BuildPrintPlan failed: %v", err)
	}
	for _, p := range plan2.Parts {
		hasCap := strings.Contains(p.HTML, "Table 1. Data summary.")
		hasTbl := strings.Contains(p.HTML, "<table>")
		if hasCap != hasTbl {
			t.Fatalf("Table caption split from table across parts:\n%s", p.HTML)
		}
	}

	// 3. 标题 + 多子图 (a)(b) + 图注 完整保持在同一段
	md3 := strings.Repeat("前置段落。\n\n", 8) +
		"## Panel Results\n\n![sub-a](a.png)\n\n(a) TOP\n\n![sub-b](b.png)\n\n(b) BOT\n\nFigure 2. Subpanel data."
	plan3, err := BuildPrintPlan(context.Background(), md3, Options{NoCoverTitle: true}, PrintLimits{TargetBytes: 220, MaxBlockBytes: 4096, MaxParts: 64})
	if err != nil {
		t.Fatalf("md3 BuildPrintPlan failed: %v", err)
	}
	found3 := false
	for _, p := range plan3.Parts {
		a := strings.Contains(p.HTML, "a.png")
		b := strings.Contains(p.HTML, "b.png")
		c := strings.Contains(p.HTML, "Figure 2. Subpanel data.")
		if a || b || c {
			if !(a && b && c) {
				t.Fatalf("subheading+subfigures+caption split:\n%s", p.HTML)
			}
			found3 = true
		}
	}
	if !found3 {
		t.Fatal("missing subfigure group in md3")
	}

	// 4. 标题 + 完整图组 > MaxBlockBytes（但各自 <= MaxBlockBytes）：不得拆图注与图，只可让标题先脱钩
	md4 := "## " + strings.Repeat("H", 45) + "\n\n![](img_ok.png)\n\nFigure 3. Intact unit."
	// h2 HTML ~106 B, [img+Figure 3] HTML ~86 B, combined ~192 B > 160 MaxBlockBytes
	plan4, err := BuildPrintPlan(context.Background(), md4, Options{NoCoverTitle: true}, PrintLimits{TargetBytes: 140, MaxBlockBytes: 160, MaxParts: 64})
	if err != nil {
		t.Fatalf("md4 BuildPrintPlan failed: %v", err)
	}
	for _, p := range plan4.Parts {
		if strings.Contains(p.HTML, "img_ok.png") != strings.Contains(p.HTML, "Figure 3. Intact unit.") {
			t.Fatalf("heading overflow detached caption from image instead of detaching heading:\n%s", p.HTML)
		}
	}

	// 5. 超大图组本身 > MaxBlockBytes：降级按块边界安全拆段、控制体积并输出明确告警
	longNameA := strings.Repeat("a", 50) + ".png"
	longNameB := strings.Repeat("b", 50) + ".png"
	md5 := "![](" + longNameA + ")\n\n(a) P1\n\n![](" + longNameB + ")\n\n(b) P2\n\nFigure 4. Oversize multi-panel figure."
	plan5, err := BuildPrintPlan(context.Background(), md5, Options{NoCoverTitle: true}, PrintLimits{TargetBytes: 160, MaxBlockBytes: 180, MaxParts: 64})
	if err != nil {
		t.Fatalf("oversize figure group should safely split at block boundary instead of failing: %v", err)
	}
	if len(plan5.Warnings) == 0 {
		t.Fatalf("expected explicit warning when figure group exceeded MaxBlockBytes")
	}
	for i, p := range plan5.Parts {
		if p.BodyBytes > 180 {
			t.Fatalf("part %d exceeded MaxBlockBytes (%d > 180)", i, p.BodyBytes)
		}
	}
}
