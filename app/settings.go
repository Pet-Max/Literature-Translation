package app

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows"
	"literature-translation/internal/config"
	"literature-translation/internal/export"
	"literature-translation/internal/pipeline"
	"literature-translation/internal/winpath"
)

// SettingsPatch 仅包含本次编辑显式改动的叶子字段；nil 表示保留原值。
type SettingsPatch struct {
	MinerU *struct {
		Token        *string `json:"token"`
		ModelVersion *string `json:"model_version"`
	} `json:"mineru,omitempty"`
	LLM *struct {
		BaseURL     *string `json:"base_url"`
		APIKey      *string `json:"api_key"`
		Model       *string `json:"model"`
		Concurrency *int    `json:"concurrency"`
	} `json:"llm,omitempty"`
	Export *struct {
		Engine               *string `json:"engine"`
		Bilingual            *bool   `json:"bilingual"`
		EnBg                 *string `json:"enbg"`
		ZhBg                 *string `json:"zhbg"`
		TOC                  *bool   `json:"toc"`
		TypstFormulaFallback *bool   `json:"typst_formula_fallback"`
		TwoColumn            *bool   `json:"two_column"`
		OutputDir            *string `json:"output_dir"`
	} `json:"export,omitempty"`
	Translate *struct {
		SkipReferences *bool `json:"skip_references"`
	} `json:"translate,omitempty"`
	Repair *struct {
		Spelling *bool `json:"spelling"`
		Symbols  *bool `json:"symbols"`
	} `json:"repair,omitempty"`
	Rules        *RulesPatch    `json:"rules,omitempty"`
	GlossaryRows *[]config.Term `json:"glossary_rows,omitempty"`
}

type RulesPatch struct {
	Active  *string              `json:"active,omitempty"`
	Presets *[]config.RulePreset `json:"presets,omitempty"`
	Edits   []RulePresetEdit     `json:"edits,omitempty"`
}

// RulePresetEdit 按名称核对旧值并只修改对应预设；缺少旧值表示新增，缺少新值表示删除。
type RulePresetEdit struct {
	Before   *config.RulePreset `json:"before,omitempty"`
	After    *config.RulePreset `json:"after,omitempty"`
	Position int                `json:"position,omitempty"`
}

func applyRulesPatch(r *config.Rules, patch *RulesPatch) error {
	if patch.Presets != nil {
		if len(patch.Edits) != 0 {
			return fmt.Errorf("不能同时替换整组预设和修改单条预设")
		}
		// 整组替换不复用旧元素，以免省略的草稿残留。
		r.Presets = *patch.Presets
	}
	for _, edit := range patch.Edits {
		find := func(name string) int {
			for i, p := range r.Presets {
				if p.Name == name {
					return i
				}
			}
			return -1
		}
		if edit.Before == nil {
			if edit.After == nil {
				return fmt.Errorf("缺少规则预设")
			}
			if find(edit.After.Name) >= 0 {
				return fmt.Errorf("预设「%s」已存在，请重新读取规则后再修改", edit.After.Name)
			}
			i := max(0, min(edit.Position, len(r.Presets)))
			r.Presets = append(r.Presets, config.RulePreset{})
			copy(r.Presets[i+1:], r.Presets[i:])
			r.Presets[i] = *edit.After
			continue
		}
		i := find(edit.Before.Name)
		if i < 0 || !sameRulePreset(r.Presets[i], *edit.Before) {
			return fmt.Errorf("预设「%s」已被其他窗口修改或删除，请重新读取规则后再修改", edit.Before.Name)
		}
		if edit.After == nil {
			r.Presets = append(r.Presets[:i], r.Presets[i+1:]...)
		} else {
			r.Presets[i] = *edit.After
		}
	}
	if len(r.Presets) == 0 {
		return fmt.Errorf("至少保留一套规则预设")
	}
	seen := map[string]bool{}
	for _, p := range r.Presets {
		name := strings.TrimSpace(strings.ReplaceAll(p.Name, "\n", " "))
		if name == "" || utf8.RuneCountInString(name) > 20 || seen[name] {
			return fmt.Errorf("预设名称应唯一，且为 1–20 个字符")
		}
		seen[name] = true
	}
	if patch.Active != nil {
		if !seen[*patch.Active] {
			return fmt.Errorf("目标预设已不存在，请重新读取规则后再应用")
		}
		r.Active = *patch.Active
	}
	return nil
}

