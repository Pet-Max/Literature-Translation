package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"literature-translation/internal/config"
	"literature-translation/internal/fonts"
	"literature-translation/internal/repair"
)

// RetrySnapshot 保存发起「用 WebView2 重新导出」点击瞬间建立的私有输入、图片与导入字体副本，
// 确保任务排队等待、应用重启或失败后再次重试期间，不受外部修改源文件或删除/替换共享字体影响。
type RetrySnapshot struct {
	Dir        string            `json:"dir"`
	MDPath     string            `json:"md_path"`
	MDHash     string            `json:"md_hash"`
	Resources  map[string]string `json:"resources,omitempty"`
	FontsDir   string            `json:"fonts_dir,omitempty"`
	FontFile   string            `json:"font_file,omitempty"`
	FontHash   string            `json:"font_hash,omitempty"`
	IsArchive  bool              `json:"is_archive,omitempty"`
	Total      int               `json:"total,omitempty"`
	Done       int               `json:"done,omitempty"`
	References int               `json:"references,omitempty"`
}

// Clone 返回 RetrySnapshot 的深拷贝。
func (s *RetrySnapshot) Clone() *RetrySnapshot {
	if s == nil {
		return nil
	}
	cp := *s
	if s.Resources != nil {
		cp.Resources = make(map[string]string, len(s.Resources))
		for k, v := range s.Resources {
			cp.Resources[k] = v
		}
	}
	return &cp
}

