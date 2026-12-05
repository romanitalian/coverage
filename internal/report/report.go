// Package report turns a merged profile into the numbers every output shows.
//
// One rule holds everywhere: coverage is the share of statements (the
// profile's NumStmt) whose block ran at least once, as `go test -cover` and
// `go tool cover` count it. Packages, files, functions and the CI gate all use
// it, so their totals agree.
package report

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/romanitalian/coverage/internal/profile"
	"github.com/romanitalian/coverage/internal/source"
)

// Counts are covered and total statements.
type Counts struct {
	Statements int64
	Covered    int64
}

func (c *Counts) add(o Counts) {
	c.Statements += o.Statements
	c.Covered += o.Covered
}

// Tenths is the coverage in tenths of a percent, rounded down, so 79.96 % is
// 799 and never shows as 80.0. It is -1 when there are no statements.
func (c Counts) Tenths() int64 {
	if c.Statements == 0 {
		return -1
	}
	return c.Covered * 1000 / c.Statements
}

// Below reports whether the exact coverage is below pct percent.
func (c Counts) Below(pct float64) bool {
	return float64(c.Covered)*100 < pct*float64(c.Statements)
}

// FormatPct renders Tenths as "87.5%", or "-" without statements.
func FormatPct(t int64) string {
	if t < 0 {
		return "-"
	}
	return fmt.Sprintf("%d.%d%%", t/10, t%10)
}

// LineState is the coverage of one source line.
type LineState uint8

// Line states. Partial means some statements on the line ran and some did not,
// as in `if err != nil { return err }` with the error never returned.
const (
	Covered LineState = iota + 1
	Partial
	Uncovered
)

// Line is one executable line.
type Line struct {
	N     int
	State LineState
	Hits  int64 // largest count of the statements on the line
}

// File is the coverage of one source file.
type File struct {
	Name    string // as in the profile
	Display string // without the module prefix
	Package string // display package, "." for the module root
	Path    string // on disk; "" when the source was not found
	Counts
	Blocks []profile.Block
	src    *source.File
	lines  []Line
}

// Lines returns the executable lines of the file. With the source, a line is
// executable when a statement starts on it; without it, every line a block
// with statements spans is (closing braces and comments included).
func (f *File) Lines() []Line {
	if f.lines == nil {
		f.lines = computeLines(f)
	}
	return f.lines
}

// Exact reports whether line data comes from the source rather than ranges.
func (f *File) Exact() bool { return f.src != nil }

// Data is a profile resolved against the sources.
type Data struct {
	Files    []*File // sorted by display name
	Total    Counts
	Warnings []string
	Module   source.Module
}

// Options configure Load.
type Options struct {
	Dir      string   // where to look for go.mod; usually "."
	Module   string   // module path to strip; overrides go.mod when set
	Excludes []string // globs on display paths; "dir/..." matches a subtree
}

