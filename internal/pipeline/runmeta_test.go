package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/config"
	"literature-translation/internal/engine"
)

// Reproduce the archived input format independently of the new matcher.
func preRetirementFingerprint(t *testing.T, c *config.Config, lang string) (digest, translationKey string) {
	t.Helper()
	lang = strings.TrimSpace(lang)
	if strings.EqualFold(lang, "en") {
		lang = ""
	}
	key := engine.BuildCacheKey(engine.BuildSystem(glossaryPairs(c), c.Rules.ActiveText(), ""),
		c.Export.Bilingual, c.Translate.SkipReferences, c.LLM.Model)
	b, err := json.Marshal(struct {
		Key, Provider, Parser string
		Spelling, Symbols     bool
		Lang                  string `json:"Lang,omitempty"`
	}{key, c.LLM.BaseURL, c.MinerU.ModelVersion, c.Repair.Spelling, c.Repair.Symbols, lang})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)), key
}

func TestRetiredMinerULanguagesKeepArchiveAndProgress(t *testing.T) {
	for _, lang := range []string{"", "en", "ch", "chinese_cht", "japan", "korean"} {
		name := lang
		if name == "" {
			name = "unset"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			p, err := New(config.Default(), Callbacks{})
			if err != nil {
				t.Fatal(err)
			}
			source := filepath.Join(t.TempDir(), "paper.pdf")
			plan, err := NewArchivePlan(t.TempDir(), source)
			if err != nil {
				t.Fatal(err)
			}
			write := func(path, contents string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			const original = "%PDF-1.4 test source"
			const chunk = "Original paragraph."
			const result = "原段译文。"
			write(source, original)
			write(plan.EnMDPath, chunk)
			write(plan.ZhMDPath, result)
			if _, err := p.beginRun(ctx, source, plan.EnMDPath, plan.ZhMDPath, plan); err != nil {
				t.Fatal(err)
			}
			metaPath := metadataPath(plan.ZhMDPath, plan)
			m, err := readRunMeta(metaPath)
			if err != nil {
				t.Fatal(err)
			}
			canonical, key := preRetirementFingerprint(t, p.Cfg, "en")
			if m.ConfigFingerprint != canonical {
				t.Fatal("the default archived fingerprint changed")
			}
			m.ConfigFingerprint, _ = preRetirementFingerprint(t, p.Cfg, lang)
			m.ProgressFile = "previous-progress.jsonl"
			if err := writeRunMeta(ctx, metaPath, m); err != nil {
				t.Fatal(err)
			}
			if !p.reusableArchiveParse(plan) {
				t.Fatal("previous incomplete run should reuse the parsed document")
			}
			oldPath := filepath.Join(filepath.Dir(plan.ProgressPath), m.ProgressFile)
			progress, err := engine.NewProgress(oldPath, key)
			if err != nil {
				t.Fatal(err)
			}
			progress.Record(0, chunk, result)
			path, err := p.beginRun(ctx, source, plan.EnMDPath, plan.ZhMDPath, plan)
			if err != nil || path != oldPath {
				t.Fatalf("old checkpoint path lost: %s, %v", path, err)
			}
			resumed, err := engine.NewProgress(path, key)
			if err != nil || !resumed.Reusable(0, chunk) || resumed.Reusable(0, "Changed paragraph.") {
				t.Fatalf("checkpoint content or source-check not preserved: %v", err)
			}
			if next, err := readRunMeta(metaPath); err != nil || next.ConfigFingerprint != canonical {
				t.Fatalf("new metadata must write the default fingerprint: %v", err)
			}
			// Complete the fixture, then restore the old metadata hash as an upgrade would see it.
			if err := p.finishRun(ctx, source, plan.EnMDPath, plan.ZhMDPath, plan, &translateOutcome{Total: 1, Done: 1}); err != nil {
				t.Fatal(err)
			}
			completed, err := readRunMeta(metaPath)
			if err != nil {
				t.Fatal(err)
			}
			completed.ConfigFingerprint = m.ConfigFingerprint
			if err := writeRunMeta(ctx, metaPath, completed); err != nil {
				t.Fatal(err)
			}
			exportCtx, cancel := context.WithCancel(ctx)
			cancel() // Verify routing without needing the PDF renderer or an external service.
			if _, attempted, reason, err := p.ResumeExport(exportCtx, plan); !attempted || reason != "" || !errors.Is(err, context.Canceled) {
				t.Fatalf("expected export-only path, got attempted=%v reason=%q err=%v", attempted, reason, err)
			}

			reject := func(what string) {
				t.Helper()
				if _, err := p.resumableRun(plan); err == nil || p.reusableArchiveParse(plan) {
					t.Fatalf("stale archive accepted after %s", what)
				}
			}
			write(source, "changed PDF")
			reject("source change")
			write(source, original)
			parser := p.Cfg.MinerU.ModelVersion
			p.Cfg.MinerU.ModelVersion = "pipeline"
			reject("parser change")
			p.Cfg.MinerU.ModelVersion = parser
			p.Cfg.LLM.Model += "-different"
			reject("translation model change")
		})
	}
}
