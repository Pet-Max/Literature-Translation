package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"literature-translation/internal/config"
	"literature-translation/internal/engine"
	"literature-translation/internal/version"
)

type runMeta struct {
	Schema               int               `json:"schema"`
	Build                string            `json:"build"`
	SourceHash           string            `json:"source_sha256"`
	ConfigFingerprint    string            `json:"config_fingerprint"`
	InputHash            string            `json:"input_sha256"`
	InputResources       map[string]string `json:"input_resources"`
	TranslationHash      string            `json:"translation_sha256"`
	TranslationResources map[string]string `json:"translation_resources"`
	ProgressFile         string            `json:"progress_file"`
	Complete             bool              `json:"complete"`
	Total                int               `json:"total"`
	Done                 int               `json:"done"`
	References           int               `json:"references"`
}

// runFingerprintInputs 保存影响解析、校准或译文的非敏感配置，不含纯排版设置。
// 新字段的默认值应保持省略，使已有默认配置的断点和归档仍可复用。
type runFingerprintInputs struct {
	Key, Provider, Parser string
	Spelling, Symbols     bool
	Lang                  string `json:"Lang,omitempty"` // 仅用于重建旧版指纹；新记录始终省略。
}

func (p *Pipeline) runFingerprintInputs() runFingerprintInputs {
	c := p.Cfg
	system := engine.BuildSystem(glossaryPairs(c), c.Rules.ActiveText(), "")
	return runFingerprintInputs{
		Key:      engine.BuildCacheKey(system, c.Export.Bilingual, c.Translate.SkipReferences, c.LLM.Model),
		Provider: c.LLM.BaseURL,
		Parser:   c.MinerU.ModelVersion,
		Spelling: c.Repair.Spelling,
		Symbols:  c.Repair.Symbols,
	}
}

func (in runFingerprintInputs) fingerprint() string {
	data, _ := json.Marshal(in)
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func (in runFingerprintInputs) matches(saved, current string) bool {
	if saved == current {
		return true
	}
	// 旧菜单的语言值只用于匹配历史归档、断点和仅导出重试，不用于新请求或新指纹。
	// 旧版已将空值和英文归一化，无需另外匹配 "en"。
	for _, legacy := range [...]string{"ch", "chinese_cht", "japan", "korean"} {
		in.Lang = legacy
		if saved == in.fingerprint() {
			return true
		}
	}
	return false
}

func (p *Pipeline) matchesConfigFingerprint(saved string) bool {
	in := p.runFingerprintInputs()
	return in.matches(saved, in.fingerprint())
}

func metadataPath(out string, plan *ArchivePlan) string {
	if plan != nil {
		return filepath.Join(plan.ProcessDir, "run.json")
	}
	return out + ".run.json"
}

func readRunMeta(path string) (runMeta, error) {
	var m runMeta
	b, e := os.ReadFile(path)
	if e != nil {
		return m, e
	}
	e = json.Unmarshal(b, &m)
	return m, e
}

func writeRunMeta(ctx context.Context, path string, m runMeta) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b, e := json.MarshalIndent(m, "", "  ")
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(path), 0755); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".run-*")
	if e != nil {
		return e
	}
	name := f.Name()
	defer os.Remove(name)
	if _, e = f.Write(b); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func (p *Pipeline) beginRun(ctx context.Context, source, md, out string, plan *ArchivePlan) (string, error) {
	progress := out + ".progress.jsonl"
	if plan != nil {
		progress = plan.ProgressPath
	}
	path := metadataPath(out, plan)
	old, e := readRunMeta(path)
	inputs := p.runFingerprintInputs()
	fingerprint := inputs.fingerprint()
	if e == nil && (old.Schema == 1 || old.Schema == 2) {
		if !inputs.matches(old.ConfigFingerprint, fingerprint) {
			progress = strings.TrimSuffix(progress, ".jsonl") + "-" + fingerprint[:16] + ".jsonl"
		} else if old.ProgressFile != "" && filepath.Base(old.ProgressFile) == old.ProgressFile {
			progress = filepath.Join(filepath.Dir(progress), old.ProgressFile)
		}
	} else if e == nil || !os.IsNotExist(e) {
		// 损坏的新版元数据文件不得触发旧版缓存复用。
		progress = strings.TrimSuffix(progress, ".jsonl") + "-" + fingerprint[:16] + ".jsonl"
	}
	m := runMeta{Schema: 2, Build: version.Display(), ConfigFingerprint: fingerprint, ProgressFile: filepath.Base(progress)}
	if m.SourceHash, e = fileHash(source); e != nil {
		return "", e
	}
	if m.InputHash, e = fileHash(md); e != nil {
		return "", e
	}
	if m.InputResources, e = resourceHashes(md); e != nil {
		return "", e
	}
	if e = writeRunMeta(ctx, path, m); e != nil {
		return "", e
	}
	return progress, nil
}

func (p *Pipeline) finishRun(ctx context.Context, source, input, out string, plan *ArchivePlan, tr *translateOutcome) error {
	path := metadataPath(out, plan)
	m, e := readRunMeta(path)
	if e != nil {
		return e
	}
	current, e := fileHash(source)
	if e != nil {
		return e
	}
	if current != m.SourceHash {
		return fmt.Errorf("翻译期间源文件发生变化，请重新运行")
	}
	inputHash, e := fileHash(input)
	if e != nil {
		return e
	}
	resources, e := resourceHashes(input)
	if e != nil {
		return e
	}
	if inputHash != m.InputHash || !reflect.DeepEqual(resources, m.InputResources) {
		return fmt.Errorf("翻译期间原文或图片发生变化")
	}
	if m.TranslationHash, e = fileHash(out); e != nil {
		return e
	}
	if m.TranslationResources, e = resourceHashes(out); e != nil {
		return e
	}
	m.Total, m.Done, m.References = tr.Total, tr.Done, tr.KeptReferences
	m.Complete = tr.Total > 0 && tr.Done == tr.Total && len(tr.Failed) == 0
	return writeRunMeta(ctx, path, m)
}

