package typstconv

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/pdftext"
)

func TestKatexBundleSHA256(t *testing.T) {
	p := filepath.Join("..", "render", "assets", "katex", "katex.min.js")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read katex.min.js: %v", err)
	}
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if got != katexBundleSHA256 {
		t.Fatalf("katex.min.js SHA-256 = %s, want %s (regenerate katex_tables.go)", got, katexBundleSHA256)
	}
}

func TestFormulaCoreClassification(t *testing.T) {
	cases := []struct {
		name    string
		tex     string
		display bool
		want    FormulaKind
	}{
		{"simple_inline", `x^2 + \alpha`, false, FormulaConverted},
		{"frac_display", `\frac{a+b}{c}`, true, FormulaConverted},
		{"equivq_red", `\equivq`, false, FormulaRed},
		{"no_such_env_red", `\begin{nonexistentenv} a \end{nonexistentenv}`, true, FormulaRed},
		{"env_mismatch_red", `\begin{matrix} a \end{pmatrix}`, true, FormulaRed},
		{"inline_tag_red", `\tag{1} x`, false, FormulaRed},
		{"display_tag_ok", `\tag{1} x`, true, FormulaConverted},
		{"comment_hides_undef", "x % \\equivq\n + y", false, FormulaConverted},
		{"verb_hides_undef", `\verb|\equivq| + x`, false, FormulaConverted},
		{"double_backslash_display_equivq", `\\equivq`, true, FormulaConverted},
		{"text_or_math_math_ok", `\TextOrMath{\equivq}{x}`, false, FormulaConverted},
		{"text_or_math_text_branch_red", `\text{\TextOrMath{\equivq}{x}}`, false, FormulaRed},
		{"text_or_math_math_branch", `\TextOrMath{x}{\equivq}`, false, FormulaRed},
		{"macro_def_unsupported", `\def\foo{x} \foo`, false, FormulaUnsupported},
		{"firstoftwo_unsupported", `\@firstoftwo{a}{\equivq}`, false, FormulaUnsupported},
		{"double_sup_red", `x^2'`, false, FormulaRed},
		{"prime_then_sup_ok", `x'^2`, false, FormulaConverted},
		{"limits_on_x_red", `x\limits^2`, false, FormulaRed},
		{"limits_on_sum_ok", `\sum\limits_{i=1}^n i`, false, FormulaConverted},
		{"bare_frac_in_sup_ok", `x^\frac{1}{2}`, false, FormulaConverted},
		{"bare_sum_in_sup_red", `x^\sum`, false, FormulaRed},
		{"left_bad_delim_red", `\left x \right)`, false, FormulaRed},
		{"infix_over", `{a + b \over c + d}`, false, FormulaConverted},
		{"href_red_name", `\href{https://example.com}{click}`, false, FormulaConverted},
		{"href_bad_second_arg_red", `\href{https://example.com}{\equivq}`, false, FormulaRed},
		{"hspace_empty_red", `\hspace{}`, false, FormulaRed},
		{"kern_empty_ok", `\kern{}`, false, FormulaConverted},
		{"ctrl_accents_math", `\'a ` + "\\`a" + ` \^a \"a \~a \=a \.a`, false, FormulaConverted},
		{"ctrl_accents_text", `\text{\'a ` + "\\`a" + ` \^a \"a \~a \=a \.a}`, false, FormulaConverted},
		{"text_commas_bangs", `\text{,, !! --- -- '' ` + "``" + `}`, false, FormulaConverted},
		// 编号环境前后含其他内容一律判为不支持；仅注释/空白仍通过。
		{"auto_env_trailing_plus_y", `\begin{equation}x\end{equation}+y`, true, FormulaUnsupported},
		{"auto_env_trailing_sup", `\begin{equation}x\end{equation}^2`, true, FormulaUnsupported},
		{"auto_env_trailing_matrix", `\begin{equation}x\end{equation}\begin{matrix}y\end{matrix}`, true, FormulaUnsupported},
		{"auto_env_leading_plus", `a + \begin{equation}x\end{equation}`, true, FormulaUnsupported},
		{"auto_env_nested_in_matrix", `\begin{matrix}\begin{equation}x\end{equation}\end{matrix}`, true, FormulaUnsupported},
		{"auto_env_comments_spaces_ok", "  % lead\n\\begin{equation}x\\end{equation} % tail\n  ", true, FormulaConverted},
		// 展开控制命令判不支持；判红前执行全公式上下文范围审计。
		{"noexpand_frac_unsupported", `\noexpand\frac{1}{2}`, false, FormulaUnsupported},
		{"noexpand_sqrt_unsupported", `\noexpand\sqrt{x}`, false, FormulaUnsupported},
		{"expandafter_unsupported", `\expandafter\frac{1}{2}`, false, FormulaUnsupported},
		{"red_followed_by_def_unsupported", `\equivq + \def\foo{x}\foo`, false, FormulaUnsupported},
		{"red_followed_by_noexpand_unsupported", `\equivq + \noexpand\bar`, false, FormulaUnsupported},
		{"red_followed_by_firstoftwo_unsupported", `\equivq + \@firstoftwo{a}{b}`, false, FormulaUnsupported},
		{"red_syntax_followed_by_def_unsupported", `x^2' + \def\foo{x}`, false, FormulaUnsupported},
		{"red_followed_by_char_unsupported", `\equivq + \char` + "`a", false, FormulaUnsupported},
		{"text_textormath_def_unsupported", `\text{\TextOrMath{\def\foo{x}}{\equivq}}`, false, FormulaUnsupported},
		{"red_with_comment_def_stays_red", "\\equivq % \\def\\foo{x}\n", false, FormulaRed},
		{"red_with_verb_def_stays_red", `\equivq + \verb|\def\foo{x}|`, false, FormulaRed},
		{"math_textormath_ignored_def_stays_red", `\TextOrMath{\def\foo{x}}{\equivq}`, false, FormulaRed},
		{"href_raw_url_def_body_red_stays_red", `\href{https://example.com/\def}{\equivq}`, false, FormulaRed},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Formula(tc.tex, tc.display)
			if got.Kind != tc.want {
				t.Fatalf("Formula(%q, %v) kind = %v (reason=%q), want %v", tc.tex, tc.display, got.Kind, got.Reason, tc.want)
			}
		})
	}
}

