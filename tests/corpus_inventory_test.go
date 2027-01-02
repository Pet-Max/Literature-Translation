package tests

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"literature-translation/internal/markdownmeta"
)

type corpusInput struct {
	Document     string `json:"document"`
	Path         string `json:"path"`
	Kind         string `json:"kind"`
	Mode         string `json:"mode"`
	SourcePDF    string `json:"source_pdf"`
	Derived      bool   `json:"derived"`
	FileSHA256   string `json:"file_sha256"`
	SourceSHA256 string `json:"source_sha256"`
}

type corpusManifest struct {
	Version int            `json:"version"`
	Root    string         `json:"root"`
	Counts  map[string]int `json:"counts"`
	Inputs  []corpusInput  `json:"inputs"`
}

// corpusChineseVariants 依据显式成对双语元数据或 _pure_zh 文件名区分译文模式；
// 未标注边界的既有译文须先显式迁移，不能静默将同一份未标注文本重复计入两种模式。
func corpusChineseVariants(path, md string) ([]corpusInput, error) {
	markers := corpusMetadataLines(md)
	inside, pairs := false, 0
	for i := range strings.Split(md, "\n") {
		switch markers[i] {
		case markdownmeta.BilingualStart:
			if inside {
				return nil, fmt.Errorf("nested bilingual start in %s", path)
			}
			inside = true
		case markdownmeta.BilingualEnd:
			if !inside {
				return nil, fmt.Errorf("orphan bilingual end in %s", path)
			}
			inside = false
			pairs++
		}
	}
	if inside {
		return nil, fmt.Errorf("unclosed bilingual pair in %s", path)
	}
	storedPure := strings.HasSuffix(strings.ToLower(path), "_pure_zh.md")
	if storedPure {
		if pairs != 0 {
			return nil, fmt.Errorf("pure translation has bilingual metadata: %s", path)
		}
		return []corpusInput{{Kind: "pure-zh", Mode: "pure-zh"}}, nil
	}
	if pairs == 0 {
		return nil, fmt.Errorf("translation mode is undeclared: %s", path)
	}
	return []corpusInput{{Kind: "bilingual", Mode: "bilingual"}, {Kind: "derived-pure-zh", Mode: "pure-zh", Derived: true}}, nil
}

// 仅围栏代码块和缩进代码块之外的独立元数据行才声明翻译模式。
func corpusMetadataLines(md string) map[int]string {
	markers := map[int]string{}
	var fence byte
	width := 0
	for i, line := range strings.Split(md, "\n") {
		line = strings.TrimSuffix(line, "\r")
		trim := strings.TrimLeft(line, " ")
		indent := len(line) - len(trim)
		if indent > 3 || strings.HasPrefix(trim, "\t") {
			continue
		}
		if len(trim) > 0 && (trim[0] == '`' || trim[0] == '~') {
			n := 0
			for n < len(trim) && trim[n] == trim[0] {
				n++
			}
			if fence != 0 {
				if trim[0] == fence && n >= width && strings.TrimSpace(trim[n:]) == "" {
					fence, width = 0, 0
				}
				continue
			}
			if n >= 3 && (trim[0] != '`' || !strings.Contains(trim[n:], "`")) {
				fence, width = trim[0], n
				continue
			}
		}
		if fence == 0 {
			text := strings.TrimSpace(trim)
			if text == markdownmeta.BilingualStart || text == markdownmeta.BilingualEnd {
				markers[i] = text
			}
		}
	}
	return markers
}

