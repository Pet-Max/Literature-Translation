package markdownmeta

import "testing"

func TestFenceLineAndTableInterruptContracts(t *testing.T) {
	if _, _, ok := FenceLine([]byte("    ```")); ok {
		t.Fatal("4-space indented backticks must not be treated as a CommonMark fence")
	}
	if _, _, ok := FenceLine([]byte("\t~~~")); ok {
		t.Fatal("tab-indented tildes must not be treated as a CommonMark fence")
	}
	if ch, n, ok := FenceLine([]byte("   ```go")); !ok || ch != '`' || n != 3 {
		t.Fatalf("3-space indented fence should match, got ch=%q n=%d ok=%v", ch, n, ok)
	}
	if TableInterrupt([]byte("    ```")) {
		t.Fatal("4-space indented fence line must not interrupt a table")
	}
	if TableInterrupt([]byte("<tablet>not-html-block")) {
		t.Fatal("unknown lookalike tag <tablet> must not interrupt a table")
	}
	if !TableInterrupt([]byte("<div>block")) || !TableInterrupt([]byte("</table>")) {
		t.Fatal("valid HTML block open/close tags should interrupt a table")
	}
}
