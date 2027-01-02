// literature-translation — Literature Translation 命令行版（GUI 与本 CLI 共用 internal/pipeline 核心编排）。
//
//	literature-translation check              预检：配置 / 内置 Go 引擎 / 所选导出引擎
//	literature-translation run paper.pdf      全流程：解析 → 校准 → 翻译 → 导出中文 PDF
//	literature-translation translate doc.md   翻译已有 MD 并导出（跳过解析）
//	literature-translation print doc.md       本地排版导出 PDF（不翻译）
//	literature-translation calibrate doc.md paper.pdf
//	                                          离线重跑校准（不翻译、不烧配额）
//	literature-translation font add|list|use|remove  字体管理
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"literature-translation/internal/config"
	"literature-translation/internal/export"
	"literature-translation/internal/fonts"
	"literature-translation/internal/pipeline"
	"literature-translation/internal/version"
)

func main() {
	if handled, code := export.HandleWorker(os.Args[1:]); handled {
		os.Exit(code)
	}
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "check":
		err = checkCmd()
	case "print":
		err = printCmd(os.Args[2:])
	case "run":
		err = runCmd(os.Args[2:])
	case "translate":
		err = translateCmd(os.Args[2:])
	case "calibrate":
		err = calibrateCmd(os.Args[2:])
	case "font":
		err = fontCmd(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintf(os.Stderr, "\n✗ %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `Literature Translation %s（CLI）

用法:
  literature-translation check                预检配置与环境
  literature-translation run [-o outdir] [-mode pipeline|vlm] [-concurrency N] <paper.pdf>
                                              全流程：解析 → 校准 → 翻译 → 导出
  literature-translation translate [-o out.pdf] [-concurrency N] <doc.md>
                                              翻译已有 MD 并导出（跳过解析）
  literature-translation print [-engine webview2|typst|legacy] [-toc] [-twocolumn] [-typst-formula-fallback] [-o out.pdf] <doc.md>
                                              仅排版导出 PDF（不翻译）
  literature-translation calibrate <doc.md> <paper.pdf>
                                              离线重跑拼写/符号校准（改写 MD，
                                              原文备份为 .bak；不烧 MinerU 配额）
  literature-translation font add|list|use|remove  字体管理

配置文件: %%APPDATA%%\Literature Translation\config.json
`, version.Display())
}

// newPipeline 构建 CLI 回调（终端输出）的编排器。
func newPipeline(cfg *config.Config) (*pipeline.Pipeline, error) {
	pl, err := pipeline.New(cfg, pipeline.Callbacks{
		Log: cliLog,
		Progress: func(done, total, failed int, doneIdx, failedIdx []int, sweep bool) {
			tag := ""
			if sweep {
				tag = "（补翻）"
			}
			fmt.Printf("\r[翻译%s] 进度 %d/%d 失败 %d   ", tag, done, total, failed)
			// \r 行未换行：标记之，让下一条日志（含引擎转发的警告）先补 \n
			progressPending = true
		},
		ParseState: func(state string) {
			fmt.Printf("\r[解析] %-12s", state)
			progressPending = true
		},
	})
	if err != nil {
		return nil, err
	}
	if err = pl.PrepareTask(false); err != nil {
		return nil, err
	}
	return pl, nil
}

// progressPending 标记 \r 行尚未换行，下一条日志前先补换行。
var progressPending bool

func cliLog(level, msg string) {
	if progressPending {
		fmt.Println()
		progressPending = false
	}
	switch level {
	case "warn":
		fmt.Printf("    ⚠ %s\n", msg)
	case "error":
		fmt.Fprintf(os.Stderr, "✗ %s\n", msg)
	case "step":
		fmt.Printf("── %s\n", msg)
	default:
		fmt.Printf("• %s\n", msg)
	}
}

func signalCtx() (context.Context, context.CancelFunc) {
	sigCtx, stopSig := signal.NotifyContext(context.Background(), os.Interrupt)
	ctx, cancelCause := context.WithCancelCause(context.Background())
	stopAfter := context.AfterFunc(sigCtx, func() { cancelCause(export.ErrCancelUser) })
	return ctx, func() {
		stopAfter()
		stopSig()
		cancelCause(export.ErrCancelInternal)
	}
}

// ---------------------------------------------------------------- check

func checkCmd() error {
	p, err := newPipeline(cfgLoad())
	if err != nil {
		return err
	}
	defer p.Close()
	cp, _ := config.Path()
	fmt.Println("配置文件:", cp)
	return p.Check()
}

func cfgLoad() *config.Config {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "✗ 配置读取失败: %v\n", err)
		os.Exit(1)
	}
	return cfg
}

// ---------------------------------------------------------------- run

func runCmd(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	out := fs.String("o", "", "成品输出目录（默认 PDF 同目录的 literature_<名称>/）")
	mode := fs.String("mode", "", "覆盖解析模式：pipeline（文本层优先）或 vlm（视觉重识别）")
	concurrency := fs.Int("concurrency", 0, "仅本次覆盖翻译并发段数（>0 生效，不改写配置文件）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("用法: literature-translation run [-o outdir] [-mode vlm|pipeline] [-concurrency N] paper.pdf")
	}
	cfg := cfgLoad()
	if *mode != "" {
		cfg.MinerU.ModelVersion = *mode
		cfg.Normalize()
	}
	if *concurrency > 0 {
		cfg.LLM.Concurrency = *concurrency
		cfg.Normalize()
	}
	reportMissing(cfg)

	p, err := newPipeline(cfg)
	if err != nil {
		return err
	}
	defer p.Close()
	ctx, cancel := signalCtx()
	defer cancel()

	res, err := p.RunPDF(ctx, fs.Arg(0), *out, nil)
	if err != nil {
		return err
	}
	if res.KeptReferences > 0 {
		fmt.Printf("    参考文献 %d 条按原文保留（未翻译）\n", res.KeptReferences)
	}
	fmt.Println("    译文 Markdown:", res.ZHMD)
	return nil
}

func reportMissing(cfg *config.Config) {
	exitOnMissing(cfg.ValidateAndReport())
}

func reportMissingLLM(cfg *config.Config) {
	exitOnMissing(cfg.ValidateLLMAndReport())
}

func exitOnMissing(missing []string) {
	if len(missing) > 0 {
		for _, m := range missing {
			fmt.Println("✗", m)
		}
		fmt.Fprintf(os.Stderr, "编辑 %s 后重试\n", must(config.Path()))
		os.Exit(1)
	}
}

// ---------------------------------------------------------------- translate

func translateCmd(args []string) error {
	fs := flag.NewFlagSet("translate", flag.ContinueOnError)
	out := fs.String("o", "", "输出 PDF 路径（默认 MD 同目录的 <名称>_zh.pdf）")
	concurrency := fs.Int("concurrency", 0, "仅本次覆盖翻译并发段数（>0 生效，不改写配置文件）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("用法: literature-translation translate [-o out.pdf] [-concurrency N] doc.md")
	}
	if strings.ContainsAny(fs.Arg(0), "\n\r") {
		return fmt.Errorf("路径参数包含换行（可能同时匹配到了原文与 *_zh.md）: %q", fs.Arg(0))
	}
	cfg := cfgLoad()
	if *concurrency > 0 {
		cfg.LLM.Concurrency = *concurrency
		cfg.Normalize()
	}
	reportMissingLLM(cfg)
	if strings.HasSuffix(strings.ToLower(fs.Arg(0)), "_zh.md") {
		return fmt.Errorf("传入的是译文文件（*_zh.md）——请传入原文 MD，译文会自动生成")
	}

	p, err := newPipeline(cfg)
	if err != nil {
		return err
	}
	defer p.Close()
	ctx, cancel := signalCtx()
	defer cancel()

	res, err := p.TranslateMD(ctx, fs.Arg(0), *out, nil)
	if err != nil {
		return err
	}
	if res.KeptReferences > 0 {
		fmt.Printf("    参考文献 %d 条按原文保留（未翻译）\n", res.KeptReferences)
	}
	fmt.Println("    译文 Markdown:", res.ZHMD)
	return nil
}

// ---------------------------------------------------------------- calibrate

// calibrateCmd 对已解析英文 MD 离线重跑校准：修复拼写、真词、表格、算法伪代码及符号/数学区损伤。
// 不需要 MinerU 与 LLM 配置，只依赖内置 Go 引擎抽文本层。
func calibrateCmd(args []string) error {
	fs := flag.NewFlagSet("calibrate", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return fmt.Errorf("用法: literature-translation calibrate <doc.md> <paper.pdf>")
	}
	p, err := newPipeline(cfgLoad())
	if err != nil {
		return err
	}
	defer p.Close()
	ctx, cancel := signalCtx()
	defer cancel()

	st, err := p.Recalibrate(ctx, fs.Arg(0), fs.Arg(1))
	if err != nil {
		return err
	}
	fmt.Printf("✓ 校准完成：修正 %d，合并 %d，拆分 %d，符号 %d，上下文 %d，表格 %d，算法 %d，重音符 %d，控制码 %d，行间公式 %d，上下标 %d，数学区 %d（原文备份 %s.bak）\n",
		st.Fixed, st.Merged, st.Split, st.Syms, st.Ctx, st.Tables, st.AlgoBlocks, st.Accents, st.Ctrl, st.Display, st.SupSub, st.MathFix, fs.Arg(0))
	for _, d := range st.Details {
		fmt.Println("   ", d)
	}
	if n := len(st.Kept); n > 0 {
		fmt.Printf("⚠ 存疑未动 %d 词（避免误伤）：%s\n", n, strings.Join(unique(st.Kept), ", "))
	}
	return nil
}

func unique(words []string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, w := range words {
		if _, ok := seen[w]; ok {
			continue
		}
		seen[w] = struct{}{}
		out = append(out, w)
	}
	return out
}

// ---------------------------------------------------------------- print

func printCmd(args []string) error {
	cfg := cfgLoad()
	fs := flag.NewFlagSet("print", flag.ContinueOnError)
	engine := fs.String("engine", cfg.Export.Engine, "导出方式：webview2 / typst / legacy（仅本次覆盖）")
	out := fs.String("o", "", "输出 PDF 路径")
	// 开关默认值跟随配置文件（命令行旗标仅作显式临时覆盖，通过 fs.Visit 区分三态）
	toc := fs.Bool("toc", cfg.Export.TOC, "生成目录")
	fs.BoolVar(&cfg.Export.TypstFormulaFallback, "typst-formula-fallback", cfg.Export.TypstFormulaFallback, "Typst 遇到不支持的公式时保留标红源码并继续（仅本次）")
	twoCol := fs.Bool("twocolumn", cfg.Export.TwoColumn, "双栏排版")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("用法: literature-translation print [-engine webview2|typst|legacy] [-toc] [-twocolumn] [-typst-formula-fallback] [-o out.pdf] doc.md")
	}
	if strings.ContainsAny(fs.Arg(0), "\n\r") {
		return fmt.Errorf("路径参数包含换行: %q", fs.Arg(0))
	}
	resolved, err := export.ResolveEngine(*engine)
	if err != nil {
		return err
	}
	tocSet, twoColSet := false, false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "toc":
			tocSet = true
		case "twocolumn":
			twoColSet = true
		}
	})
	var tocPtr, twoColPtr *bool
	if tocSet {
		tocPtr = toc
	}
	if twoColSet {
		if resolved == export.EngineTypst && *twoCol {
			return fmt.Errorf("自研（Typst）暂不支持双栏排版，请去掉 -twocolumn 或改用 -engine webview2")
		}
		twoColPtr = twoCol
	}
	cfg.Export.Engine = resolved
	p, err := newPipeline(cfg)
	if err != nil {
		return err
	}
	defer p.Close()
	ctx, cancel := signalCtx()
	defer cancel()
	outPath := *out
	if strings.TrimSpace(outPath) == "" {
		mdPath := fs.Arg(0)
		outPath = strings.TrimSuffix(mdPath, filepath.Ext(mdPath)) + ".pdf"
	}
	_, err = p.ExportMD(ctx, fs.Arg(0), outPath, tocPtr, twoColPtr)
	return err
}

// ---------------------------------------------------------------- font

func fontCmd(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: literature-translation font add|list|use|remove")
	}
	cfg := cfgLoad()
	switch args[0] {
	case "add":
		if len(args) != 2 {
			return fmt.Errorf("用法: literature-translation font add <字体文件.ttf|otf>")
		}
		info, err := fonts.Validate(args[1])
		if err != nil {
			return err
		}
		fmt.Printf("字体名: %s\n", info.DisplayName)
		fmt.Printf("大小:   %.1f MB\n", float64(info.SizeBytes)/1024/1024)
		fmt.Printf("中文:   %s\n", map[bool]string{true: "覆盖", false: "不含中文字形"}[info.HasCJK])
		for _, w := range info.Warnings {
			fmt.Println("⚠", w)
		}
		uf, err := fonts.Add(args[1])
		if err != nil {
			return err
		}
		fmt.Printf("✓ 已导入并注册为 %s\n", uf.InternalName)
	case "list":
		if len(cfg.UserFonts) == 0 {
			fmt.Println("（无导入字体）")
			return nil
		}
		webSel := cfg.FontFor(export.EngineWebView2).UserFont
		typSel := cfg.FontFor(export.EngineTypst).UserFont
		for _, uf := range cfg.UserFonts {
			var slots []string
			if uf.InternalName == webSel {
				slots = append(slots, "WebView2/浏览器")
			}
			if uf.InternalName == typSel {
				slots = append(slots, "自研（Typst）")
			}
			mark := ""
			if len(slots) > 0 {
				mark = "  ← " + strings.Join(slots, "、") + "当前使用"
			}
			fmt.Printf("%s  %s（%s）%s\n", uf.InternalName, uf.DisplayName, uf.FileName, mark)
		}
	case "use":
		fs := flag.NewFlagSet("font use", flag.ContinueOnError)
		eng := fs.String("engine", "webview2", "目标字体槽位：webview2（默认）/ typst")
		expectedFile := fs.String("file", "", "可选：预期物理文件名（用于防编号复用校验）")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("用法: literature-translation font use [-engine webview2|typst] [-file 物理文件名] <内部名|none>")
		}
		name := fs.Arg(0)
		if name == "none" {
			name = ""
		}
		if err := fonts.SelectSlot(*eng, name, *expectedFile); err != nil {
			return err
		}
		fmt.Println("✓ 字体选择已保存")
	case "remove":
		fs := flag.NewFlagSet("font remove", flag.ContinueOnError)
		expectedFile := fs.String("file", "", "可选：预期物理文件名（用于防编号复用校验）")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return fmt.Errorf("用法: literature-translation font remove [-file 物理文件名] <内部名>")
		}
		if err := fonts.UnregisterChecked(fs.Arg(0), *expectedFile); err != nil {
			return err
		}
		fmt.Printf("✓ 已从共用字体库移除 %s\n", fs.Arg(0))
	default:
		return fmt.Errorf("未知子命令: literature-translation font %s", args[0])
	}
	return nil
}

func must(s string, err error) string {
	if err != nil {
		return "<配置路径获取失败>"
	}
	return s
}