func stripBilingualToPureZH(md string) (string, error) {
	markers := corpusMetadataLines(md)
	var out strings.Builder
	start, last, offset := -1, 0, 0
	for i, line := range strings.Split(md, "\n") {
		switch markers[i] {
		case markdownmeta.BilingualStart:
			if start >= 0 {
				return "", fmt.Errorf("nested bilingual metadata")
			}
			marker := offset + strings.Index(line, markdownmeta.BilingualStart)
			out.WriteString(md[last:marker])
			start = marker + len(markdownmeta.BilingualStart)
		case markdownmeta.BilingualEnd:
			if start < 0 {
				return "", fmt.Errorf("orphan bilingual metadata")
			}
			marker := offset + strings.Index(line, markdownmeta.BilingualEnd)
			block := strings.Split(strings.TrimSpace(md[start:marker]), "\n")
			end, quoted := len(block), false
			for end > 0 {
				text := strings.TrimSpace(block[end-1])
				// 装配器会为原文的空行也添加 "> " 前缀；
				// 紧邻的非引用空行属于双语对分隔边界，跨越该边界会误吞译文中的引用块。
				if strings.HasPrefix(text, ">") {
					quoted = true
					end--
					continue
				}
				break
			}
			if !quoted {
				return "", fmt.Errorf("bilingual pair has no trailing original quotation")
			}
			zh := strings.TrimSpace(strings.Join(block[:end], "\n"))
			if zh != "" {
				out.WriteString(zh)
				out.WriteString("\n\n")
			}
			last, start = marker+len(markdownmeta.BilingualEnd), -1
		}
		offset += len(line) + 1
	}
	if start >= 0 {
		return "", fmt.Errorf("unclosed bilingual metadata")
	}
	out.WriteString(md[last:])
	return out.String(), nil
}

func corpusRelativeFile(root, rel string) (string, error) {
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("expected relative corpus path: %q", rel)
	}
	p := filepath.Join(root, filepath.FromSlash(rel))
	r, err := filepath.Rel(root, p)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("corpus path escapes root: %q", rel)
	}
	return p, nil
}

func discoverCorpusInputs(root string) ([]corpusInput, error) {
	var inputs []corpusInput
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
			return nil
		}
		parent := filepath.Base(filepath.Dir(path))
		var variants []corpusInput
		pdfDir := "en-pdf"
		switch parent {
		case "en-md":
			variants = []corpusInput{{Kind: "raw-en", Mode: "raw-en"}}
		case "en-md-pipeline":
			variants = []corpusInput{{Kind: "pipeline-en", Mode: "raw-en"}}
		case "02_en_md":
			pdfDir = "01_en_pdf"
			variants = []corpusInput{{Kind: "archive-en", Mode: "archive-en"}}
		case "03_zh_md":
			if !strings.HasSuffix(strings.ToLower(entry.Name()), "_zh.md") {
				return fmt.Errorf("translation filename does not declare a supported mode: %s", path)
			}
			pdfDir = "01_en_pdf"
			md, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			variants, err = corpusChineseVariants(path, string(md))
			if err != nil {
				return err
			}
		default:
			return nil
		}
		pdfs, err := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(path)), pdfDir, "*.pdf"))
		if err != nil {
			return err
		}
		if len(pdfs) != 1 {
			return fmt.Errorf("expected one source PDF for %s, got %d", path, len(pdfs))
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		sourceRel, err := filepath.Rel(root, pdfs[0])
		if err != nil {
			return err
		}
		fileHash, err := corpusFileSHA256(path)
		if err != nil {
			return err
		}
		sourceHash, err := corpusFileSHA256(pdfs[0])
		if err != nil {
			return err
		}
		for _, v := range variants {
			v.Path = filepath.ToSlash(rel)
			v.SourcePDF = filepath.ToSlash(sourceRel)
			v.FileSHA256, v.SourceSHA256 = fileHash, sourceHash
			v.Document = v.Path + "[" + v.Mode + "]"
			inputs = append(inputs, v)
		}
		return nil
	})
	sort.Slice(inputs, func(i, j int) bool { return inputs[i].Document < inputs[j].Document })
	if err == nil && len(inputs) == 0 {
		err = fmt.Errorf("no corpus inputs discovered")
	}
	return inputs, err
}