func TestFormulaDifferentialFromEnv(t *testing.T) {
	inPath := os.Getenv("TYPSTCONV_DIFF_JSONL")
	if inPath == "" {
		if os.Getenv("TYPSTCONV_STRICT_ACCEPTANCE") == "1" {
			t.Fatal("TYPSTCONV_DIFF_JSONL required in strict acceptance mode")
		}
		t.Skip("TYPSTCONV_DIFF_JSONL not set")
	}
	outPath := os.Getenv("TYPSTCONV_DIFF_OUT")

	type inRow struct {
		Case     string `json:"case"`
		Display  bool   `json:"display"`
		Tex      string `json:"tex"`
		Count    int    `json:"count"`
		KatexOk  bool   `json:"katexOk"`
		KatexErr string `json:"katexErr"`
	}
	type outRow struct {
		inRow
		Kind   uint8        `json:"kind"`
		Code   string       `json:"code,omitempty"`
		Tag    string       `json:"tag,omitempty"`
		Star   bool         `json:"star,omitempty"`
		Env    string       `json:"env,omitempty"`
		Rows   []FormulaRow `json:"rows,omitempty"`
		Pos    int          `json:"pos,omitempty"`
		Reason string       `json:"reason,omitempty"`
	}

	f, err := os.Open(inPath)
	if err != nil {
		t.Fatalf("open input: %v", err)
	}
	defer f.Close()

	var bw *bufio.Writer
	if outPath != "" {
		outF, err := os.Create(outPath)
		if err != nil {
			t.Fatalf("create output: %v", err)
		}
		defer outF.Close()
		bw = bufio.NewWriter(outF)
		defer bw.Flush()
	}

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	var counts [3]int
	var katexPassTypstRed, katexFailTypstPass int
	for sc.Scan() {
		var r inRow
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatalf("decode row: %v", err)
		}
		res := Formula(r.Tex, r.Display)
		counts[res.Kind]++
		if r.KatexOk && res.Kind == FormulaRed {
			katexPassTypstRed++
			t.Logf("UNEXPECTED RED [%s disp=%v] tex=%q reason=%q", r.Case, r.Display, r.Tex, res.Reason)
		}
		if !r.KatexOk && res.Kind == FormulaConverted {
			katexFailTypstPass++
			t.Logf("UNEXPECTED PASS [%s disp=%v] tex=%q katexErr=%q", r.Case, r.Display, r.Tex, r.KatexErr)
		}
		if bw != nil {
			b, err := json.Marshal(outRow{
				inRow: r, Kind: uint8(res.Kind), Code: res.Code, Tag: res.Tag,
				Star: res.Star, Env: res.Env, Rows: res.Rows, Pos: res.Pos, Reason: res.Reason,
			})
			if err != nil {
				t.Fatalf("marshal row: %v", err)
			}
			bw.Write(b)
			bw.WriteByte('\n')
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	t.Logf("Differential summary: converted=%d red=%d unsupported=%d unexpectedRed=%d unexpectedPass=%d",
		counts[0], counts[1], counts[2], katexPassTypstRed, katexFailTypstPass)
	if katexPassTypstRed > 0 || katexFailTypstPass > 0 {
		t.Fatalf("differential parity violations: unexpectedRed=%d unexpectedPass=%d", katexPassTypstRed, katexFailTypstPass)
	}
}

func TestAllTablesFormulaAndTypst(t *testing.T) {
	type microCase struct {
		name    string
		tex     string
		display bool
	}
	var cases []microCase
	for _, s := range katexSymbols {
		cases = append(cases, microCase{"sym/" + s.name, `\` + s.name, s.limits})
	}
	for _, s := range katexTextSymbols {
		cases = append(cases, microCase{"textsym/" + s.name, `\text{\` + s.name + ` x}`, false})
	}
	for _, c := range katexChars {
		cases = append(cases, microCase{"char/" + c.char, c.char, false})
	}
	for _, a := range katexRawAccents {
		cases = append(cases, microCase{"accent/" + a.char, a.char, false})
	}
	for _, s := range katexScriptChars {
		cases = append(cases, microCase{"script/" + s.char, "x" + s.char, false})
	}
	for _, n := range katexNotForms {
		cases = append(cases, microCase{"not/" + n.base, `\not ` + n.base, false})
	}
	for name, e := range texEnvs {
		body := `a & b \\ c & d`
		switch name {
		case "equation", "equation*", "gather", "gather*", "gathered", "subarray":
			body = `a + b`
		}
		prefix := ""
		switch {
		case e.colArg && e.oneCol:
			prefix = "{c}"
		case e.colArg:
			prefix = "{cc}"
		case e.pairArg:
			prefix = "{1}"
		case e.alignArg:
			prefix = "[l]"
		}
		cases = append(cases, microCase{"env/" + name, `\begin{` + name + `}` + prefix + body + `\end{` + name + `}`, true})
	}
	cmdSamples := []struct {
		name string
		tex  string
		disp bool
	}{
		{"frac", `\frac{a}{b}`, false},
		{"dfrac", `\dfrac{a}{b}`, false},
		{"tfrac", `\tfrac{a}{b}`, true},
		{"binom", `\binom{n}{k}`, false},
		{"genfrac", `\genfrac{(}{)}{0pt}{0}{a}{b}`, false},
		{"sqrt", `\sqrt[3]{x+1}`, false},
		{"accents", `\hat{x}\widehat{xy}\tilde{x}\widetilde{xy}\bar{x}\vec{x}\dot{x}\ddot{x}\dddot{x}\ddddot{x}\acute{x}\grave{x}\breve{x}\check{x}\widecheck{xy}\mathring{x}`, false},
		{"textaccents", `\text{\c{c}\H{o}\u{a}\v{s}\r{a}\'{e}\` + "`" + `{e}\^{e}\"{e}\~{n}\={a}\.{z}}`, false},
		{"lines_braces", `\overline{a+b}+\underline{c}+\text{\underline{u}\underbar{v}}+\overbrace{x+y}^{n}+\underbrace{x+y}_{n}`, false},
		{"attach", `\overset{a}{X}+\underset{b}{X}+\stackrel{?}{=}`, false},
		{"arrows", `\xleftarrow[b]{a}\xrightarrow{f}\xleftrightarrow{g}\xLeftarrow{h}\xRightarrow{i}\xLeftrightarrow{j}\xhookleftarrow{k}\xhookrightarrow{l}\xmapsto{m}\xtwoheadleftarrow{n}\xtwoheadrightarrow{o}`, false},
		{"fonts", `\mathrm{Ab1}\mathit{Ab1}\mathbf{Ab1}\mathnormal{Ab1}\mathbb{R}\mathcal{C}\mathfrak{g}\mathscr{S}\mathsf{sf1}\mathtt{tt1}\mathsfit{si}\boldsymbol{\alpha x}\bm{x}\pmb{y}`, false},
		{"font_switches", `{\bf X}{\it y}{\rm Z}{\sf s}{\tt t}{\cal C}`, false},
		{"styles_sizes", `{\displaystyle a}{\textstyle b}{\scriptstyle c}{\scriptscriptstyle d}{\tiny a}{\Huge b}`, false},
		{"operatorname", `\operatorname{sgn}(x)+\operatorname*{argmax}_x f+\operatorname{\iota/h}+\operatorname{\mathrm{Re}}`, true},
		{"mathop", `\mathop{\oplus}\limits_{i}`, true},
		{"classes", `\mathbin{a}\mathrel{b}\mathord{c}\mathopen{d}\mathclose{e}\mathpunct{f}\mathinner{g}`, false},
		{"text_cmds", `\text{a}\textrm{b}\textnormal{c}\textup{d}\textmd{e}\textsf{f}\texttt{g}\textbf{h}\textit{i}\emph{j}`, false},
		{"boxes", `\boxed{x}+\text{\fbox{y}}+\phantom{z}+\mathstrut+\smash{w}+\rule[1pt]{2pt}{3pt}+\raisebox{2pt}{u}+\cancel{a}+\xcancel{b}`, false},
		{"colors", `\textcolor{#abc}{x}+\textcolor{red}{y}+{\color{#123456} z}+\colorbox{yellow}{a}+\fcolorbox{red}{blue}{b}`, false},
		{"big_left", `\bigl(a\bigm|b\bigr)+\left\{x\middle|y\right\}`, false},
		{"spaces", `a\quad b\qquad c\enspace d\enskip e\thinspace f\medspace g\thickspace h\negthinspace i\negmedspace j\negthickspace k\nobreakspace l\space m\kern 1em\hspace{1em}\hspace*{1em}\allowbreak\nobreak`, false},
		{"mod", `a\bmod b+c\pmod{m}+d\pod{m}+e\mod{m}`, true},
		{"not", `\not=\not\in\not\equiv\not x`, false},
		{"choice", `\mathchoice{a}{b}{c}{d}`, false},
		{"substack", `\sum_{\substack{i=1\\j=2}} x`, true},
		{"red_names", `\href{https://example.com}{t}+\url{https://example.com}+\htmlId{id}{x}+\htmlClass{c}{x}+\htmlStyle{color:red}{x}+\htmlData{a=1}{x}+\includegraphics{a.png}`, false},
		{"ctrl_syms", `\,\:\>\;\!\ \{\}\ \|\#\$\%\&\_\~{a}`, false},
		{"extra_syms", `\vdots\AA\aa\text{\AA\aa\vdots}`, false},
	}
	for _, s := range cmdSamples {
		cases = append(cases, microCase{"cmd/" + s.name, s.tex, s.disp})
	}

	var typstDoc strings.Builder
	typstDoc.WriteString("#set page(width: auto, height: auto)\n")
	for i, tc := range cases {
		res := Formula(tc.tex, tc.display)
		if res.Kind != FormulaConverted {
			t.Fatalf("case %s (%q) failed: kind=%v reason=%q", tc.name, tc.tex, res.Kind, res.Reason)
		}
		if res.Env != "" {
			for _, row := range res.Rows {
				typstDoc.WriteString(fmt.Sprintf("// %d %s\n$ %s $\n\n", i, tc.name, strings.Join(row.Cells, " ")))
			}
		} else if tc.display {
			typstDoc.WriteString(fmt.Sprintf("// %d %s\n$ %s $\n\n", i, tc.name, res.Code))
		} else {
			typstDoc.WriteString(fmt.Sprintf("// %d %s\n$%s$\n\n", i, tc.name, res.Code))
		}
	}

	if typstBin := findOptionalBin("TYPST_BIN", "typst"); typstBin != "" {
		outPDF := filepath.Join(t.TempDir(), "tables.pdf")
		cmd := exec.Command(typstBin, "compile", "--diagnostic-format", "short", "-", outPDF)
		cmd.Stdin = strings.NewReader(typstDoc.String())
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil || strings.TrimSpace(stderr.String()) != "" {
			lines := strings.Split(typstDoc.String(), "\n")
			tail := lines
			if len(tail) > 40 {
				tail = tail[len(tail)-40:]
			}
			t.Fatalf("typst compile failed (%v): %s\ntail:\n%s", err, stderr.String(), strings.Join(tail, "\n"))
		}
		t.Logf("Verified %d micro-cases compiled cleanly with %s", len(cases), typstBin)
	}

	if nodeBin := findOptionalBin("NODE_BIN", "node"); nodeBin != "" {
		katexPath, err := filepath.Abs(filepath.Join("..", "render", "assets", "katex", "katex.min.js"))
		if err != nil {
			t.Fatal(err)
		}
		type kItem struct {
			Name    string `json:"name"`
			Tex     string `json:"tex"`
			Display bool   `json:"display"`
		}
		var payload []kItem
		for _, tc := range cases {
			payload = append(payload, kItem{tc.name, tc.tex, tc.display})
		}
		rawJSON, _ := json.Marshal(payload)
		script := `
const katex = require(process.argv[1]);
const items = JSON.parse(require('fs').readFileSync(0, 'utf8'));
for (const it of items) {
  try {
    const html = katex.renderToString(it.tex, { displayMode: it.display, throwOnError: true, macros: { "\\pmb": "\\boldsymbol", "\\bm": "\\boldsymbol" } });
    if (/katex-error|merror/.test(html)) {
      console.error("FAIL merror:", it.name, it.tex);
      process.exitCode = 1;
    }
  } catch (e) {
    console.error("FAIL throw:", it.name, it.tex, e.message);
    process.exitCode = 1;
  }
}
`
		cmd := exec.Command(nodeBin, "-e", script, katexPath)
		cmd.Stdin = bytes.NewReader(rawJSON)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err != nil {
			t.Fatalf("katex micro-cases failed (%v):\n%s", err, out.String())
		}
		t.Logf("Verified %d micro-cases accepted by KaTeX via %s", len(cases), nodeBin)
	}
}

func findOptionalBin(envName, exeName string) string {
	if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
		return v
	}
	if os.Getenv("TYPSTCONV_STRICT_ACCEPTANCE") == "1" {
		return ""
	}
	if p, err := exec.LookPath(exeName); err == nil {
		return p
	}
	return ""
}

// TestFormulaAttachSemanticsNoLiteralBrackets 验证 \overset/\underset/\stackrel 既不引入字面方括号，
// 且空附注、多字符附注、复杂表达式与上下标组合都能正确编译并保留语义内容。
func TestFormulaAttachSemanticsNoLiteralBrackets(t *testing.T) {
	samples := []struct {
		name      string
		tex       string
		mustHave  []string
		forbidSub []string
	}{
		{"overset_single", `\overset{a}{x}`, []string{"x", "a"}, []string{"[", "]"}},
		{"underset_single", `\underset{b}{y}`, []string{"y", "b"}, []string{"[", "]"}},
		{"stackrel_rel", `\stackrel{?}{=}`, []string{"=", "?"}, []string{"[", "]"}},
		{"overset_empty", `\overset{}{x}`, []string{"x"}, []string{"[", "]", "nothing"}},
		{"underset_multi", `\underset{a+b}{X}_i^2`, []string{"X", "a", "b", "i", "2"}, []string{"[", "]"}},
		{"overset_text", `\overset{\text{def}}{=}`, []string{"=", "def"}, []string{"[", "]"}},
		{"leading_sup_ca40", `^{40}\text{Ca}^{+}`, []string{"40", "Ca", "+"}, []string{"nothing"}},
		{"empty_group_sup_yb171", `{}^{171}\text{Yb}^{+}`, []string{"171", "Yb", "+"}, []string{"nothing"}},
		{"leading_sub_2f1", `{}_2 F_1`, []string{"2", "F", "1"}, []string{"nothing"}},
		{"switch_script", `\bf ^2`, []string{"2"}, []string{"nothing"}},
	}

	var typDoc strings.Builder
	typDoc.WriteString("#set page(width: 240pt, height: auto)\n")
	for _, tc := range samples {
		res := Formula(tc.tex, false)
		if res.Kind != FormulaConverted {
			t.Fatalf("%s: expected FormulaConverted, got %v (%q)", tc.name, res.Kind, res.Reason)
		}
		for _, bad := range tc.forbidSub {
			if strings.Contains(res.Code, bad) {
				t.Fatalf("%s: generated Typst code %q contains forbidden %q", tc.name, res.Code, bad)
			}
		}
		typDoc.WriteString("$ " + res.Code + " $\n\n")
	}

	typstBin := findOptionalBin("TYPST_BIN", "typst")
	if typstBin == "" {
		if os.Getenv("TYPSTCONV_STRICT_ACCEPTANCE") == "1" {
			t.Fatal("TYPST_BIN required in strict acceptance mode")
		}
		t.Skip("TYPST_BIN not set")
	}
	outPDF := filepath.Join(t.TempDir(), "attach_semantics.pdf")
	cmd := exec.Command(typstBin, "compile", "--diagnostic-format", "short", "-", outPDF)
	cmd.Stdin = strings.NewReader(typDoc.String())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil || strings.TrimSpace(stderr.String()) != "" {
		t.Fatalf("typst compile attach semantics failed (%v): %s\nsrc:\n%s", err, stderr.String(), typDoc.String())
	}
	extracted, err := pdftext.ExtractText(outPDF)
	if err != nil {
		t.Fatalf("ExtractText: %v", err)
	}
	if strings.ContainsAny(extracted, "[]∅") {
		t.Fatalf("extracted PDF text unexpectedly contains literal brackets or empty-set: %q", extracted)
	}
	for _, want := range []string{"?", "=", "def", "40", "Ca", "171", "Yb"} {
		if !strings.Contains(extracted, want) {
			t.Fatalf("extracted PDF text missing expected %q: %q", want, extracted)
		}
	}
}
