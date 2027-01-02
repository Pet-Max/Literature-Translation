package typstconv

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/pdftext"
)

func numericTable(columns int) string {
	var b strings.Builder
	for row := 0; row < 5; row++ {
		b.WriteByte('|')
		for col := 0; col < columns; col++ {
			switch row {
			case 0:
				fmt.Fprintf(&b, " C%02d |", col)
			case 1:
				b.WriteString(" --- |")
			default:
				fmt.Fprintf(&b, " %d.%02d |", row, col)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func TestPlainTableLandscapeRequest(t *testing.T) {
	for _, tc := range []struct {
		name, prefix            string
		readable, flipped, want bool
	}{
		{"top-level", "", true, false, true},
		{"standalone-converter", "", false, false, false},
		{"already-landscape", "", true, true, false},
		{"quote", "> ", true, false, false},
		{"list", "   ", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			md := numericTable(30)
			if tc.prefix != "" {
				md = tc.prefix + strings.ReplaceAll(strings.TrimSuffix(md, "\n"), "\n", "\n"+tc.prefix) + "\n"
			}
			if tc.name == "list" {
				md = "1. Table\n\n" + md
			}
			res, err := Convert(md, DocOptions{PreferReadableTables: tc.readable, LandscapeTables: map[int]bool{0: tc.flipped}})
			if err != nil {
				t.Fatal(err)
			}
			want := ", tbl: 0, can-widen: " + fmt.Sprint(tc.want) + ")"
			if !strings.Contains(res.Typst, want) {
				t.Fatalf("missing table scope %q", want)
			}
			if strings.Count(res.Typst, `panic("LIT-TBL-NEED-LANDSCAPE:`) != 1 {
				t.Fatal("landscape assertion must have one trusted location")
			}
			again, err := Convert(md, DocOptions{PreferReadableTables: tc.readable, LandscapeTables: map[int]bool{0: tc.flipped}})
			if err != nil || again.Typst != res.Typst {
				t.Fatal("conversion changed on repeat")
			}
		})
	}
}

func TestPlainTableLandscapeRealPDF(t *testing.T) {
	bin := os.Getenv("LIT_TYPST_BIN")
	if bin == "" {
		bin = os.Getenv("TYPST_BIN")
	}
	if bin == "" {
		t.Skip("LIT_TYPST_BIN/TYPST_BIN not set")
	}
	for _, columns := range []int{12, 30, 48} {
		t.Run(fmt.Sprint(columns), func(t *testing.T) {
			md := "Before table\n\n## Numeric Results\n\nTable 8 Measurements\n\n" + numericTable(columns) + "\nAfter table END42\n"
			opt := DocOptions{PreferReadableTables: true}
			res, err := Convert(md, opt)
			if err != nil {
				t.Fatal(err)
			}
			if columns >= 30 {
				assertTypstPanicAtHelper(t, bin, res.Typst, "LIT-TBL-NEED-LANDSCAPE:0", "#let needlandscape(")
				opt.LandscapeTables = map[int]bool{0: true}
				res, err = Convert(md, opt)
				if err != nil {
					t.Fatal(err)
				}
			}
			if columns == 48 {
				assertTypstPanicAtHelper(t, bin, res.Typst, "LIT-TBL-OVERFLOW", "#let fittbl(")
				return
			}
			pdf := filepath.Join(t.TempDir(), "table.pdf")
			compileTypstMustPass(t, bin, res.Typst, pdf)
			pages, err := pdftext.ExtractPages(pdf)
			if err != nil {
				t.Fatal(err)
			}
			flat := strings.Join(strings.Fields(strings.Join(pages, "")), "")
			for row := 2; row < 5; row++ {
				for col := 0; col < columns; col++ {
					value := fmt.Sprintf("%d.%02d", row, col)
					if strings.Count(flat, value) != 1 {
						t.Fatalf("cell %s missing or duplicated", value)
					}
				}
			}
			geometry, err := pdftext.InspectGeometry(pdf)
			if err != nil {
				t.Fatal(err)
			}
			if columns == 30 {
				if len(geometry) != 3 || geometry[1].Width <= geometry[1].Height {
					t.Fatalf("expected portrait/landscape/portrait: %+v", geometry)
				}
				middle := strings.Join(strings.Fields(pages[1]), "")
				for _, marker := range []string{"NumericResults", "Table8Measurements", "C29", "4.29"} {
					if !strings.Contains(middle, marker) {
						t.Fatalf("missing %s on landscape", marker)
					}
				}
			} else if len(geometry) != 1 || geometry[0].Width >= geometry[0].Height {
				t.Fatalf("ordinary table changed page orientation: %+v", geometry)
			}
		})
	}
}