func checkCorpusManifest(path string, inputs []corpusInput) error {
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var manifest corpusManifest
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&manifest); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("corpus manifest must contain exactly one JSON value")
	}
	if manifest.Version != 1 || len(manifest.Inputs) == 0 || len(manifest.Inputs) != len(inputs) {
		return fmt.Errorf("corpus manifest coverage mismatch: expected %d, found %d", len(manifest.Inputs), len(inputs))
	}
	actual := map[string]corpusInput{}
	counts := map[string]int{}
	for _, in := range inputs {
		if _, exists := actual[in.Document]; exists {
			return fmt.Errorf("duplicate discovered input %q", in.Document)
		}
		actual[in.Document] = in
		counts[in.Kind]++
	}
	seen := map[string]bool{}
	for _, expected := range manifest.Inputs {
		if seen[expected.Document] || actual[expected.Document] != expected {
			return fmt.Errorf("corpus input missing, duplicated, changed or mislabeled: %q", expected.Document)
		}
		seen[expected.Document] = true
	}
	if len(counts) != len(manifest.Counts) {
		return fmt.Errorf("corpus manifest category count mismatch")
	}
	for kind, n := range counts {
		if manifest.Counts[kind] != n {
			return fmt.Errorf("corpus manifest %s count mismatch: expected %d, found %d", kind, manifest.Counts[kind], n)
		}
	}
	return nil
}

func TestCorpusChineseVariants(t *testing.T) {
	pair := markdownmeta.BilingualPair("译文", "> Original")
	for _, tc := range []struct {
		name, path, md string
		count          int
	}{
		{"bilingual", "neutral_zh.md", pair, 2},
		{"stored-pure", "neutral_pure_zh.md", "译文", 1},
		{"undeclared", "neutral_zh.md", "译文", 0},
		{"conflicting-name", "neutral_pure_zh.md", pair, 0},
		{"unclosed", "neutral_zh.md", markdownmeta.BilingualStart, 0},
		{"orphan", "neutral_zh.md", markdownmeta.BilingualEnd + pair, 0},
		{"nested", "neutral_zh.md", markdownmeta.BilingualStart + "\n" + pair, 0},
		{"fenced-literal", "neutral_pure_zh.md", "````markdown\n```\n" + pair + "\n````", 1},
		{"indented-literal", "neutral_pure_zh.md", "    " + markdownmeta.BilingualStart, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := corpusChineseVariants(tc.path, tc.md)
			if tc.count == 0 {
				if err == nil {
					t.Fatal("invalid mode accepted")
				}
				return
			}
			if err != nil || len(got) != tc.count {
				t.Fatalf("variants=%v error=%v", got, err)
			}
			if tc.count == 1 && (got[0].Derived || got[0].Mode != "pure-zh") {
				t.Fatalf("stored pure translation mislabeled: %+v", got)
			}
		})
	}
}

func TestCorpusPureDerivationPreservesLiteralMetadata(t *testing.T) {
	literal := "````markdown\n" + markdownmeta.BilingualStart + "\ncode\n" + markdownmeta.BilingualEnd + "\n````\n\n"
	input := literal + markdownmeta.BilingualPair("正文\n\n> 中文引用\n\n末段", "> Original\n> continuation") + "\n尾段"
	got, err := stripBilingualToPureZH(input)
	if err != nil || !strings.HasPrefix(got, literal) || !strings.Contains(got, "> 中文引用") || !strings.Contains(got, "末段") || !strings.HasSuffix(got, "尾段") || strings.Contains(got, "> Original") {
		t.Fatalf("unsafe derivation: %q error=%v", got, err)
	}
	for _, invalid := range []string{markdownmeta.BilingualStart, markdownmeta.BilingualEnd, markdownmeta.BilingualPair("正文", "unquoted original")} {
		if _, err := stripBilingualToPureZH(invalid); err == nil {
			t.Fatal("invalid pair silently derived")
		}
	}
}