// CreateRetrySnapshot 在用户点击「用 WebView2 重新导出」时立即核对并复制输入 Markdown、
// 关联本地图片与导入字体到 snapDir；任何步骤失败都会立即清理 snapDir。
func CreateRetrySnapshot(ctx context.Context, snapDir, kind, sourcePath, outputDir, expectedZhHash, userFont, expectedFontFile string) (*RetrySnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	absDir, err := filepath.Abs(snapDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建重导快照目录失败：%w", err)
	}
	snap := &RetrySnapshot{Dir: absDir}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(absDir)
		}
	}()

	// 1. 若原任务使用导入字体，在配置锁内一次性核对身份并复制私有字体副本，消除点击到开跑之间的竞态。
	if userFont != "" {
		fontsDst := filepath.Join(absDir, "fonts")
		if err := os.MkdirAll(fontsDst, 0o755); err != nil {
			return nil, fmt.Errorf("创建重导字体快照目录失败：%w", err)
		}
		var verifyErr error
		if snapErr := config.WithSnapshot(func(latest *config.Config) error {
			live := latest.FindUserFont(userFont)
			if live == nil {
				verifyErr = fmt.Errorf("原导入字体 %s 已被删除，无法用 WebView2 重新导出", userFont)
				return nil
			}
			if expectedFontFile != "" && live.FileName != expectedFontFile {
				verifyErr = fmt.Errorf("原导入字体 %s 已被替换为另一文件（原 %s，现 %s），无法用 WebView2 重新导出", userFont, expectedFontFile, live.FileName)
				return nil
			}
			if live.FileName == "" || live.FileName != filepath.Base(live.FileName) {
				verifyErr = fmt.Errorf("原导入字体文件名无效")
				return nil
			}
			dir, derr := fonts.Dir()
			if derr != nil {
				verifyErr = derr
				return nil
			}
			srcFont := filepath.Join(dir, live.FileName)
			st, serr := os.Stat(srcFont)
			if serr != nil || !st.Mode().IsRegular() {
				verifyErr = fmt.Errorf("原导入字体文件 %s 缺失或不可读，无法用 WebView2 重新导出", live.FileName)
				return nil
			}
			dstFont := filepath.Join(fontsDst, live.FileName)
			if cerr := copyFileContext(ctx, srcFont, dstFont); cerr != nil {
				verifyErr = fmt.Errorf("复制原导入字体快照失败：%w", cerr)
				return nil
			}
			fh, herr := fileHash(dstFont)
			if herr != nil {
				verifyErr = fmt.Errorf("校验字体快照哈希失败：%w", herr)
				return nil
			}
			snap.FontsDir = fontsDst
			snap.FontFile = live.FileName
			snap.FontHash = fh
			return nil
		}); snapErr != nil {
			return nil, snapErr
		}
		if verifyErr != nil {
			return nil, verifyErr
		}
	}

	// 2. 立即复制 Markdown 与关联本地图片，并复检复制期间源内容未被改写。
	inputDir := filepath.Join(absDir, "input")
	if err := os.MkdirAll(inputDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建重导输入快照目录失败：%w", err)
	}
	if kind == "export" {
		st, serr := os.Stat(sourcePath)
		if serr != nil || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("源 Markdown 文件不存在或不可读：%s", sourcePath)
		}
		dstMD := filepath.Join(inputDir, filepath.Base(sourcePath))
		if err := copyFileContext(ctx, sourcePath, dstMD); err != nil {
			return nil, fmt.Errorf("快照源 Markdown 失败：%w", err)
		}
		h, err := fileHash(dstMD)
		if err != nil {
			return nil, err
		}
		if err := archiveResources(ctx, sourcePath, inputDir); err != nil {
			return nil, fmt.Errorf("快照关联图片失败：%w", err)
		}
		resHashes, err := resourceHashes(dstMD)
		if err != nil {
			return nil, err
		}
		srcHashAfter, err := fileHash(sourcePath)
		if err != nil || srcHashAfter != h {
			return nil, fmt.Errorf("建立快照期间源 Markdown 发生变化，请重试")
		}
		srcResAfter, err := resourceHashes(sourcePath)
		if err != nil || !reflect.DeepEqual(srcResAfter, resHashes) {
			return nil, fmt.Errorf("建立快照期间关联图片发生变化，请重试")
		}
		snap.MDPath = dstMD
		snap.MDHash = h
		snap.Resources = resHashes
	} else {
		plan, err := archivePlan(outputDir, sourcePath, false)
		if err != nil {
			return nil, fmt.Errorf("无法定位原任务归档目录：%w", err)
		}
		m, err := (&Pipeline{}).resumableRunWithOptions(plan, false)
		if err != nil {
			return nil, fmt.Errorf("未找到完整可复用的已归档译文（%v），无法仅重导出", err)
		}
		if expectedZhHash != "" && m.TranslationHash != expectedZhHash {
			return nil, fmt.Errorf("归档译文已不是原失败任务时的版本，无法直接重导")
		}
		dstMD := filepath.Join(inputDir, filepath.Base(plan.ZhMDPath))
		if err := copyFileContext(ctx, plan.ZhMDPath, dstMD); err != nil {
			return nil, fmt.Errorf("快照已归档译文失败：%w", err)
		}
		h, err := fileHash(dstMD)
		if err != nil {
			return nil, err
		}
		if err := archiveResources(ctx, plan.ZhMDPath, inputDir); err != nil {
			return nil, fmt.Errorf("快照归档译文图片失败：%w", err)
		}
		resHashes, err := resourceHashes(dstMD)
		if err != nil {
			return nil, err
		}
		mAfter, err := (&Pipeline{}).resumableRunWithOptions(plan, false)
		if err != nil || !reflect.DeepEqual(mAfter, m) || h != m.TranslationHash || !reflect.DeepEqual(resHashes, m.TranslationResources) {
			return nil, fmt.Errorf("建立快照期间归档译文或图片发生变化，请重试")
		}
		snap.MDPath = dstMD
		snap.MDHash = h
		snap.Resources = resHashes
		snap.IsArchive = true
		snap.Total = m.Total
		snap.Done = m.Done
		snap.References = m.References
	}

	ok = true
	return snap, nil
}

