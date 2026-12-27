package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReview02PerCellOwnership(t *testing.T) {
	const head = "| ID | A | B |\n| --- | --- | --- |\n"
	for _, row := range [][2]string{{"ID013 | $x$ | $y$", "ID013 | $y$ | $x$"}, {"ID013 |  | 39", "ID013 | 1 | 39"}, {"ID013 | 12 | 39", "ID014 | 12 | 39"}, {"Z | 12 | 39", "Z | 88 | 39"}, {"A | ![](a.png) | ![](b.png)", "A | ![](b.png) | ![](a.png)"}} {
		src := head + "| " + row[0] + " |"
		dst := head + "| " + row[1] + " |"
		f := Freeze(src, 1)
		u := dst
		for i, v := range f.Mapping {
			tokens := PlaceholderRE.FindAllString(f.Text, -1)
			u = strings.ReplaceAll(u, v, tokens[i-1])
		}
		if len(Validate(f.Text, u)) == 0 {
			t.Error("accepted", u)
		}
		if out := AssembleTranslatedChunks([]string{src}, []string{dst}, nil, false); out != src {
			t.Error("corrupt reassembly", out)
		}
	}
	if len(Validate(head+"| 1 | x | y |", strings.Replace(head, "---", "BAD", 1)+"| 1 | x | y |")) == 0 {
		t.Error("invalid separator accepted")
	}
}

func TestReview02ModelTableFreeze(t *testing.T) {
	for _, s := range []string{"ID | Value\r--- | ---\r　ID002 | 2.37e-6\r", "| ID | Value |\n| --- | --- |\n| <!-- lit-row:1 --> ID002 | 2.37e-6 |\n| ID009 | 1 |", "> ID | Value\r\n> --- | ---\r\n> ID002 | 2.37e-6\r\n", "ID | Value\n--- | ---\nID002 <!-- lit-row:2 --> | 2.37e-6"} {
		f := freezeForTranslation(s)
		if strings.Contains(f.Text, "ID002") || strings.Contains(f.Text, "2.37e-6") || Unfreeze(f.Text, f.Mapping) != s {
			t.Fatalf("model received non-text data or roundtrip changed: %q", f.Text)
		}
		if !validRestoredTable(s, strings.ReplaceAll(s, "Value", "测量值")) || validRestoredTable(s, strings.ReplaceAll(s, "2.37e-6", "2.37e-7")) {
			t.Fatal("checkpoint validation")
		}
	}
}

func TestReview02TableContinuationAndCheckpoint(t *testing.T) {
	const prefix = "Key | Value\n--- | ---\n"
	for _, pair := range [][2]string{
		{"A | one\nID002\nB | two", "A | one\nID009\nB | two"},
		{"A | one\nID002\nB | two", "A | one\nB | two"},
		{"| A | one |\n| B | two |", "| A | one |\n\n| B | two |"},
		{"| <!-- lit-row:19 --> ID002 | 5 |", "| <!-- lit-row:19 --> ID008 | 5 |"},
		{"| <!-- lit-row:19 --> | 5 |", "| <!-- lit-row:19 --> 12 | 5 |"},
	} {
		if validRestoredTable(prefix+pair[0], prefix+pair[1]) {
			t.Errorf("accepted bad checkpoint: %q", pair[1])
		}
	}
	s := prefix + "ID002\nID003 | 3.5\n\nOutside the table."
	f := freezeForTranslation(s)
	if strings.Contains(f.Text, "ID002") || strings.Contains(f.Text, "ID003") || Unfreeze(f.Text, f.Mapping) != s {
		t.Error(f.Text)
	}
	if !validRestoredTable(s, strings.Replace(s, "Outside the table.", "表格之后。\n继续说明。", 1)) {
		t.Error("unrelated prose was treated as rows")
	}
}

// A matching source hash alone is not enough. Seed an old wrong checkpoint,
// swap two tokens in the first reply, then return a correct translation.
func TestReview02RetryAndReuse(t *testing.T) {
	const input = "| Sample | Low | High | Count |\n| --- | --- | --- | --- |\n| AB008 | $x$ | $y$ | 517 |"
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			http.Error(w, "bad", 400)
			return
		}
		var msg string
		for _, m := range req.Messages {
			if m.Role == "user" {
				msg = m.Content
				break
			}
		}
		if strings.Contains(msg, "AB008") || strings.Contains(msg, "517") || strings.Contains(msg, "$x$") {
			t.Error("unprotected model request")
		}
		msg = strings.Replace(msg, "Sample", "样本", 1)
		if calls.Add(1) == 1 {
			tokens := PlaceholderRE.FindAllString(msg, -1)
			if len(tokens) != 4 {
				t.Errorf("expected 4 frozen cells, got %d", len(tokens))
				http.Error(w, "bad", 400)
				return
			}
			msg = strings.NewReplacer(tokens[1], tokens[2], tokens[2], tokens[1]).Replace(msg)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": ChatMessage{Role: "assistant", Content: msg}}}})
	}))
	defer srv.Close()
	dir := t.TempDir()
	op := TranslateOptions{MDText: input, OutPath: filepath.Join(dir, "translated.md"), ProgressPath: filepath.Join(dir, "state.jsonl"), Bilingual: true, LLM: LLMOptions{BaseURL: srv.URL, APIKey: "test", Model: "local", Concurrency: 1}}
	key := BuildCacheKey(BuildSystem(nil, "", ""), true, false, "local")
	p, err := NewProgress(op.ProgressPath, key)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.Record(0, input, strings.Replace(input, "$x$ | $y$", "$y$ | $x$", 1)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		result, err := TranslateContext(context.Background(), op)
		if err != nil || result.Done != 1 || calls.Load() != 2 {
			t.Fatalf("run=%d calls=%d result=%+v err=%v", i, calls.Load(), result, err)
		}
		b, err := os.ReadFile(op.OutPath)
		if err != nil || strings.Count(string(b), "AB008 | $x$ | $y$ | 517") != 2 || !strings.Contains(string(b), "样本") {
			t.Fatalf("%s : %v", b, err)
		}
	}
}