func TestCorpusPureDerivationPreservesTrailingTranslatedQuotation(t *testing.T) {
	for _, translated := range []string{
		"正文\n\n> 引用译文\n>\n> 第二段",
		"正文\n\n> | 列一 | 列二 |\n> | --- | --- |\n> | 甲 | 乙 |",
		"> 全文均为引用\n>> 嵌套引用",
	} {
		original := "> Original\n> \n> continuation\n>> nested quotation"
		input := markdownmeta.BilingualPair(translated, original)
		got, err := stripBilingualToPureZH(input)
		if err != nil || strings.TrimSpace(got) != translated {
			t.Fatalf("translated quotation changed: got=%q want=%q error=%v", got, translated, err)
		}
		again, err := stripBilingualToPureZH(got)
		if err != nil || again != got {
			t.Fatalf("derivation is not idempotent: error=%v", err)
		}
	}
}

func TestCorpusDiscoveryRequiresInputsAndSourceIdentity(t *testing.T) {
	root := t.TempDir()
	if _, err := discoverCorpusInputs(root); err == nil {
		t.Fatal("empty corpus accepted")
	}
	mdDir := filepath.Join(root, "subject", "neutral", "en-md")
	if err := os.MkdirAll(mdDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mdDir, "neutral.md"), []byte("# Heading\n\nText"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := discoverCorpusInputs(root); err == nil {
		t.Fatal("missing source accepted")
	}
	pdfDir := filepath.Join(filepath.Dir(mdDir), "en-pdf")
	if err := os.MkdirAll(pdfDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pdfDir, "neutral.pdf"), []byte("synthetic identity fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := discoverCorpusInputs(root)
	if err != nil || len(got) != 1 || got[0].Kind != "raw-en" || got[0].SourceSHA256 == "" {
		t.Fatalf("discovery=%v error=%v", got, err)
	}
	if err := os.WriteFile(filepath.Join(pdfDir, "ambiguous.pdf"), []byte("second source"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := discoverCorpusInputs(root); err == nil {
		t.Fatal("ambiguous source accepted")
	}
}

func TestCorpusManifestRejectsMissingChangedAndDuplicateInputs(t *testing.T) {
	in := corpusInput{Document: "neutral.md[raw-en]", Path: "neutral.md", Kind: "raw-en", Mode: "raw-en", FileSHA256: strings.Repeat("a", 64)}
	manifest := corpusManifest{Version: 1, Counts: map[string]int{"raw-en": 1}, Inputs: []corpusInput{in}}
	p := filepath.Join(t.TempDir(), "manifest.json")
	b, _ := json.Marshal(manifest)
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkCorpusManifest(p, []corpusInput{in}); err != nil {
		t.Fatal(err)
	}
	changed := in
	changed.FileSHA256 = strings.Repeat("b", 64)
	for _, actual := range [][]corpusInput{nil, {changed}, {in, in}} {
		if err := checkCorpusManifest(p, actual); err == nil {
			t.Fatal("missing, changed or duplicate corpus input accepted")
		}
	}
	for _, rel := range []string{"../outside.md", "", string(filepath.Separator) + "outside.md"} {
		if _, err := corpusRelativeFile(t.TempDir(), rel); err == nil {
			t.Fatal("invalid corpus path accepted")
		}
	}
	for _, content := range []string{string(b) + "{}", strings.TrimSuffix(string(b), "}") + `,"unknown":true}`} {
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if err := checkCorpusManifest(p, []corpusInput{in}); err == nil {
			t.Fatal("ambiguous or unknown manifest data accepted")
		}
	}
}

func TestCorpusDiscoveryRejectsUndeclaredTranslation(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "neutral", "03_zh_md")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "unexpected.md"), []byte("译文"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := discoverCorpusInputs(root); err == nil {
		t.Fatal("translation silently omitted")
	}
}
