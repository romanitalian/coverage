package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// module creates a module with one file and a profile covering 2 of 3
// statements, and makes it the working directory.
func module(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	writeFile(t, "go.mod", []byte("module example.com/m\n"), 0o644)
	writeFile(t, "a.go", []byte("package m\n\nfunc A() {\n\tprintln(1)\n\tprintln(2)\n}\n\nfunc B() {\n\tprintln(3)\n}\n"), 0o644)
	writeFile(t, "coverage.out", []byte("mode: set\nexample.com/m/a.go:3.10,6.2 2 1\nexample.com/m/a.go:8.10,10.2 1 0\n"), 0o644)
}

func runArgs(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestReports(t *testing.T) {
	module(t)
	for _, r := range []string{"packages", "files", "functions", "lines"} {
		code, out, errs := runArgs(r)
		if code != exitOK || !strings.Contains(out, "66.6%") || errs != "" {
			t.Errorf("%s: code %d\n%s\n%s", r, code, out, errs)
		}
	}
}

func TestGate(t *testing.T) {
	module(t)
	if code, _, _ := runArgs("packages", "-fail-under", "66"); code != exitOK {
		t.Errorf("66: code %d", code)
	}
	code, _, errs := runArgs("packages", "-fail-under", "66.67")
	if code != exitBelow || !strings.Contains(errs, "below -fail-under 66.67%") {
		t.Errorf("66.67: code %d, %s", code, errs)
	}
	writeFile(t, "empty.out", []byte("mode: set\n"), 0o644)
	if code, _, errs := runArgs("packages", "-profile", "empty.out", "-fail-under", "50"); code != exitError || !strings.Contains(errs, "no statements") {
		t.Errorf("empty gate: %d %s", code, errs)
	}
}

func TestUsageAndErrors(t *testing.T) {
	module(t)
	cases := []struct {
		args []string
		code int
	}{
		{nil, exitUsage},
		{[]string{"help"}, exitOK},
		{[]string{"packages", "-h"}, exitOK},
		{[]string{"version"}, exitOK},
		{[]string{"nope"}, exitUsage},
		{[]string{"files", "-format", "yaml"}, exitUsage},
		{[]string{"files", "-fail-under", "NaN"}, exitUsage},
		{[]string{"files", "-hide-above", "120"}, exitUsage},
		{[]string{"files", "-bogus"}, exitUsage},
		{[]string{"files", "extra"}, exitUsage},
		{[]string{"files", "-profile", "missing.out"}, exitError},
		{[]string{"files", "-exclude", "[bad"}, exitError},
		{[]string{"files", "-o", filepath.Join("no", "such", "dir", "x")}, exitError},
	}
	for _, c := range cases {
		if code, _, _ := runArgs(c.args...); code != c.code {
			t.Errorf("%v: code %d, want %d", c.args, code, c.code)
		}
	}
}

func TestOutputFileAndHideAbove(t *testing.T) {
	module(t)
	code, out, _ := runArgs("functions", "-hide-above", "50", "-format", "json", "-o", "f.json")
	if code != exitOK || out != "" {
		t.Fatalf("code %d, stdout %q", code, out)
	}
	b, _ := os.ReadFile("f.json")
	if !strings.Contains(string(b), `"name": "B"`) || strings.Contains(string(b), `"name": "A"`) || strings.Contains(string(b), `"statements": 0`) {
		t.Errorf("hide-above:\n%s", b)
	}
	t.Setenv("SOURCE_DATE_EPOCH", "1700000000")
	if code, out, _ := runArgs("files", "-format", "cobertura", "-module", "example.com/m"); code != exitOK || !strings.Contains(out, `timestamp="1700000000"`) {
		t.Errorf("cobertura: %d\n%s", code, out)
	}
	if code, _, errs := runArgs("files", "-exclude", "nothing/..."); code != exitOK || !strings.Contains(errs, "matched no file") {
		t.Errorf("exclude warning: %d %s", code, errs)
	}
}

func writeFile(t *testing.T, name string, data []byte, perm os.FileMode) {
	t.Helper()
	if err := os.WriteFile(name, data, perm); err != nil {
		t.Fatal(err)
	}
}
