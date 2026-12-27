package pipeline

import (
	"context"
	"literature-translation/internal/config"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReview02BlockedReports(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source.md")
	ctx := context.Background()
	if err := os.WriteFile(src, []byte("<table>"+strings.Repeat("<tr></tr>", 20001)+"</table>"), 0600); err != nil {
		t.Fatal(err)
	}
	plan := &ArchivePlan{Dir: dir, ZhMDDir: dir, ZhPDFDir: dir, ZhPDFPath: filepath.Join(dir, "test.pdf")}
	check := func(p *Pipeline, err error) {
		t.Helper()
		r := p.LastExportReport
		if err == nil || r == nil || len(r.Diagnostics) != 1 || r.Diagnostics[0].Code != "table_truncated" || r.Diagnostics[0].Severity != "blocking" {
			t.Errorf("err=%v report=%+v", err, r)
		}
	}
	p := &Pipeline{Cfg: config.Default()}
	_, err := p.ExportMDPlan(ctx, src, plan)
	check(p, err)
	snap, err := CreateRetrySnapshot(ctx, filepath.Join(dir, "snap"), "export", src, dir, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	z := &Pipeline{Cfg: config.Default(), OverrideExport: &EffectiveExportOptions{Engine: "webview2"}}
	_, err = z.ExportRetrySnapshot(ctx, snap, src, plan)
	check(z, err)
}
