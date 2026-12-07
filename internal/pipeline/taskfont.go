package pipeline

import (
	"fmt"
	"os"
	"path/filepath"

	"literature-translation/internal/config"
	"literature-translation/internal/export"
	"literature-translation/internal/fonts"
)

// PrepareTask 在写入锁保护下固定配置与按当前任务引擎所选字体的文件快照；
// refresh 为 false 时保留 CLI 覆盖参数，但仍对最新共享字体库核对文件身份。
func (p *Pipeline) PrepareTask(refresh bool) error {
	return config.WithSnapshot(func(latest *config.Config) error {
		if refresh {
			p.Cfg = latest.Clone()
		} else {
			p.Cfg = p.Cfg.Clone()
		}
		sel := p.Cfg.FontFor(p.Cfg.Export.Engine)
		if sel.UserFont == "" || sel.UserFontInfo == nil {
			return nil
		}
		// 即使 refresh=false，也按最新配置核对导入字体物理文件身份，避免旧快照引用已删除或被替换的字体。
		live := latest.FindUserFont(sel.UserFont)
		if live == nil {
			return fmt.Errorf("所选导入字体 %s 已被删除，请重新选择字体", sel.UserFont)
		}
		if sel.UserFontInfo.FileName != "" && live.FileName != sel.UserFontInfo.FileName {
			return fmt.Errorf("所选导入字体 %s 的文件身份已变化（预期 %s，当前 %s），请重试", sel.UserFont, sel.UserFontInfo.FileName, live.FileName)
		}
		if live.FileName == "" || live.FileName != filepath.Base(live.FileName) {
			return fmt.Errorf("所选字体文件名无效")
		}
		return p.snapshotFontFile(live.FileName)
	})
}

func (p *Pipeline) snapshotFontFile(fileName string) error {
	dir, err := fonts.Dir()
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "literature-task-font-*")
	if err != nil {
		return err
	}
	if err = copyFile(filepath.Join(dir, fileName), filepath.Join(tmp, fileName)); err != nil {
		_ = os.RemoveAll(tmp)
		return fmt.Errorf("快照字体失败: %w", err)
	}
	p.fontsDir, p.ownsFonts = tmp, true
	return nil
}

// CloseErr 释放当前任务的私有字体副本目录；若清理失败返回包装了 export.ErrCleanup 的错误，
// 供上层按清理异常优先级阻断后续人工重导。
func (p *Pipeline) CloseErr() error {
	if !p.ownsFonts {
		return nil
	}
	dir := p.fontsDir
	p.fontsDir = ""
	p.ownsFonts = false
	if dir == "" {
		return nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("%w: 清理任务字体副本失败: %v", export.ErrCleanup, err)
	}
	return nil
}

func (p *Pipeline) Close() {
	_ = p.CloseErr()
}
