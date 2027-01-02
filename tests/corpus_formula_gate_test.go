package tests

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// 外部样本的公式例外清单存放在对应外部核验目录旁（独立于仓库内公开夹具）；
// 每条例外均通过输入与核验页的哈希精确绑定至对应公式、PDF 源页及证据摘要。
type corpusFormulaException struct {
	Document       string `json:"document"`
	InputSHA256    string `json:"input_sha256"`
	FormulaSHA256  string `json:"formula_sha256"`
	Count          int    `json:"count"`
	SourcePDF      string `json:"source_pdf"`
	SourceSHA256   string `json:"source_sha256"`
	SourcePage     int    `json:"source_page"`
	Evidence       string `json:"evidence"`
	EvidenceSHA256 string `json:"evidence_sha256"`
	Reason         string `json:"reason"`
}

type corpusFormulaAllowlist struct {
	Version    int                      `json:"version"`
	Exceptions []corpusFormulaException `json:"exceptions"`
}

func corpusSHA256(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func corpusFileSHA256(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return corpusSHA256(b), nil
}

func loadCorpusFormulaAllowlist(path, corpusRoot string) (corpusFormulaAllowlist, error) {
	var list corpusFormulaAllowlist
	if path == "" {
		return list, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return list, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&list); err != nil {
		return list, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return list, fmt.Errorf("formula allowlist must contain exactly one JSON value")
	}
	if list.Version != 1 {
		return list, fmt.Errorf("unsupported formula allowlist version %d", list.Version)
	}
	seen := map[string]bool{}
	for _, e := range list.Exceptions {
		if strings.TrimSpace(e.Document) == "" || e.Count < 1 || e.SourcePage < 1 || strings.TrimSpace(e.Reason) == "" {
			return list, fmt.Errorf("incomplete source evidence for %q", e.Document)
		}
		for _, h := range []string{e.InputSHA256, e.FormulaSHA256, e.SourceSHA256, e.EvidenceSHA256} {
			if b, err := hex.DecodeString(h); err != nil || len(b) != sha256.Size || h != strings.ToLower(h) {
				return list, fmt.Errorf("invalid SHA-256 for %q", e.Document)
			}
		}
		key := e.Document + "\x00" + e.InputSHA256 + "\x00" + e.FormulaSHA256
		if seen[key] {
			return list, fmt.Errorf("duplicate formula exception for %q", e.Document)
		}
		seen[key] = true
		for _, item := range []struct{ path, root, hash string }{
			{e.SourcePDF, corpusRoot, e.SourceSHA256},
			{e.Evidence, filepath.Dir(path), e.EvidenceSHA256},
		} {
			if item.path == "" {
				return list, fmt.Errorf("missing evidence path for %q", e.Document)
			}
			p := item.path
			if !filepath.IsAbs(p) {
				p = filepath.Join(item.root, filepath.FromSlash(p))
			}
			hash, err := corpusFileSHA256(p)
			if err != nil || hash != item.hash {
				return list, fmt.Errorf("source/evidence fingerprint mismatch for %q (%s)", e.Document, item.path)
			}
		}
	}
	return list, nil
}

var corpusFormulaSourceRe = regexp.MustCompile(`#(?:formulasource|formulaerror)\(("(?:[^"\\]|\\.)*")\)`)

func corpusFormulaErrorCounts(typst string, expected int) (map[string]int, error) {
	counts := map[string]int{}
	matches := corpusFormulaSourceRe.FindAllStringSubmatch(typst, -1)
	if len(matches) != expected {
		return nil, fmt.Errorf("formula error accounting mismatch: extracted %d, reported %d", len(matches), expected)
	}
	for _, m := range matches {
		raw, err := strconv.Unquote(m[1])
		if err != nil {
			return nil, err
		}
		counts[corpusSHA256([]byte(raw))]++
	}
	return counts, nil
}

func checkCorpusFormulaErrors(list corpusFormulaAllowlist, document, input, typst string, expected int) error {
	counts, err := corpusFormulaErrorCounts(typst, expected)
	if err != nil {
		return err
	}
	inputHash := corpusSHA256([]byte(input))
	for _, e := range list.Exceptions {
		if e.Document != document {
			continue
		}
		if e.InputSHA256 != inputHash {
			return fmt.Errorf("formula exception input changed for %q", document)
		}
		if counts[e.FormulaSHA256] != e.Count {
			return fmt.Errorf("formula exception changed or became stale for %q, formula=%s", document, e.FormulaSHA256)
		}
		delete(counts, e.FormulaSHA256)
	}
	if len(counts) != 0 {
		return fmt.Errorf("unapproved FormulaErrors for %q: input=%s formulas=%v", document, inputHash, counts)
	}
	return nil
}

func checkCorpusFormulaCoverage(list corpusFormulaAllowlist, seen map[string]bool) error {
	for _, e := range list.Exceptions {
		if !seen[e.Document] {
			return fmt.Errorf("formula exception document was not tested: %q", e.Document)
		}
	}
	return nil
}

func TestCorpusFormulaGateRejectsUntestedException(t *testing.T) {
	list := corpusFormulaAllowlist{Exceptions: []corpusFormulaException{{Document: "missing.md[raw-en]"}}}
	if err := checkCorpusFormulaCoverage(list, map[string]bool{}); err == nil {
		t.Fatal("untested exception accepted")
	}
	if err := checkCorpusFormulaCoverage(list, map[string]bool{"missing.md[raw-en]": true}); err != nil {
		t.Fatal(err)
	}
}

func TestCorpusFormulaGateRejectsTrailingJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exceptions.json")
	for _, body := range []string{`{"version":1,"exceptions":[]} {}`, `{"version":1,"exceptions":[]} garbage`} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadCorpusFormulaAllowlist(path, t.TempDir()); err == nil {
			t.Fatalf("trailing content accepted: %s", body)
		}
	}
}

