package export

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrintMarkdownIPCPreservesContentGateFailureRecord(t *testing.T) {
	dir := t.TempDir()
	md := filepath.Join(dir, "oversized_table.md")
	var sb strings.Builder
	sb.WriteString("<table><tr><td>A</td></tr>")
	for i := 0; i < 20001; i++ {
		sb.WriteString("<tr></tr>")
	}
	sb.WriteString("</table>\n")
	if err := os.WriteFile(md, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	outPDF := filepath.Join(dir, "out.pdf")
	rep, err := PrintMarkdown(context.Background(), md, dir, outPDF, MarkdownOptions{
		Engine: EngineWebView2,
		TaskID: "task-ipc-content-gate",
	}, nil)
	if err == nil {
		t.Fatal("expected content gate error for oversized HTML table")
	}
	if rep.Failure == nil {
		t.Fatal("expected non-nil Failure record across IPC")
	}
	if rep.Failure.Stage != "content_gate" || rep.Failure.ErrorCode != "table_truncated" || rep.Failure.ErrorSource != "ContentGate" {
		t.Fatalf("IPC lost structured ContentGate classification: %+v", *rep.Failure)
	}
}