func sameRulePreset(a, b config.RulePreset) bool {
	if a.Name != b.Name || a.Text != b.Text {
		return false
	}
	if a.DraftText == nil || b.DraftText == nil {
		return a.DraftText == b.DraftText
	}
	return *a.DraftText == *b.DraftText
}

// updateConfig 为所有 GUI 设置写入串行执行读取、修改、落盘与快照发布。
func (a *App) updateConfig(edit func(*config.Config) error) (*config.Config, error) {
	return a.updateConfigWithRollback(edit, nil)
}

// latestConfig 刷新预检配置，同时避免把运行中任务的旧快照写回全局状态。
func (a *App) latestConfig() (*config.Config, error) {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	if a.configBlocked.Load() {
		return nil, fmt.Errorf("请先恢复配置")
	}
	var latest *config.Config
	err := config.WithSnapshot(func(c *config.Config) error {
		latest = c.Clone()
		a.cfg.Store(latest)
		return nil
	})
	if err != nil {
		a.configBlocked.Store(true)
		return nil, err
	}
	return latest.Clone(), nil
}

func (a *App) updateConfigWithRollback(edit func(*config.Config) error, rollback func()) (*config.Config, error) {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	if a.configBlocked.Load() {
		return nil, fmt.Errorf("请先恢复配置，再保存设置")
	}
	next, err := config.UpdateWithRollback(edit, rollback)
	if err != nil {
		return nil, err
	}
	a.cfg.Store(next)
	return next.Clone(), nil
}

// DefaultGlossary 返回出厂默认空术语表，供「恢复默认」按钮的置灰判断。
func (a *App) DefaultGlossary() []config.Term { return config.Default().Glossary }

// ResetGlossaryToDefault 将术语表清空还原为出厂默认状态，复用术语行保存通道。
func (a *App) ResetGlossaryToDefault() (*config.Config, error) {
	rows := config.Default().Glossary
	return a.UpdateSettings(SettingsPatch{GlossaryRows: &rows})
}

func (a *App) UpdateSettings(patch SettingsPatch) (*config.Config, error) {
	return a.updateConfig(func(c *config.Config) error {
		// 先按强类型补丁序列化，确保 false 与空串得以保留而未改动指针字段被忽略。
		b, err := json.Marshal(patch)
		if err != nil {
			return err
		}
		var fields map[string]json.RawMessage
		if err = json.Unmarshal(b, &fields); err != nil {
			return err
		}
		delete(fields, "rules") // 规则补丁在锁内按预设单独处理。
		// 嵌套指针字段缺省时序列化为 null，合并前予以剔除，防止覆盖既有配置。
		for key, raw := range fields {
			if key == "glossary_rows" {
				continue
			}
			var leaves map[string]json.RawMessage
			if json.Unmarshal(raw, &leaves) != nil {
				continue
			}
			for k, value := range leaves {
				if string(value) == "null" {
					delete(leaves, k)
				}
			}
			fields[key], _ = json.Marshal(leaves)
		}
		b, _ = json.Marshal(fields)
		if err = json.Unmarshal(b, c); err != nil {
			return err
		}
		if patch.Rules != nil {
			if err := applyRulesPatch(&c.Rules, patch.Rules); err != nil {
				return err
			}
		}
		if _, err := export.ResolveEngine(c.Export.Engine); err != nil {
			return err
		}
		if patch.Export != nil && patch.Export.OutputDir != nil {
			return validateOutputDir(*patch.Export.OutputDir)
		}
		return nil
	})
}