// Verify 核对点击时建立的快照仍在快照目录边界内且内容哈希完好。
func (s *RetrySnapshot) Verify(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.Dir == "" || s.MDPath == "" || s.MDHash == "" {
		return fmt.Errorf("缺少完整的重导输入快照")
	}
	root, err := resolvedPath(s.Dir)
	if err != nil {
		return fmt.Errorf("重导快照目录缺失或不可读：%v", err)
	}
	mdResolved, err := resolvedPath(s.MDPath)
	if err != nil || !within(root, mdResolved) {
		return fmt.Errorf("重导 Markdown 快照缺失或路径越界")
	}
	h, err := fileHash(mdResolved)
	if err != nil || h != s.MDHash {
		return fmt.Errorf("重导 Markdown 快照已损坏或发生变化")
	}
	curRes, err := resourceHashes(mdResolved)
	if err != nil {
		return fmt.Errorf("重导图片快照读取失败：%v", err)
	}
	wantRes := s.Resources
	if wantRes == nil {
		wantRes = map[string]string{}
	}
	if !reflect.DeepEqual(curRes, wantRes) {
		return fmt.Errorf("重导图片快照已缺失或发生变化")
	}
	if s.FontFile != "" {
		if s.FontsDir == "" || s.FontFile != filepath.Base(s.FontFile) {
			return fmt.Errorf("重导字体快照记录无效")
		}
		fontResolved, ferr := resolvedPath(filepath.Join(s.FontsDir, s.FontFile))
		if ferr != nil || !within(root, fontResolved) {
			return fmt.Errorf("重导字体快照缺失或路径越界")
		}
		if s.FontHash == "" {
			return fmt.Errorf("重导字体快照缺少完整性哈希")
		}
		fh, herr := fileHash(fontResolved)
		if herr != nil || fh != s.FontHash {
			return fmt.Errorf("重导字体快照已损坏或发生变化")
		}
	}
	return ctx.Err()
}

// ExportRetrySnapshot 严格基于点击时建立的私有快照执行专用 WebView2 重新导出，
// 不再读取外部可能已修改的源文件或共享字体库，也绝不触发解析与翻译。
func (p *Pipeline) ExportRetrySnapshot(ctx context.Context, snap *RetrySnapshot, sourcePath string, plan *ArchivePlan) (*Result, error) {
	if err := snap.Verify(ctx); err != nil {
		return nil, fmt.Errorf("无法仅用 WebView2 重导快照（%v），不会重新触发解析和翻译", err)
	}
	if p.OverrideExport == nil {
		return nil, fmt.Errorf("缺少专用重导选项快照，不会重新触发解析和翻译")
	}
	if p.OverrideExport.UserFont != "" {
		if p.OverrideExport.UserFontFile == "" || snap.FontFile == "" || snap.FontFile != p.OverrideExport.UserFontFile {
			return nil, fmt.Errorf("缺少原导入字体 %s 对应的私有快照，不会重新触发解析和翻译", p.OverrideExport.UserFont)
		}
	}
	// 快照目录生命周期由上层任务队列托管（成功/移除/清理时删除，失败时保留供再次重试）。
	p.fontsDir = snap.FontsDir
	p.ownsFonts = false

	base := filepath.Base(sourcePath)
	stem := strings.TrimSuffix(base, filepath.Ext(sourcePath))
	useTOC := p.OverrideExport.TOC
	useTwo, _ := p.resolveEffectiveTwoColumn(p.Cfg, nil)

	if !snap.IsArchive {
		// 仅排版任务：从快照做结构规范化并写入独立工作副本，避免读取被修改的原始文件。
		renderDir := filepath.Dir(snap.MDPath)
		renderMD := snap.MDPath
		if rawMD, rerr := os.ReadFile(snap.MDPath); rerr == nil {
			norm, nst := repair.NormalizeStructure(string(rawMD))
			if rejErr := p.checkTableInput(nst); rejErr != nil {
				return nil, rejErr
			}
			if norm != string(rawMD) {
				tmpDir, terr := os.MkdirTemp("", "literature-retry-norm-*")
				if terr != nil {
					return nil, terr
				}
				defer os.RemoveAll(tmpDir)
				normMD := filepath.Join(tmpDir, filepath.Base(snap.MDPath))
				if werr := os.WriteFile(normMD, []byte(norm), 0o644); werr != nil {
					return nil, werr
				}
				if aerr := archiveResources(ctx, snap.MDPath, tmpDir); aerr != nil {
					return nil, aerr
				}
				renderDir = tmpDir
				renderMD = normMD
			}
		}
		outPDF := filepath.Join(plan.ZhPDFDir, stem+".pdf")
		finalPath, err := p.export(ctx, zhTarget{MDPath: renderMD, Dir: renderDir, Title: stem},
			outPDF, useTOC, useTwo, snap.Verify)
		if err != nil {
			return nil, err
		}
		renderHash, herr := fileHash(renderMD)
		if herr != nil {
			return nil, fmt.Errorf("校验重导 Markdown 快照失败：%w", herr)
		}
		renderRes, rerr := resourceHashes(renderMD)
		if rerr != nil {
			return nil, fmt.Errorf("校验重导图片快照失败：%w", rerr)
		}
		archivedMD, err := persistRetryArchiveMD(ctx, renderMD, renderHash, renderRes, plan.ZhMDDir, filepath.Base(snap.MDPath), true)
		if err != nil {
			return nil, fmt.Errorf("归档重导 Markdown 快照失败：%w", err)
		}
		return &Result{
			OutPDF: finalPath, ZHMD: archivedMD, WorkDir: plan.Dir,
			ExportReport: p.LastExportReport, ExportOptions: p.LastExportOptions,
		}, nil
	}

	p.logf("使用点击重导时建立的译文快照（%d 段），跳过解析与翻译，直接用 WebView2 排版导出", snap.Done)
	finalPath, err := p.export(ctx, zhTarget{MDPath: snap.MDPath, Dir: filepath.Dir(snap.MDPath), Title: stem},
		plan.ZhPDFPath, useTOC, useTwo, snap.Verify)
	if err != nil {
		return nil, fmt.Errorf("仅重试导出失败: %w（不会重新触发解析和翻译）", err)
	}
	archivedMD, err := persistRetryArchiveMD(ctx, snap.MDPath, snap.MDHash, snap.Resources, plan.ZhMDDir, filepath.Base(plan.ZhMDPath), false)
	if err != nil {
		return nil, fmt.Errorf("保存重导译文快照副本失败: %w（不会重新触发解析和翻译）", err)
	}
	return &Result{
		OutPDF: finalPath, ZHMD: archivedMD, WorkDir: plan.Dir,
		Total: snap.Total, Done: snap.Done, KeptReferences: snap.References,
		ExportReport: p.LastExportReport, ExportOptions: p.LastExportOptions,
	}, nil
}

