package shell

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPortableTarAndGzip(t *testing.T) {
	t.Setenv("PATH", "")
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "inner", "hello.txt"), []byte("hola\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	expectRun(t, dir, `tar -czf bundle.tgz inner`, "")
	res := runToolbox(t, dir, `tar -tzf bundle.tgz`)
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "inner/hello.txt") {
		t.Fatalf("tar list: %+v", res)
	}
	expectRun(t, dir, `mkdir out`, "")
	expectRun(t, dir, `tar -xzf bundle.tgz -C out`, "")
	data, err := os.ReadFile(filepath.Join(dir, "out", "inner", "hello.txt"))
	if err != nil || string(data) != "hola\n" {
		t.Fatalf("tar extract = %q err %v", data, err)
	}
	expectRun(t, dir, `printf 'datos\n' | gzip | gunzip`, "datos\n")
}

func TestPortableZipUnzip(t *testing.T) {
	t.Setenv("PATH", "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nota.txt"), []byte("zip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	expectRun(t, dir, `zip pack.zip nota.txt`, "")
	res := runToolbox(t, dir, `unzip -l pack.zip`)
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "nota.txt") {
		t.Fatalf("unzip -l: %+v", res)
	}
	expectRun(t, dir, `mkdir out`, "")
	expectRun(t, dir, `unzip -o -d out pack.zip`, "")
	data, err := os.ReadFile(filepath.Join(dir, "out", "nota.txt"))
	if err != nil || string(data) != "zip\n" {
		t.Fatalf("unzip extract = %q err %v", data, err)
	}
}

func TestPortableCurlAndWget(t *testing.T) {
	t.Setenv("PATH", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/echo":
			body, _ := io.ReadAll(r.Body)
			_, _ = w.Write(body)
		case "/missing":
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = w.Write([]byte("hola"))
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	expectRun(t, dir, "curl -s "+srv.URL, "hola")
	expectRun(t, dir, "curl -s -d 'a=1' "+srv.URL+"/echo", "a=1")
	expectRun(t, dir, "curl -s -H 'X-Test: si' "+srv.URL, "hola")

	res := runToolbox(t, dir, "curl -sf "+srv.URL+"/missing")
	if res.ExitCode != 22 {
		t.Fatalf("curl -f on 404 must exit 22: %+v", res)
	}
	expectRun(t, dir, "curl -s -o page.txt "+srv.URL, "")
	data, err := os.ReadFile(filepath.Join(dir, "page.txt"))
	if err != nil || string(data) != "hola" {
		t.Fatalf("curl -o = %q err %v", data, err)
	}
	expectRun(t, dir, "wget -q -O - "+srv.URL, "hola")
	res = runToolbox(t, dir, "wget -q "+srv.URL+"/missing")
	if res.ExitCode != 8 {
		t.Fatalf("wget on 404 must exit 8: %+v", res)
	}
}

func TestPortableJqSubset(t *testing.T) {
	t.Setenv("PATH", "")
	dir := t.TempDir()
	expectRun(t, dir, `printf '{"a":{"b":42}}' | jq -c '.a.b'`, "42\n")
	expectRun(t, dir, `printf '{"name":"li"}' | jq -r '.name'`, "li\n")
	expectRun(t, dir, `printf '{"items":[1,2,3]}' | jq -c '.items[]'`, "1\n2\n3\n")
	expectRun(t, dir, `printf '{"a":1,"b":2}' | jq -c '.a, .b'`, "1\n2\n")
	expectRun(t, dir, `printf '{"a":[1,2]}' | jq '.a | length'`, "2\n")
	expectRun(t, dir, `printf '{"a":null}' | jq -c '.missing'`, "null\n")
	expectRun(t, dir, `printf '[{"n":"x"},{"n":"y"}]' | jq -r '.[].n'`, "x\ny\n")

	res := runToolbox(t, dir, `printf '{}' | jq 'map(.)'`)
	if res.ExitCode != 2 || !strings.Contains(res.Stderr, "not supported") {
		t.Fatalf("unsupported jq functions must fail explicitly: %+v", res)
	}
}

func TestPortableCommandNamesCoversToolbox(t *testing.T) {
	names := PortableCommandNames()
	if !slices.IsSorted(names) {
		t.Fatalf("PortableCommandNames must be sorted: %v", names)
	}
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	for _, want := range []string{
		"rg", "grep", "find", "ls", "cat", "head", "tail", "wc", "mkdir", "touch",
		"cp", "mv", "rm", "chmod", "sha256sum",
		"sed", "awk", "sort", "uniq", "cut", "tr", "xargs", "rev", "diff",
		"tar", "gzip", "gunzip", "zip", "unzip", "curl", "wget", "jq",
	} {
		if !set[want] {
			t.Errorf("PortableCommandNames missing %q", want)
		}
	}
	if set["ripgrep"] {
		t.Error("the internal ripgrep alias must not be listed")
	}
}