var probeDirWriteAccessFn = probeDirWriteAccessWindows

func probeDirWriteAccessWindows(probePath string) error {
	name, err := windows.UTF16PtrFromString(probePath)
	if err != nil {
		return fmt.Errorf("归档目录格式无效")
	}
	// OPEN_EXISTING 在不创建探测文件或目录的前提下校验目录写入权限；
	// 对目录句柄而言，这两项权限对应创建文件（FILE_ADD_FILE）与建子目录（FILE_ADD_SUBDIRECTORY）。
	h, err := windows.CreateFile(name, windows.FILE_WRITE_DATA|windows.FILE_APPEND_DATA,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return fmt.Errorf("归档目录或其父级不可写，请检查路径和权限")
	}
	windows.CloseHandle(h)
	return nil
}

func validateOutputDir(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if strings.ContainsAny(value, "\x00\r\n<>\"|?*") {
		return fmt.Errorf("归档目录含有不允许的字符")
	}
	if !filepath.IsAbs(value) {
		return fmt.Errorf("归档目录请填写绝对路径，或留空使用默认目录")
	}
	if strings.Contains(strings.TrimPrefix(value, filepath.VolumeName(value)), ":") {
		return fmt.Errorf("归档目录含有无效的冒号")
	}
	for p := filepath.Clean(value); ; p = filepath.Dir(p) {
		info, err := os.Stat(p)
		if err == nil {
			if !info.IsDir() {
				return fmt.Errorf("归档路径或其父级是文件")
			}
			// 超过传统路径上限的已存在目录，os.Stat 已自动走扩展路径；
			// 此处直接调 windows.CreateFile 同样使用扩展路径，避免将可写长目录误判为不可写。
			return probeDirWriteAccessFn(winpath.ExtendedPath(p))
		}
		if !os.IsNotExist(err) {
			return fmt.Errorf("无法访问归档目录，请检查路径和权限")
		}
		if filepath.Dir(p) == p {
			return fmt.Errorf("归档目录的磁盘不可访问")
		}
	}
}

func validateTaskSettings(kind string, c *config.Config) error {
	if kind == "export" {
		return nil
	}
	if kind == "pdf" && c.MinerU.Token == "" {
		return fmt.Errorf("请先在设置中填写 MinerU Token")
	}
	if c.LLM.APIKey == "" || strings.TrimSpace(c.LLM.Model) == "" {
		return fmt.Errorf("请先在设置中填写模型 API Key 和模型名")
	}
	u, err := url.Parse(c.LLM.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("请在设置中填写完整的 HTTP 或 HTTPS 模型 API 地址")
	}
	return nil
}

func validateQueuedTask(t Task, c *config.Config) error {
	if t.RetryOnlyExport {
		if t.RetryOverride == nil {
			return fmt.Errorf("专用重导任务缺少原有效导出选项快照，无法重新导出，不会重新触发解析和翻译")
		}
		if t.RetrySnapshot == nil {
			return fmt.Errorf("专用重导任务缺少输入快照，无法重新导出，不会重新触发解析和翻译")
		}
		return nil
	}
	err := validateTaskSettings(t.Kind, c)
	if err == nil || (t.resumeExportRequested() && pipeline.CanResumeArchivedExport(c, t.SourcePath)) {
		return nil
	}
	return err
}

// FrontendReady 在前端完成事件监听注册后才允许执行退出保存握手。
func (a *App) FrontendReady() { a.frontendReady.Store(true) }
func (a *App) FinishSettingsClose(discardQueue bool) error {
	a.stopQueue()
	if err := a.flushQueueNow(); err != nil {
		a.logEmit("error", "退出前任务列表未保存："+err.Error())
		if !discardQueue {
			a.startQueueWorker() // 取消退出后仍可手动启动任何任务。
			return fmt.Errorf("任务列表保存失败：%w", err)
		}
	}
	a.closeAllowed.Store(true)
	runtime.Quit(a.ctx)
	return nil
}