// persistRetryArchiveMD 确保重导成功后的 Markdown 与关联图片落在持久归档目录中且与本次 PDF 一致：
//   - 若主目标已存在且正文与资源哈希一致，直接复用，不写多余文件；
//   - 若主目标不存在且 allowWritePrimary 为真（仅排版任务），写入主目标；
//   - 其余情况（主目标已被新任务改写，或翻译归档原译文已被删除）写入唯一子目录 retry-N/，
//     避免覆盖较新译文或复活用户主动删除的原归档译文。
func persistRetryArchiveMD(ctx context.Context, srcMD, srcHash string, srcRes map[string]string, destDir, destName string, allowWritePrimary bool) (string, error) {
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", err
	}
	wantRes := srcRes
	if wantRes == nil {
		wantRes = map[string]string{}
	}
	primary := filepath.Join(destDir, destName)
	st, statErr := os.Stat(primary)
	if statErr == nil && st.Mode().IsRegular() {
		if curHash, hErr := fileHash(primary); hErr == nil && curHash == srcHash {
			if curRes, rErr := resourceHashes(primary); rErr == nil {
				if curRes == nil {
					curRes = map[string]string{}
				}
				if reflect.DeepEqual(curRes, wantRes) {
					return primary, nil
				}
			}
		}
	} else if os.IsNotExist(statErr) && allowWritePrimary {
		if err := copyFileContext(ctx, srcMD, primary); err != nil {
			return "", err
		}
		if err := archiveResources(ctx, srcMD, destDir); err != nil {
			return "", err
		}
		return primary, nil
	}

	for i := 1; i <= 10000; i++ {
		subDir := filepath.Join(destDir, fmt.Sprintf("retry-%d", i))
		if err := os.Mkdir(subDir, 0o755); err != nil {
			if os.IsExist(err) {
				continue
			}
			return "", err
		}
		targetMD := filepath.Join(subDir, destName)
		if err := copyFileContext(ctx, srcMD, targetMD); err != nil {
			_ = os.RemoveAll(subDir)
			return "", err
		}
		if err := archiveResources(ctx, srcMD, subDir); err != nil {
			_ = os.RemoveAll(subDir)
			return "", err
		}
		return targetMD, nil
	}
	return "", fmt.Errorf("无法在 %s 下分配唯一的重导归档子目录", destDir)
}