// Load resolves a profile: display names, sources on disk, exclusions.
func Load(p *profile.Profile, opt Options) (*Data, error) {
	mod, _ := source.FindModule(opt.Dir)
	if opt.Module != "" {
		if opt.Module != mod.Path {
			mod.Root = "" // a different module: sources are not under this go.mod
		}
		mod.Path = strings.TrimSuffix(opt.Module, "/")
	}
	r := source.Resolver{Module: mod}
	for _, pat := range opt.Excludes {
		if _, err := path.Match(strings.TrimSuffix(pat, "/..."), ""); err != nil {
			return nil, fmt.Errorf("bad -exclude pattern %q: %w", pat, err)
		}
	}
	d := &Data{Module: mod}
	used := make([]bool, len(opt.Excludes))
	missing := 0
	for _, pf := range p.Files {
		f := &File{Name: pf.Name, Display: r.Display(pf.Name), Package: r.Package(pf.Name), Blocks: pf.Blocks}
		if i := excluded(f, opt.Excludes); i >= 0 {
			used[i] = true
			continue
		}
		for _, b := range f.Blocks {
			if b.NumStmt == 0 {
				continue
			}
			f.Statements += int64(b.NumStmt)
			if b.Count > 0 {
				f.Covered += int64(b.NumStmt)
			}
		}
		if p, ok := r.Path(pf.Name); ok {
			f.Path = p
			src, err := source.Analyze(p)
			if err != nil {
				d.Warnings = append(d.Warnings, fmt.Sprintf("%s: %v; using block ranges", f.Display, err))
			} else {
				f.src = src
			}
		} else {
			missing++
		}
		d.Total.add(f.Counts)
		d.Files = append(d.Files, f)
	}
	for i, u := range used {
		if !u {
			d.Warnings = append(d.Warnings, fmt.Sprintf("-exclude %q matched no file", opt.Excludes[i]))
		}
	}
	if missing > 0 {
		d.Warnings = append(d.Warnings, fmt.Sprintf(
			"%d of %d files not found on disk (run from the module root or set -module); their line and function data are approximate",
			missing, len(d.Files)))
	}
	slices.SortFunc(d.Files, func(a, b *File) int { return strings.Compare(a.Display, b.Display) })
	return d, nil
}

// excluded returns the index of the first pattern matching the file or its
// package, or -1.
func excluded(f *File, pats []string) int {
	for i, pat := range pats {
		if dir, ok := strings.CutSuffix(pat, "/..."); ok {
			if f.Package == dir || strings.HasPrefix(f.Package, dir+"/") || dir == "." || dir == "" {
				return i
			}
			continue
		}
		if m, _ := path.Match(pat, f.Display); m {
			return i
		}
		if m, _ := path.Match(pat, f.Package); m {
			return i
		}
	}
	return -1
}

// Row is one line of a report.
type Row struct {
	Name string // package, file, or function
	File string // functions: display file
	Line int    // functions: first line
	Counts
	// Lines report only.
	LineCounts *LineCounts
	Ranges     []Range
}

// LineCounts are the line totals of a file.
type LineCounts struct {
	Executable, Covered, Partial, Uncovered int
}

// Range is a run of consecutive lines that are not fully covered.
type Range struct {
	From, To int
	Partial  bool // every line in the run is partial
}

// Packages groups files by package.
func (d *Data) Packages() []Row {
	var rows []Row
	idx := map[string]int{}
	for _, f := range d.Files {
		i, ok := idx[f.Package]
		if !ok {
			i = len(rows)
			idx[f.Package] = i
			rows = append(rows, Row{Name: f.Package})
		}
		rows[i].add(f.Counts)
	}
	slices.SortFunc(rows, func(a, b Row) int { return strings.Compare(a.Name, b.Name) })
	return rows
}

// FileRows is one row per file.
func (d *Data) FileRows() []Row {
	rows := make([]Row, 0, len(d.Files))
	for _, f := range d.Files {
		rows = append(rows, Row{Name: f.Display, Counts: f.Counts})
	}
	return rows
}

// Functions is one row per function. Blocks outside any function (package
// level function literals) form a "(package level)" row, and a file whose
// source was not found forms one "(source not found)" row, so the rows always
// add up to the total.
func (d *Data) Functions() []Row {
	var rows []Row
	for _, f := range d.Files {
		if f.src == nil {
			rows = append(rows, Row{Name: "(source not found)", File: f.Display, Counts: f.Counts})
			continue
		}
		fr := make([]Row, len(f.src.Funcs))
		var outside Counts
		bi := 0
		for _, b := range f.Blocks {
			if b.NumStmt == 0 {
				continue
			}
			c := Counts{Statements: int64(b.NumStmt)}
			if b.Count > 0 {
				c.Covered = c.Statements
			}
			// A block belongs to the function whose extent it overlaps, as in
			// `go tool cover -func`. Blocks and functions are both sorted.
			for bi < len(f.src.Funcs) && !before(b, f.src.Funcs[bi].End) {
				bi++
			}
			if bi < len(f.src.Funcs) && !after(b, f.src.Funcs[bi].Start) {
				fr[bi].add(c)
			} else {
				outside.add(c)
			}
		}
		for i, fn := range f.src.Funcs {
			fr[i].Name, fr[i].File, fr[i].Line = fn.Name, f.Display, fn.Start.Line
		}
		rows = append(rows, fr...)
		if outside.Statements > 0 {
			rows = append(rows, Row{Name: "(package level)", File: f.Display, Counts: outside})
		}
	}
	return rows
}

