package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// publishPDF is the only operation that can replace a finished PDF. The direct
// and split printers both create their staging files on the destination volume.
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
