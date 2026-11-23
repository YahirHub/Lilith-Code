package shell

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// runToolbox executes a command line in the portable shell with an empty
// PATH so every external command must resolve through the Go toolbox (or
// fail), mirroring the existing portable tests.
func runToolbox(t *testing.T, dir, command string, disabled ...string) Result {
	t.Helper()
	res, err := Run(context.Background(), Request{
		Command:          command,
		Dir:              dir,
		Shell:            ShellPortable,
		DisabledPortable: disabled,
	})
	if err != nil {
		t.Fatalf("Run(%q) error: %v (result %+v)", command, err, res)
	}
	return res
}

func expectRun(t *testing.T, dir, command, wantStdout string) {
	t.Helper()
	res := runToolbox(t, dir, command)
	if res.ExitCode != 0 || res.Stdout != wantStdout {
		t.Fatalf("Run(%q) = exit %d stdout %q stderr %q, want stdout %q", command, res.ExitCode, res.Stdout, res.Stderr, wantStdout)
	}
}

func TestPortableSedSubset(t *testing.T) {
	t.Setenv("PATH", "")
	dir := t.TempDir()
	expectRun(t, dir, `printf 'hello world\nfoo world\n' | sed 's/world/lilith/'`, "hello lilith\nfoo lilith\n")
	expectRun(t, dir, `printf 'a\nb\nc\n' | sed -n '2p'`, "b\n")
	expectRun(t, dir, `printf 'keep\ndrop x\nkeep2\n' | sed '/x/d'`, "keep\nkeep2\n")
	expectRun(t, dir, `printf 'a\nb\n' | sed '1d'`, "b\n")
	expectRun(t, dir, `printf 'aaa\n' | sed 's/a/b/g'`, "bbb\n")

	path := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(path, []byte("x=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	expectRun(t, dir, `sed -i 's/1/2/' f.txt`, "")
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "x=2\n" {
		t.Fatalf("sed -i result = %q err %v", data, err)
	}

	res := runToolbox(t, dir, `printf 'a\n' | sed 'y/a/b/'`)
	if res.ExitCode != 2 || !strings.Contains(res.Stderr, "unsupported") {
		t.Fatalf("unsupported sed command must fail explicitly: %+v", res)
	}
}

func TestPortableAwkSubset(t *testing.T) {
	t.Setenv("PATH", "")
	dir := t.TempDir()
	expectRun(t, dir, `printf 'a 1\nb 2\n' | awk '{s+=$2} END {print s}'`, "3\n")
	expectRun(t, dir, `printf 'x:y:z\n' | awk -F: '{print $2}'`, "y\n")
	expectRun(t, dir, `printf 'l1\nl2\n' | awk 'NR==2'`, "l2\n")
	expectRun(t, dir, `printf 'a b c\n' | awk '{print NF, $1}'`, "3 a\n")
	expectRun(t, dir, `awk 'BEGIN {print "start"}'`, "start\n")
	expectRun(t, dir, `printf 'foo 9\nbar 1\n' | awk '$1=="foo" {print $2}'`, "9\n")
	expectRun(t, dir, `printf 'a\nb\n' | awk '{print NR": "$0}'`, "1: a\n2: b\n")

	res := runToolbox(t, dir, `printf 'x\n' | awk 'function f() {} {print}'`)
	if res.ExitCode != 2 || !strings.Contains(res.Stderr, "not supported") {
		t.Fatalf("awk user functions must fail explicitly: %+v", res)
	}
}

func TestPortableSortUniqCutTrRev(t *testing.T) {
	t.Setenv("PATH", "")
	dir := t.TempDir()
	expectRun(t, dir, `printf 'b\na\nc\n' | sort`, "a\nb\nc\n")
	expectRun(t, dir, `printf '10\n2\n1\n' | sort -n`, "1\n2\n10\n")
	expectRun(t, dir, `printf 'a\nb\n' | sort -r`, "b\na\n")
	expectRun(t, dir, `printf 'b 2\na 1\n' | sort -k2 -n`, "a 1\nb 2\n")
	expectRun(t, dir, `printf 'a\na\nb\n' | sort | uniq`, "a\nb\n")

	res := runToolbox(t, dir, `printf 'a\na\nb\n' | uniq -c`)
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "2 a") || !strings.Contains(res.Stdout, "1 b") {
		t.Fatalf("uniq -c: %+v", res)
	}
	expectRun(t, dir, `printf 'a:b:c\nd:e:f\n' | cut -d: -f2`, "b\ne\n")
	expectRun(t, dir, `printf 'hello\n' | cut -c 2-4`, "ell\n")
	expectRun(t, dir, `printf 'abc\n' | tr 'a-z' 'A-Z'`, "ABC\n")
	expectRun(t, dir, `printf 'a1b2\n' | tr -d '0-9'`, "ab\n")
	expectRun(t, dir, `printf 'aabb\n' | tr -s 'a'`, "abb\n")
	expectRun(t, dir, `printf 'abc\n' | rev`, "cba\n")
}

func TestPortableXargs(t *testing.T) {
	t.Setenv("PATH", "")
	dir := t.TempDir()
	expectRun(t, dir, `printf 'a b c\n' | xargs echo`, "a b c\n")
	expectRun(t, dir, `printf 'a\nb\n' | xargs -n1 echo item`, "item a\nitem b\n")
	expectRun(t, dir, `printf 'one\ntwo\n' | xargs -I{} echo pre-{}`, "pre-one\npre-two\n")
}

func TestPortableDiff(t *testing.T) {
	t.Setenv("PATH", "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("one\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := runToolbox(t, dir, `diff a.txt a.txt`)
	if res.ExitCode != 0 || res.Stdout != "" {
		t.Fatalf("identical diff: %+v", res)
	}
	res = runToolbox(t, dir, `diff -u a.txt b.txt`)
	if res.ExitCode != 1 || !strings.Contains(res.Stdout, "@@") || !strings.Contains(res.Stdout, "-two") || !strings.Contains(res.Stdout, "+three") {
		t.Fatalf("unified diff: %+v", res)
	}
}

func TestPortableToolboxDisabledByConfiguration(t *testing.T) {
	t.Setenv("PATH", "")
	dir := t.TempDir()
	// Default configuration: every toolbox command is enabled.
	expectRun(t, dir, `printf 'x\n' | sed 's/x/y/'`, "y\n")
	// Disabled: the handler is skipped and, with no native executable in
	// PATH, the shell reports the command as disabled by configuration.
	res := runToolbox(t, dir, `printf 'x\n' | sed 's/x/y/'`, "sed")
	if res.ExitCode != 127 || !strings.Contains(res.Stderr, "disabled by configuration") {
		t.Fatalf("disabled sed: %+v", res)
	}
	// Other commands are unaffected by sed being disabled.
	res = runToolbox(t, dir, `printf 'ab\n' | rev`, "sed")
	if res.ExitCode != 0 || res.Stdout != "ba\n" {
		t.Fatalf("rev with sed disabled: %+v", res)
	}
}

func TestPortableToolboxDisabledFallsBackToNative(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake native executable is a POSIX shell script")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "sed"), []byte("#!/bin/sh\necho native-sed\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	dir := t.TempDir()
	res := runToolbox(t, dir, `sed anything`, "sed")
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "native-sed") {
		t.Fatalf("disabled sed must fall back to the native executable: %+v", res)
	}
}