// before: the block starts before position p.
func before(b profile.Block, p source.Pos) bool {
	return b.StartLine < p.Line || b.StartLine == p.Line && b.StartCol < p.Col
}

// after: the block ends at or before position p.
func after(b profile.Block, p source.Pos) bool {
	return b.EndLine < p.Line || b.EndLine == p.Line && b.EndCol <= p.Col
}

// LineRows is one row per file with line totals and the lines not fully
// covered.
func (d *Data) LineRows() []Row {
	rows := make([]Row, 0, len(d.Files))
	for _, f := range d.Files {
		lc := &LineCounts{}
		ranges := []Range{}
		for _, l := range f.Lines() {
			lc.Executable++
			switch l.State {
			case Covered:
				lc.Covered++
				continue
			case Partial:
				lc.Partial++
			case Uncovered:
				lc.Uncovered++
			}
			partial := l.State == Partial
			if n := len(ranges); n > 0 && ranges[n-1].To == l.N-1 && ranges[n-1].Partial == partial {
				ranges[n-1].To = l.N
			} else {
				ranges = append(ranges, Range{From: l.N, To: l.N, Partial: partial})
			}
		}
		rows = append(rows, Row{Name: f.Display, Counts: f.Counts, LineCounts: lc, Ranges: ranges})
	}
	return rows
}

func computeLines(f *File) []Line {
	type acc struct {
		ran, missed bool
		hits        int64
	}
	byLine := map[int]*acc{}
	mark := func(line int, count int64) {
		a := byLine[line]
		if a == nil {
			a = &acc{hits: count}
			byLine[line] = a
		}
		a.hits = max(a.hits, count)
		if count > 0 {
			a.ran = true
		} else {
			a.missed = true
		}
	}
	if f.src != nil {
		// Each statement start lies in at most one block; blocks are sorted
		// and do not overlap, so a forward walk finds them.
		bi := 0
		for _, s := range f.src.Stmts {
			for bi < len(f.Blocks) && endsBefore(f.Blocks[bi], s) {
				bi++
			}
			if bi == len(f.Blocks) {
				break
			}
			b := f.Blocks[bi]
			if b.NumStmt == 0 || !startsAtOrBefore(b, s) {
				continue // statement outside any counted block
			}
			mark(s.Line, b.Count)
		}
	} else {
		for _, b := range f.Blocks {
			if b.NumStmt == 0 {
				continue
			}
			end := b.EndLine
			if b.EndCol <= 1 && end > b.StartLine {
				end-- // the block ends at the start of a line: that line is not in it
			}
			for l := b.StartLine; l <= end; l++ {
				mark(l, b.Count)
			}
		}
	}
	lines := make([]Line, 0, len(byLine))
	for n, a := range byLine {
		st := Covered
		switch {
		case a.ran && a.missed:
			st = Partial
		case !a.ran:
			st = Uncovered
		}
		lines = append(lines, Line{N: n, State: st, Hits: a.hits})
	}
	slices.SortFunc(lines, func(a, b Line) int { return a.N - b.N })
	return lines
}

func endsBefore(b profile.Block, p source.Pos) bool {
	return b.EndLine < p.Line || b.EndLine == p.Line && b.EndCol <= p.Col
}

func startsAtOrBefore(b profile.Block, p source.Pos) bool {
	return b.StartLine < p.Line || b.StartLine == p.Line && b.StartCol <= p.Col
}
