// Command coverage prints exact reports from Go coverage profiles.
//
//	go test -coverprofile=coverage.out ./...
//	coverage packages                     per package
//	coverage files                        per file
//	coverage functions                    per function
//	coverage lines                        lines not fully covered, per-file line totals
//	coverage packages -fail-under 80      CI gate: exit 3 when below 80 %
//	coverage files -format cobertura -o coverage.xml
//
// It reads the profiles, go.mod and the source files, writes only to stdout
// or -o, and runs nothing.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/romanitalian/coverage/internal/profile"
	"github.com/romanitalian/coverage/internal/render"
	"github.com/romanitalian/coverage/internal/report"
	"github.com/romanitalian/coverage/internal/term"
)

// Exit codes.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
	exitBelow = 3 // total below -fail-under
)

// version is set with -ldflags "-X main.version=v1.2.3"; otherwise the module
// version from the build info is used (go install …@v1.2.3).
var version = ""

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

const usage = `coverage: exact reports from Go coverage profiles

Usage:
  coverage <report> [flags]

Reports:
  packages    coverage per package
  files       coverage per file
  functions   coverage per function
  lines       lines not fully covered, and line totals per file
  version     print the version

Flags (every report):
  -profile file      coverage profile; repeat or comma-separate to merge (default coverage.out)
  -module path       module path to strip from names (default: from the nearest go.mod)
  -exclude glob      leave out files or packages, e.g. "cmd/...", "*_mock.go"; repeatable
  -fail-under pct    exit 3 when total coverage is below pct
  -hide-above pct    hide rows with coverage at or above pct
  -format name       table, json, markdown, html, cobertura, lcov, badge (default table)
  -o file            write to file instead of stdout

Flags (lines):
  -list=false        do not list lines that are not fully covered
  -summary=false     do not print the per-file table

Exit codes: 0 ok, 1 error, 2 usage, 3 coverage below -fail-under.
Coverage is the share of statements that ran, as go test -cover counts it.
`

type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error {
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			*l = append(*l, s)
		}
	}
	return nil
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	cmd, args := args[0], args[1:]
	switch cmd {
	case "-h", "-help", "--help", "help":
		fmt.Fprint(stdout, usage)
		return exitOK
	case "version", "-version", "--version":
		fmt.Fprintln(stdout, "coverage", buildVersion())
		return exitOK
	}
	kind := render.Kind(cmd)
	if !slices.Contains([]render.Kind{render.Packages, render.Files, render.Functions, render.Lines}, kind) {
		fmt.Fprintf(stderr, "coverage: unknown report %q\n\n%s", cmd, usage)
		return exitUsage
	}

	fs := flag.NewFlagSet("coverage "+cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var profiles, excludes listFlag
	fs.Var(&profiles, "profile", "")
	fs.Var(&excludes, "exclude", "")
	module := fs.String("module", "", "")
	failUnder := fs.Float64("fail-under", -1, "")
	hideAbove := fs.Float64("hide-above", -1, "")
	format := fs.String("format", "table", "")
	out := fs.String("o", "", "")
	list := fs.Bool("list", true, "")
	summary := fs.Bool("summary", true, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, usage)
			return exitOK
		}
		fmt.Fprintf(stderr, "coverage %s: %v\n\nRun 'coverage help' for the flags.\n", cmd, err)
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "coverage %s: unexpected argument %q (profiles go with -profile)\n", cmd, fs.Arg(0))
		return exitUsage
	}
	*format = strings.ToLower(*format)
	if !slices.Contains(render.Formats, *format) {
		fmt.Fprintf(stderr, "coverage %s: unknown -format %q (use %s)\n", cmd, *format, strings.Join(render.Formats, ", "))
		return exitUsage
	}
	for name, v := range map[string]float64{"fail-under": *failUnder, "hide-above": *hideAbove} {
		if math.IsNaN(v) || v > 100 || (v < 0 && v != -1) {
			fmt.Fprintf(stderr, "coverage %s: -%s must be between 0 and 100\n", cmd, name)
			return exitUsage
		}
	}
	if len(profiles) == 0 {
		profiles = listFlag{"coverage.out"}
	}

	warn := func(format string, a ...any) { fmt.Fprintf(stderr, "coverage: warning: "+format+"\n", a...) }
	fail := func(err error) int {
		fmt.Fprintf(stderr, "coverage: %v\n", err)
		return exitError
	}

	prof, err := profile.ParseFiles(profiles...)
	if err != nil {
		return fail(err)
	}
	data, err := report.Load(prof, report.Options{Dir: ".", Module: *module, Excludes: excludes})
	if err != nil {
		return fail(err)
	}
	for _, w := range data.Warnings {
		warn("%s", w)
	}
	if *failUnder >= 0 && data.Total.Statements == 0 {
		return fail(errors.New("no statements to measure (empty profile, or everything excluded); the gate cannot pass on nothing"))
	}

	doc := render.Doc{Kind: kind, Total: data.Total, List: *list, Summary: *summary, Threshold: *failUnder}
	switch kind {
	case render.Packages:
		doc.Rows = data.Packages()
	case render.Files:
		doc.Rows = data.FileRows()
	case render.Functions:
		doc.Rows = data.Functions()
	case render.Lines:
		doc.Rows = data.LineRows()
	}
	if *hideAbove >= 0 {
		// Rows without statements (empty functions) have nothing to improve.
		doc.Rows = slices.DeleteFunc(doc.Rows, func(r report.Row) bool {
			return r.Statements == 0 || !r.Below(*hideAbove)
		})
	}

	dst := stdout
	colour := false
	var file *os.File
	if *out != "" {
		if file, err = os.Create(*out); err != nil {
			return fail(err)
		}
		dst = file
	} else if f, ok := stdout.(*os.File); ok {
		colour = term.Colour(f)
	}
	cwd, _ := os.Getwd()
	bw := bufio.NewWriterSize(dst, 64*1024)
	err = render.Write(bw, *format, doc, render.Options{
		Colour: colour, Data: data, Cwd: cwd, Version: buildVersion(), Now: now(),
	})
	if ferr := bw.Flush(); err == nil {
		err = ferr
	}
	if file != nil {
		// A full disk often shows up only when the file is closed.
		if cerr := file.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		return fail(err)
	}

	if *failUnder >= 0 && data.Total.Below(*failUnder) {
		fmt.Fprintf(stderr, "coverage: total %s is below -fail-under %s%%\n",
			report.FormatPct(data.Total.Tenths()), strconv.FormatFloat(*failUnder, 'f', -1, 64))
		return exitBelow
	}
	return exitOK
}

// now honours SOURCE_DATE_EPOCH for reproducible Cobertura timestamps.
func now() time.Time {
	if s := os.Getenv("SOURCE_DATE_EPOCH"); s != "" {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return time.Unix(n, 0)
		}
	}
	return time.Now()
}

func buildVersion() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "devel"
}
