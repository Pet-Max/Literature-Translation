package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// publishPDF 是唯一允许替换成品 PDF 的入口；导出流程统一在目标所在目录创建暂存文件，
// 校验通过后再原子替换，目标被占用时另存为新文件。
func publishPDF(ctx context.Context, staged, target string, validate func(context.Context) error) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := validate(ctx); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.Rename(staged, target); err != nil {
		if !isLockedPDF(target, err) {
			return "", fmt.Errorf("发布 PDF 失败: %w", err)
		}
		stem := strings.TrimSuffix(filepath.Base(target), filepath.Ext(target))
		f, err := os.CreateTemp(filepath.Dir(target), stem+time.Now().Format("_150405_")+"*.pdf")
		if err != nil {
			return "", fmt.Errorf("成品被占用，准备另存失败: %w", err)
		}
		alt := f.Name()
		published := false
		defer func() {
			if !published {
				_ = os.Remove(alt)
			}
		}()
		if err := f.Close(); err != nil {
			return "", err
		}
		if err := validate(ctx); err != nil {
			return "", err
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if err := os.Rename(staged, alt); err != nil {
			return "", fmt.Errorf("成品被占用，另存失败: %w", err)
		}
		published = true
		return alt, nil
	}
	return target, nil
}