// CanResumeArchivedExport 只读核对本地归档，供启动前确认任务能否离线重导出。
// 开始实际打印前，ResumeExport 仍须重新验证归档。
func CanResumeArchivedExport(cfg *config.Config, source string) bool {
	plan, err := archivePlan(cfg.Export.OutputDir, source, false)
	if err != nil {
		return false
	}
	_, err = (&Pipeline{Cfg: cfg}).resumableRun(plan)
	return err == nil
}

// CanResumeArchivedExportForRetry 为专用 WebView2 重新导出核对本地归档完整性与译文哈希。
// 与普通翻译重试不同，此处不因用户后续切换模型、规则、术语或双语开关而误挡仅排版重导；
// 若提供 expectedZhHash，则要求归档译文与原失败任务时的译文内容逐字节一致。
func CanResumeArchivedExportForRetry(cfg *config.Config, source, expectedZhHash string) error {
	plan, err := archivePlan(cfg.Export.OutputDir, source, false)
	if err != nil {
		return fmt.Errorf("无法定位原任务归档目录：%v", err)
	}
	m, err := (&Pipeline{Cfg: cfg}).resumableRunWithOptions(plan, false)
	if err != nil {
		return err
	}
	if expectedZhHash != "" && m.TranslationHash != expectedZhHash {
		return fmt.Errorf("归档译文已不是原失败任务时的版本，无法直接重导")
	}
	return nil
}

func (p *Pipeline) resumableRun(plan *ArchivePlan) (runMeta, error) {
	return p.resumableRunWithOptions(plan, true)
}

func (p *Pipeline) resumableRunWithOptions(plan *ArchivePlan, checkConfigFingerprint bool) (runMeta, error) {
	m, e := readRunMeta(metadataPath(plan.ZhMDPath, plan))
	if e != nil {
		return m, fmt.Errorf("缺少完整运行元数据")
	}
	if m.Schema != 2 || !m.Complete || m.Total < 1 || m.Done != m.Total || m.References < 0 || m.References > m.Done {
		return m, fmt.Errorf("运行元数据未确认全部完成")
	}
	if checkConfigFingerprint && !p.matchesConfigFingerprint(m.ConfigFingerprint) {
		return m, fmt.Errorf("解析、翻译配置已变化")
	}
	// SourceHash 核对原始文件；InputHash 核对实际用于翻译的输入，优先使用归档 Markdown。
	h, e := fileHash(plan.SourcePath)
	if e != nil || h != m.SourceHash {
		return m, fmt.Errorf("源文件已变化或缺失")
	}
	isPDF := strings.EqualFold(filepath.Ext(plan.SourcePath), ".pdf")
	if !isPDF {
		srcResources, re := resourceHashes(plan.SourcePath)
		if re != nil || !reflect.DeepEqual(srcResources, m.InputResources) {
			return m, fmt.Errorf("原文图片已变化或缺失")
		}
	}
	input := plan.SourcePath
	if isPDF {
		input = plan.EnMDPath
	} else if plan.EnMDPath != "" {
		if _, se := os.Stat(plan.EnMDPath); se == nil {
			input = plan.EnMDPath
		}
	}
	h, e = fileHash(input)
	if e != nil || h != m.InputHash {
		return m, fmt.Errorf("英文归档或原文已变化")
	}
	resources, e := resourceHashes(input)
	if e != nil || !reflect.DeepEqual(resources, m.InputResources) {
		return m, fmt.Errorf("原文图片已变化或缺失")
	}
	h, e = fileHash(plan.ZhMDPath)
	if e != nil || h != m.TranslationHash {
		return m, fmt.Errorf("译文已变化或缺失")
	}
	resources, e = resourceHashes(plan.ZhMDPath)
	if e != nil || !reflect.DeepEqual(resources, m.TranslationResources) {
		return m, fmt.Errorf("译文图片已变化或缺失")
	}
	return m, nil
}

// reusableArchiveParse 解析复用守卫：归档英文 MD 存在且与上次运行的源
// 文件、配置指纹、校准后内容哈希一致时，判定可与上次运行共用同一份解析/
// 校准产物——跳过 MinerU 与校准，直接进入翻译。与 resumableRun 的差异：
// 不要求翻译已完成（暂停接续正是未完成场景），也不要求逐段进度对齐；
// 指纹含解析器版本（Parser），解析模式/版本变化时不会误复用。
func (p *Pipeline) reusableArchiveParse(plan *ArchivePlan) bool {
	if plan == nil || plan.EnMDPath == "" {
		return false
	}
	m, e := readRunMeta(metadataPath(plan.ZhMDPath, plan))
	if e != nil {
		return false
	}
	if m.Schema != 2 || m.SourceHash == "" || m.InputHash == "" {
		return false
	}
	if !p.matchesConfigFingerprint(m.ConfigFingerprint) {
		return false
	}
	// 分别核对原始文件（SourceHash）和归档 Markdown（InputHash）。
	h, e := fileHash(plan.SourcePath)
	if e != nil || h != m.SourceHash {
		return false
	}
	h, e = fileHash(plan.EnMDPath)
	if e != nil || h != m.InputHash {
		return false
	}
	resources, e := resourceHashes(plan.EnMDPath)
	if e != nil || !reflect.DeepEqual(resources, m.InputResources) {
		return false
	}
	return true
}
