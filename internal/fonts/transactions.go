package fonts

import (
	"fmt"
	"literature-translation/internal/config"
	"os"
	"strings"
)

func Add(path string) (uf config.UserFont, err error) {
	_, err = config.UpdateWithRollback(func(c *config.Config) error {
		names := []string{}
		for _, f := range c.UserFonts {
			names = append(names, f.InternalName)
		}
		name := InternalName(NextNumber(names))
		info, err := Import(path, name)
		if err != nil {
			return err
		}
		uf = config.UserFont{InternalName: name, DisplayName: info.DisplayName, FileName: info.FileName}
		c.UserFonts = append(c.UserFonts, uf)
		return nil
	}, func() {
		if uf.FileName != "" {
			_ = Remove(uf.FileName)
		}
	})
	return
}

func Select(name string) error {
	return SelectSlot("webview2", name, "")
}

// SelectSlot 按导出引擎切换指定槽位的导入字体（name 为空时复位为该槽位默认内置预设）。
// 若指定 expectedFile，则在同一配置写入事务内核对物理文件名身份，防止编号复用造成误绑。
func SelectSlot(engine, name, expectedFile string) error {
	eng := normalizeFontEngine(engine)
	if eng == "" {
		return fmt.Errorf("未知导出引擎 %q", engine)
	}
	if strings.TrimSpace(name) == "" {
		if eng == "typst" {
			return SetPresetForEngine("typst", "songti", "", "")
		}
		return SetPresetForEngine("webview2", "lxgw", "", "")
	}
	return SetPresetForEngine(eng, "custom", name, expectedFile)
}

// SetPresetForEngine 在单个配置事务内核对目标槽位、导入字体存在性与物理文件身份并完成修改。
func SetPresetForEngine(engine, preset, userFont, expectedFile string) error {
	eng := normalizeFontEngine(engine)
	if eng == "" {
		return fmt.Errorf("未知导出引擎 %q", engine)
	}
	preset = strings.TrimSpace(preset)
	userFont = strings.TrimSpace(userFont)
	expectedFile = strings.TrimSpace(expectedFile)
	if userFont == "builtin" {
		userFont = ""
	}
	_, err := config.Update(func(c *config.Config) error {
		if eng == "typst" {
			switch preset {
			case "songti", "heiti":
				c.Export.FontPresetTypst = preset
				c.Export.UserFontTypst = ""
				return nil
			case "custom":
				if userFont == "" {
					return fmt.Errorf("custom 预设需要字体内部名")
				}
				uf := c.FindUserFont(userFont)
				if uf == nil {
					return fmt.Errorf("未找到字体 %s", userFont)
				}
				if expectedFile != "" && uf.FileName != expectedFile {
					return fmt.Errorf("字体 %s 的文件身份已变化（预期 %s，当前 %s），操作已中止", userFont, expectedFile, uf.FileName)
				}
				c.Export.FontPresetTypst = "custom"
				c.Export.UserFontTypst = userFont
				return nil
			default:
				return fmt.Errorf("自研（Typst）槽位不支持字体预设 %q（仅支持 songti / heiti / custom）", preset)
			}
		}

		// webview2 / legacy 共用槽位
		switch preset {
		case "lxgw", "songti", "heiti":
			def, _ := config.LookupFontPreset(preset)
			c.Export.FontPreset = preset
			c.Export.Font = def.CSSStack
			c.Export.UserFont = ""
			return nil
		case "custom":
			if userFont == "" {
				return fmt.Errorf("custom 预设需要字体内部名")
			}
			uf := c.FindUserFont(userFont)
			if uf == nil {
				return fmt.Errorf("未找到字体 %s", userFont)
			}
			if expectedFile != "" && uf.FileName != expectedFile {
				return fmt.Errorf("字体 %s 的文件身份已变化（预期 %s，当前 %s），操作已中止", userFont, expectedFile, uf.FileName)
			}
			c.Export.FontPreset = "custom"
			c.Export.UserFont = userFont
			return nil
		default:
			return fmt.Errorf("不支持的字体预设 %q", preset)
		}
	})
	return err
}

func normalizeFontEngine(engine string) string {
	switch strings.TrimSpace(engine) {
	case "", "webview2", "legacy":
		return "webview2"
	case "typst":
		return "typst"
	default:
		return ""
	}
}

// Unregister 从共用字体库删除字体并复位所有引用它的槽位（WebView2 -> lxgw，Typst -> songti）。
func Unregister(name string) error {
	return UnregisterChecked(name, "")
}

// UnregisterChecked 在同一配置事务内核对物理文件名身份后从共用字体库删除并复位两槽。
func UnregisterChecked(name, expectedFile string) error {
	var file string
	expectedFile = strings.TrimSpace(expectedFile)
	_, err := config.Update(func(c *config.Config) error {
		f := c.FindUserFont(name)
		if f == nil {
			return fmt.Errorf("未找到字体 %s", name)
		}
		if expectedFile != "" && f.FileName != expectedFile {
			return fmt.Errorf("字体 %s 的文件身份已变化（预期 %s，当前 %s），已阻止误删", name, expectedFile, f.FileName)
		}
		file = f.FileName
		kept := c.UserFonts[:0]
		for _, item := range c.UserFonts {
			if item.InternalName != name {
				kept = append(kept, item)
			}
		}
		c.UserFonts = kept
		if c.Export.UserFont == name {
			c.Export.UserFont = ""
			c.Export.FontPreset = "lxgw"
			c.Export.Font = config.Default().Export.Font
		}
		if c.Export.UserFontTypst == name {
			c.Export.UserFontTypst = ""
			c.Export.FontPresetTypst = "songti"
		}
		return nil
	})
	if err != nil {
		return err
	}
	// 字体文件使用唯一物理名，且仅在配置提交成功后清理，避免回滚破坏原文件。
	if err = Remove(file); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("已解绑字体，但清理文件失败: %w", err)
	}
	return nil
}
