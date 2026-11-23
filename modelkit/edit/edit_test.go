package edit

import (
	"strings"
	"testing"
)

func TestExactReplace(t *testing.T) {
	out, n, err := Apply("hello world\n", "world", "there", false)
	if err != nil || n != 1 || out != "hello there\n" {
		t.Fatalf("out=%q n=%d err=%v", out, n, err)
	}
}

func TestAmbiguousFails(t *testing.T) {
	_, _, err := Apply("a a a", "a", "b", false)
	ee, ok := err.(*Error)
	if !ok || ee.Kind != "ambiguous" {
		t.Fatalf("err=%v", err)
	}
}

func TestReplaceAll(t *testing.T) {
	out, n, err := Apply("a a a", "a", "b", true)
	if err != nil || n != 3 || out != "b b b" {
		t.Fatalf("out=%q n=%d err=%v", out, n, err)
	}
}

func TestCRLFPreserved(t *testing.T) {
	src := "line1\r\nline2\r\nline3\r\n"
	out, _, err := Apply(src, "line2", "LINE2", false)
	if err != nil {
		t.Fatal(err)
	}
	if out != "line1\r\nLINE2\r\nline3\r\n" {
		t.Fatalf("out=%q", out)
	}
}

func TestMixedEndingsPreservedPerRegion(t *testing.T) {
	src := "one\ntwo\r\nthree\n"
	out, _, err := Apply(src, "two", "TWO", false)
	if err != nil {
		t.Fatal(err)
	}
	if out != "one\nTWO\r\nthree\n" {
		t.Fatalf("out=%q", out)
	}
}

func TestModelViewMatchesCRLFFile(t *testing.T) {
	// Model copies text as shown by a reader (LF), file is CRLF.
	src := "func a() {\r\n\treturn 1\r\n}\r\n"
	out, _, err := Apply(src, "\treturn 1", "\treturn 2", false)
	if err != nil {
		t.Fatal(err)
	}
	if out != "func a() {\r\n\treturn 2\r\n}\r\n" {
		t.Fatalf("out=%q", out)
	}
}

func TestTypographicTier(t *testing.T) {
	src := "say “hello” — ok\n"
	out, _, err := Apply(src, `say "hello" - ok`, "done", false)
	if err != nil {
		t.Fatal(err)
	}
	if out != "done\n" {
		t.Fatalf("out=%q", out)
	}
}

func TestTrailingWhitespaceTier(t *testing.T) {
	src := "alpha   \nbeta\t\n"
	out, _, err := Apply(src, "alpha\nbeta", "gamma\ndelta", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "gamma") || !strings.Contains(out, "delta") {
		t.Fatalf("out=%q", out)
	}
}

func TestMissHintShowsClosestLines(t *testing.T) {
	src := "package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n"
	_, _, err := Apply(src, "func main() {\n\tprintln(\"bye\")\n}", "x", false)
	if err == nil {
		t.Fatal("expected miss")
	}
	ee := err.(*Error)
	if ee.Kind != "not_found" || !strings.Contains(ee.Hint, "3: func main() {") {
		t.Fatalf("kind=%s hint=%q", ee.Kind, ee.Hint)
	}
}

func TestMissHintAlreadyApplied(t *testing.T) {
	src := "aaaaaaaaaaaaaaaaaaaa NEWCODE bbbbbbbbbbbbbbbbbbbb\n"
	_, _, err := Apply(src, "old text that is not here at all", "aaaaaaaaaaaaaaaaaaaa NEWCODE bbbbbbbbbbbbbbbbbbbb", false)
	if err == nil {
		t.Fatal("expected miss")
	}
	if !strings.Contains(err.Error(), "already be applied") {
		t.Fatalf("err=%v", err)
	}
}

func TestIdenticalAndEmpty(t *testing.T) {
	if _, _, err := Apply("x", "a", "a", false); err == nil {
		t.Fatal("identical should fail")
	}
	if _, _, err := Apply("x", "", "a", false); err == nil {
		t.Fatal("empty oldString should fail")
	}
}

func TestEndingsOnlyChange(t *testing.T) {
	out, _, err := Apply("a\nb\n", "a\nb\n", "a\r\nb\r\n", false)
	if err != nil {
		t.Fatal(err)
	}
	if out != "a\r\nb\r\n" {
		t.Fatalf("out=%q", out)
	}
}

func TestMultiLineReplaceInCRLF(t *testing.T) {
	src := "a\r\nb\r\nc\r\n"
	out, _, err := Apply(src, "a\nb", "x\ny", false)
	if err != nil {
		t.Fatal(err)
	}
	if out != "x\r\ny\r\nc\r\n" {
		t.Fatalf("out=%q", out)
	}
}