func TestCorpusFormulaGateRejectsUnapprovedAndChangedErrors(t *testing.T) {
	input := "neutral input"
	raw := `$\unknown{x}$`
	typ := "#formulasource(" + strconv.Quote(raw) + ")"
	good := corpusFormulaAllowlist{Version: 1, Exceptions: []corpusFormulaException{{Document: "sample.md[bilingual]", InputSHA256: corpusSHA256([]byte(input)), FormulaSHA256: corpusSHA256([]byte(raw)), Count: 1}}}
	for _, tc := range []struct {
		name, document, input, typ string
		count                      int
		list                       corpusFormulaAllowlist
		pass                       bool
	}{
		{"no-error", "other", input, "", 0, corpusFormulaAllowlist{}, true},
		{"unapproved", "sample.md[bilingual]", input, typ, 1, corpusFormulaAllowlist{}, false},
		{"reviewed", "sample.md[bilingual]", input, typ, 1, good, true},
		{"changed-input", "sample.md[bilingual]", input + " changed", typ, 1, good, false},
		{"changed-formula", "sample.md[bilingual]", input, "#formulasource(\"$y$\")", 1, good, false},
		{"count-growth", "sample.md[bilingual]", input, typ + typ, 2, good, false},
		{"stale", "sample.md[bilingual]", input, "", 0, good, false},
		{"other-mode", "sample.md[pure-zh]", input, typ, 1, good, false},
		{"accounting", "sample.md[bilingual]", input, typ, 2, good, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkCorpusFormulaErrors(tc.list, tc.document, tc.input, tc.typ, tc.count)
			if (err == nil) != tc.pass {
				t.Fatalf("error=%v, pass=%v", err, tc.pass)
			}
		})
	}
}

func TestCorpusFormulaGateChecksSourceEvidence(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source.pdf")
	evidence := filepath.Join(root, "review.md")
	if err := os.WriteFile(source, []byte("synthetic source fingerprint"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(evidence, []byte("synthetic page review"), 0600); err != nil {
		t.Fatal(err)
	}
	sourceHash, _ := corpusFileSHA256(source)
	evidenceHash, _ := corpusFileSHA256(evidence)
	e := corpusFormulaException{Document: "sample.md[raw-en]", InputSHA256: sourceHash, FormulaSHA256: sourceHash, Count: 1, SourcePDF: "source.pdf", SourceSHA256: sourceHash, SourcePage: 1, Evidence: "review.md", EvidenceSHA256: evidenceHash, Reason: "Synthetic source page review"}
	path := filepath.Join(root, "exceptions.json")
	write := func(entries []corpusFormulaException) {
		t.Helper()
		b, err := json.Marshal(corpusFormulaAllowlist{Version: 1, Exceptions: entries})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write([]corpusFormulaException{e})
	if _, err := loadCorpusFormulaAllowlist(path, root); err != nil {
		t.Fatal(err)
	}
	write([]corpusFormulaException{e, e})
	if _, err := loadCorpusFormulaAllowlist(path, root); err == nil {
		t.Fatal("duplicate exception accepted")
	}
	write([]corpusFormulaException{e})
	if err := os.WriteFile(source, []byte("changed source"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadCorpusFormulaAllowlist(path, root); err == nil {
		t.Fatal("changed source accepted")
	}
	e.SourcePage = 0
	write([]corpusFormulaException{e})
	if _, err := loadCorpusFormulaAllowlist(path, root); err == nil {
		t.Fatal("missing source page accepted")
	}
}
