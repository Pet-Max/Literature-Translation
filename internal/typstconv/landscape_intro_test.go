package typstconv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/pdftext"
)

// 横页表格前面的连续标题和紧邻的表注必须与表格进入同一个横向页块，
// 否则它们留在前一张纵页，与表格分离。规则与浏览器路线的命名页引导块一致。
func TestLandscapeTableCarriesHeadingAndCaption(t *testing.T) {
	const (
		head = "| Group | Measured | Trace |\n| --- | --- | --- |\n"
		row  = "| A | $x+x+x+x+x+x+x$ | RIGHT71 |"
	)
	// 表注文字不带标点：Typst 源码会转义标点，这里只核对文字落在了哪个块里。
	for _, tc := range []struct{ name, intro string }{
		{"heading+caption", "## Results Section\n\nTable 4 Dense formula comparison\n\n"},
		{"h2+h3+caption", "## Results\n\n### Details\n\nTable 4 Dense formula comparison\n\n"},
		{"h2+h3", "## Results\n\n### Details\n\n"},
		{"caption", "Table 4 Dense formula comparison\n\n"},
		{"comment-then-caption", "## Results\n\n<!-- a note -->\n\nTable 4 Dense formula comparison\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Convert("Before table\n\n"+tc.intro+head+row+"\n\nAfter table\n", DocOptions{LandscapeTables: map[int]bool{0: true}})
			if err != nil {
				t.Fatal(err)
			}
			out := res.Typst
			page, table := strings.Index(out, "#page(flipped: true)["), strings.Index(out, "#autotbl(")
			if page < 0 || table < page || strings.Count(out, "#page(flipped: true)[") != 1 {
				t.Fatalf("应只有一个横页块且包含表格:\n%s", out)
			}
			// 标题文字会先出现在目录里，所以只在横页块内部查找；注释本身不输出。
			block := out[page:table]
			for _, piece := range strings.Split(strings.TrimSpace(tc.intro), "\n\n") {
				plain := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(piece), "#"))
				if strings.HasPrefix(plain, "<!--") {
					if strings.Contains(block, "a note") {
						t.Fatalf("注释内容不应输出:\n%s", out)
					}
					continue
				}
				if !strings.Contains(block, plain) {
					t.Fatalf("引导块 %q 没有和表格进同一个横页块:\n%s", plain, out)
				}
			}
			if before := strings.Index(out, "Before table"); before < 0 || before > page {
				t.Fatalf("横页之前的正文不应被卷进横页:\n%s", out)
			}
			if after := strings.Index(out, "After table"); after < table {
				t.Fatalf("表后正文不应被卷进横页:\n%s", out)
			}
		})
	}
	t.Run("plain-paragraph-breaks-chain", func(t *testing.T) {
		res, err := Convert("## Results\n\nPlain paragraph.\n\n"+head+row+"\n", DocOptions{LandscapeTables: map[int]bool{0: true}})
		if err != nil {
			t.Fatal(err)
		}
		if h, p := strings.Index(res.Typst, "#heading(level: 2)[Results]"), strings.Index(res.Typst, "#page(flipped: true)["); h < 0 || h > p {
			t.Fatalf("普通正文隔开的标题不属于表格引导块:\n%s", res.Typst)
		}
	})
	t.Run("raw-html-breaks-chain", func(t *testing.T) {
		res, err := Convert("## Results\n\n<div>raw block</div>\n\n"+head+row+"\n", DocOptions{LandscapeTables: map[int]bool{0: true}})
		if err != nil {
			t.Fatal(err)
		}
		if h, p := strings.Index(res.Typst, "#heading(level: 2)[Results]"), strings.Index(res.Typst, "#page(flipped: true)["); h < 0 || h > p {
			t.Fatalf("原始 HTML 块隔开的标题不属于表格引导块:\n%s", res.Typst)
		}
	})
	t.Run("portrait-table-has-no-page-block", func(t *testing.T) {
		res, err := Convert("## Results\n\nTable 4. Dense formula comparison\n\n"+head+row+"\n", DocOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(res.Typst, "#page(flipped: true)[") {
			t.Fatalf("不切横页的表不应产生横页块:\n%s", res.Typst)
		}
	})
}

// 真实 Typst 编译：成品必须是纵—横—纵，标题、表注与表格同在横向页上。
func TestLandscapeTableKeepsHeadingAndCaptionInRealPDF(t *testing.T) {
	bin := os.Getenv("LIT_TYPST_BIN")
	if bin == "" {
		bin = os.Getenv("TYPST_BIN")
	}
	if bin == "" {
		t.Skip("LIT_TYPST_BIN/TYPST_BIN not set")
	}
	formula := "$$\\begin{align} z&=" + strings.Repeat("x+", 37) + "x\\tag{71} \\\\ u&=" + strings.Repeat("x+", 37) + "x\\tag{72} \\end{align}$$"
	md := "Before table\n\n## Results Section\n\nTable 4. Dense formula comparison\n\n| Group | Measured | Trace |\n| --- | --- | --- |\n| A | " + formula + " | RIGHT71 |\n\nAfter table END42\n"
	res, err := Convert(md, DocOptions{LandscapeTables: map[int]bool{0: true}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	typ, pdf := filepath.Join(dir, "wide.typ"), filepath.Join(dir, "wide.pdf")
	if err := os.WriteFile(typ, []byte(res.Typst), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "compile", typ, pdf).CombinedOutput(); err != nil {
		t.Fatalf("typst compile failed: %v\n%s", err, out)
	}
	geometry, err := pdftext.InspectGeometry(pdf)
	if err != nil {
		t.Fatal(err)
	}
	if len(geometry) != 3 || geometry[1].Width <= geometry[1].Height || geometry[0].Width >= geometry[0].Height || geometry[2].Width >= geometry[2].Height {
		t.Fatalf("应为纵—横—纵三页: %+v", geometry)
	}
	pages, err := pdftext.ExtractPages(pdf)
	if err != nil {
		t.Fatal(err)
	}
	flat := strings.Join(strings.Fields(pages[1]), "")
	for _, want := range []string{"ResultsSection", "Table4.Denseformulacomparison", "RIGHT71"} {
		if !strings.Contains(flat, want) {
			t.Fatalf("横向页缺少 %q: %q", want, pages[1])
		}
	}
	if !strings.Contains(strings.Join(strings.Fields(pages[0]), ""), "Beforetable") || !strings.Contains(strings.Join(strings.Fields(pages[2]), ""), "AftertableEND42") {
		t.Fatalf("横页前后正文位置不符: %q | %q", pages[0], pages[2])
	}
}
