// Package render writes reports as a table, JSON, Markdown, HTML, Cobertura
// XML or LCOV. Output is buffered by the caller and always sorted the same
// way, so CI logs and diffs are stable.
package render

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/romanitalian/coverage/internal/report"
)

// Formats lists the accepted -format values.
var Formats = []string{"table", "json", "markdown", "html", "cobertura", "lcov", "badge"}

// Kind is the report: packages, files, functions or lines.
type Kind string

// Report kinds.
const (
	Packages  Kind = "packages"
	Files     Kind = "files"
	Functions Kind = "functions"
	Lines     Kind = "lines"
)

// Doc is one report ready to render.
type Doc struct {
	Kind      Kind
	Rows      []report.Row
	Total     report.Counts
	List      bool    // lines: print the lines not fully covered
	Summary   bool    // lines: print the per-file table
	Threshold float64 // -fail-under, or -1
}

// Options carry what some formats need beyond the rows.
type Options struct {
	Colour  bool
	Data    *report.Data // cobertura, lcov: every file's lines
	Cwd     string       // cobertura, lcov: paths are relative to it
	Version string
	Now     time.Time
}

// Write renders doc in format.
func Write(w io.Writer, format string, doc Doc, opt Options) error {
	switch format {
	case "table":
		return table(w, doc, opt)
	case "json":
		return jsonDoc(w, doc)
	case "markdown":
		return markdown(w, doc)
	case "html":
		return htmlDoc(w, doc)
	case "cobertura":
		return cobertura(w, opt)
	case "lcov":
		return lcov(w, opt)
	case "badge":
		return badge(w, doc)
	}
	return fmt.Errorf("unknown format %q (use %s)", format, strings.Join(Formats, ", "))
}

// columns of each report, left to right.
func columns(k Kind) []string {
	switch k {
	case Packages:
		return []string{"Package", "Statements", "Covered", "Coverage"}
	case Functions:
		return []string{"Function", "File", "Statements", "Coverage"}
	case Lines:
		return []string{"File", "Lines", "Covered", "Partial", "Uncovered", "Coverage"}
	}
	return []string{"File", "Statements", "Covered", "Coverage"}
}

func cells(k Kind, r report.Row) []string {
	pct := report.FormatPct(r.Tenths())
	st, cov := strconv.FormatInt(r.Statements, 10), strconv.FormatInt(r.Covered, 10)
	switch k {
	case Functions:
		loc := r.File
		if r.Line > 0 {
			loc += ":" + strconv.Itoa(r.Line)
		}
		return []string{r.Name, loc, st, pct}
	case Lines:
		lc := r.LineCounts
		return []string{r.Name, strconv.Itoa(lc.Executable), strconv.Itoa(lc.Covered),
			strconv.Itoa(lc.Partial), strconv.Itoa(lc.Uncovered), pct}
	}
	return []string{r.Name, st, cov, pct}
}

func totalCells(k Kind, doc Doc) []string {
	pct := report.FormatPct(doc.Total.Tenths())
	st, cov := strconv.FormatInt(doc.Total.Statements, 10), strconv.FormatInt(doc.Total.Covered, 10)
	switch k {
	case Functions:
		return []string{"Total", "", st, pct}
	case Lines:
		var lc report.LineCounts
		for _, r := range doc.Rows {
			lc.Executable += r.LineCounts.Executable
			lc.Covered += r.LineCounts.Covered
			lc.Partial += r.LineCounts.Partial
			lc.Uncovered += r.LineCounts.Uncovered
		}
		return []string{"Total", strconv.Itoa(lc.Executable), strconv.Itoa(lc.Covered),
			strconv.Itoa(lc.Partial), strconv.Itoa(lc.Uncovered), pct}
	}
	return []string{"Total", st, cov, pct}
}

// level grades a percentage for colour and markers: 2 good, 1 fair, 0 poor.
func level(t int64, threshold float64) int {
	if t < 0 {
		return 2
	}
	pct := float64(t) / 10
	if threshold >= 0 {
		if pct >= threshold {
			return 2
		}
		return 0
	}
	switch {
	case pct >= 80:
		return 2
	case pct >= 50:
		return 1
	}
	return 0
}

// Ranges formats line runs as "12-14, 20, 31 (partial)".
func Ranges(rs []report.Range) string {
	var b strings.Builder
	for i, r := range rs {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(strconv.Itoa(r.From))
		if r.To != r.From {
			b.WriteByte('-')
			b.WriteString(strconv.Itoa(r.To))
		}
		if r.Partial {
			b.WriteString(" (partial)")
		}
	}
	return b.String()
}

// ---- table ---------------------------------------------------------------

func table(w io.Writer, doc Doc, opt Options) error {
	paint := func(s string, lvl int) string {
		if !opt.Colour {
			return s
		}
		code := [...]string{"31", "33", "32"}[lvl]
		return "\033[" + code + "m" + s + "\033[0m"
	}
	if doc.Kind == Lines && doc.List {
		width := 0
		for _, r := range doc.Rows {
			if len(r.Ranges) > 0 {
				width = max(width, len(r.Name))
			}
		}
		any := false
		for _, r := range doc.Rows {
			if len(r.Ranges) == 0 {
				continue
			}
			any = true
			fmt.Fprintf(w, "%-*s  %s\n", width, r.Name, Ranges(r.Ranges))
		}
		if !any {
			fmt.Fprintln(w, "Every executable line is covered.")
		}
		if !doc.Summary {
			return nil
		}
		fmt.Fprintln(w)
	}
	head := columns(doc.Kind)
	rows := make([][]string, 0, len(doc.Rows)+1)
	for _, r := range doc.Rows {
		rows = append(rows, cells(doc.Kind, r))
	}
	total := totalCells(doc.Kind, doc)
	widths := make([]int, len(head))
	for i, h := range head {
		widths[i] = len(h)
	}
	for _, r := range append(rows, total) {
		for i, c := range r {
			widths[i] = max(widths[i], len(c))
		}
	}
	line := func(cs []string, pctLevel int) {
		for i, c := range cs {
			if i > 0 {
				io.WriteString(w, "  ")
			}
			pad := widths[i] - len(c)
			if i == 0 || (doc.Kind == Functions && i == 1) {
				io.WriteString(w, c)
				if i < len(cs)-1 {
					io.WriteString(w, strings.Repeat(" ", pad))
				}
				continue
			}
			io.WriteString(w, strings.Repeat(" ", pad))
			if i == len(cs)-1 && pctLevel >= 0 {
				c = paint(c, pctLevel)
			}
			io.WriteString(w, c)
		}
		io.WriteString(w, "\n")
	}
	upper := make([]string, len(head))
	for i, h := range head {
		upper[i] = strings.ToUpper(h)
	}
	line(upper, -1)
	for i, r := range rows {
		line(r, level(doc.Rows[i].Tenths(), doc.Threshold))
	}
	sep := 0
	for _, wd := range widths {
		sep += wd
	}
	io.WriteString(w, strings.Repeat("-", sep+2*(len(widths)-1))+"\n")
	line(total, level(doc.Total.Tenths(), doc.Threshold))
	return nil
}

// ---- json ----------------------------------------------------------------

type jsonCounts struct {
	Statements int64    `json:"statements"`
	Covered    int64    `json:"covered"`
	Percent    *float64 `json:"percent"` // null without statements
}

type jsonRow struct {
	Name string `json:"name"`
	File string `json:"file,omitempty"`
	Line int    `json:"line,omitempty"`
	jsonCounts
	Lines     *report.LineCounts `json:"lines,omitempty"`
	Uncovered *[]jsonRange       `json:"uncovered,omitempty"` // [] when every line is covered
}

type jsonRange struct {
	From    int  `json:"from"`
	To      int  `json:"to"`
	Partial bool `json:"partial"`
}

func toJSONCounts(c report.Counts) jsonCounts {
	out := jsonCounts{Statements: c.Statements, Covered: c.Covered}
	if t := c.Tenths(); t >= 0 {
		v := float64(t) / 10
		out.Percent = &v
	}
	return out
}

func jsonDoc(w io.Writer, doc Doc) error {
	out := struct {
		Report string     `json:"report"`
		Total  jsonCounts `json:"total"`
		Rows   []jsonRow  `json:"rows"`
	}{Report: string(doc.Kind), Total: toJSONCounts(doc.Total), Rows: []jsonRow{}}
	for _, r := range doc.Rows {
		jr := jsonRow{Name: r.Name, File: r.File, Line: r.Line, jsonCounts: toJSONCounts(r.Counts), Lines: r.LineCounts}
		if doc.Kind == Lines {
			rs := make([]jsonRange, 0, len(r.Ranges))
			for _, x := range r.Ranges {
				rs = append(rs, jsonRange{x.From, x.To, x.Partial})
			}
			jr.Uncovered = &rs
		}
		out.Rows = append(out.Rows, jr)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// ---- markdown ------------------------------------------------------------

var marker = [...]string{"🔴", "🟡", "🟢"}

// markdown is plain GitHub/GitLab flavoured Markdown without inline styles,
// so it renders in job summaries and merge request notes.
func markdown(w io.Writer, doc Doc) error {
	t := doc.Total.Tenths()
	fmt.Fprintf(w, "### Coverage %s %s\n\n", marker[level(t, doc.Threshold)], report.FormatPct(t))
	fmt.Fprintf(w, "%d of %d statements covered", doc.Total.Covered, doc.Total.Statements)
	if doc.Threshold >= 0 {
		verdict := "passes"
		if doc.Total.Below(doc.Threshold) {
			verdict = "is below"
		}
		fmt.Fprintf(w, "; %s the minimum of %s%%", verdict, strconv.FormatFloat(doc.Threshold, 'f', -1, 64))
	}
	fmt.Fprint(w, ".\n\n")
	head := columns(doc.Kind)
	fmt.Fprintf(w, "| %s |\n|", strings.Join(head, " | "))
	for i := range head {
		if i == 0 || (doc.Kind == Functions && i == 1) {
			io.WriteString(w, " --- |")
		} else {
			io.WriteString(w, " ---: |")
		}
	}
	io.WriteString(w, "\n")
	esc := func(s string) string { return strings.ReplaceAll(s, "|", `\|`) }
	for _, r := range doc.Rows {
		cs := cells(doc.Kind, r)
		cs[0] = "`" + esc(cs[0]) + "`"
		cs[len(cs)-1] = marker[level(r.Tenths(), doc.Threshold)] + " " + cs[len(cs)-1]
		fmt.Fprintf(w, "| %s |\n", strings.Join(cs, " | "))
	}
	tc := totalCells(doc.Kind, doc)
	for i := range tc {
		if tc[i] != "" {
			tc[i] = "**" + tc[i] + "**"
		}
	}
	fmt.Fprintf(w, "| %s |\n", strings.Join(tc, " | "))
	if doc.Kind == Lines && doc.List {
		fmt.Fprint(w, "\n<details><summary>Lines not fully covered</summary>\n\n")
		for _, r := range doc.Rows {
			if len(r.Ranges) > 0 {
				fmt.Fprintf(w, "- `%s`: %s\n", esc(r.Name), Ranges(r.Ranges))
			}
		}
		fmt.Fprint(w, "\n</details>\n")
	}
	return nil
}

// ---- html ----------------------------------------------------------------

func htmlDoc(w io.Writer, doc Doc) error {
	io.WriteString(w, `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Coverage</title>
<style>
body{font:14px system-ui,sans-serif;margin:2rem;color:#1f2328}
table{border-collapse:collapse}th,td{padding:.3rem .8rem;border-bottom:1px solid #d0d7de;text-align:right}
th:first-child,td:first-child{text-align:left}td.l2{color:#1a7f37}td.l1{color:#9a6700}td.l0{color:#cf222e}
tfoot td{font-weight:600}code{font-size:13px}
@media (prefers-color-scheme:dark){body{background:#0d1117;color:#e6edf3}th,td{border-color:#30363d}}
</style></head><body>
`)
	t := doc.Total.Tenths()
	fmt.Fprintf(w, "<h1>Coverage %s</h1>\n<p>%d of %d statements covered.</p>\n<table><thead><tr>",
		report.FormatPct(t), doc.Total.Covered, doc.Total.Statements)
	for _, h := range columns(doc.Kind) {
		fmt.Fprintf(w, "<th>%s</th>", h)
	}
	io.WriteString(w, "</tr></thead><tbody>\n")
	row := func(cs []string, lvl int, tag string) {
		io.WriteString(w, "<tr>")
		for i, c := range cs {
			cls := ""
			if i == len(cs)-1 {
				cls = fmt.Sprintf(` class="l%d"`, lvl)
			}
			fmt.Fprintf(w, "<%s%s>%s</%s>", tag, cls, html.EscapeString(c), tag)
		}
		io.WriteString(w, "</tr>\n")
	}
	for _, r := range doc.Rows {
		row(cells(doc.Kind, r), level(r.Tenths(), doc.Threshold), "td")
	}
	io.WriteString(w, "</tbody><tfoot>")
	row(totalCells(doc.Kind, doc), level(t, doc.Threshold), "td")
	io.WriteString(w, "</tfoot></table>\n")
	if doc.Kind == Lines && doc.List {
		io.WriteString(w, "<h2>Lines not fully covered</h2>\n<ul>\n")
		for _, r := range doc.Rows {
			if len(r.Ranges) > 0 {
				fmt.Fprintf(w, "<li><code>%s</code>: %s</li>\n", html.EscapeString(r.Name), html.EscapeString(Ranges(r.Ranges)))
			}
		}
		io.WriteString(w, "</ul>\n")
	}
	io.WriteString(w, "</body></html>\n")
	return nil
}

// ---- cobertura, lcov -----------------------------------------------------

// reportPath is the file name CI systems match against the repository: the
// path on disk relative to the working directory, or the display name.
func reportPath(f *report.File, cwd string) string {
	if f.Path != "" && cwd != "" {
		if rel, err := filepath.Rel(cwd, f.Path); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return f.Display
}

func rate(n, of int) string {
	if of == 0 {
		return "1"
	}
	return strconv.FormatFloat(float64(n)/float64(of), 'f', 4, 64)
}

// cobertura writes Cobertura XML (coverage-04.dtd), which GitLab uses for
// merge request coverage and Jenkins, Azure and Codecov read. Lines with some
// statements run and some not are marked as branches 1 of 2.
func cobertura(w io.Writer, opt Options) error {
	if opt.Data == nil {
		return fmt.Errorf("cobertura needs the profile data")
	}
	type pkg struct {
		name    string
		classes strings.Builder
		valid   int
		covered int
	}
	var pkgs []*pkg
	byName := map[string]*pkg{}
	var lv, lc, bv, bc int
	for _, f := range opt.Data.Files {
		p := byName[f.Package]
		if p == nil {
			p = &pkg{name: f.Package}
			byName[f.Package] = p
			pkgs = append(pkgs, p)
		}
		var body strings.Builder
		fv, fc := 0, 0
		for _, l := range f.Lines() {
			fv++
			if l.Hits > 0 {
				fc++
			}
			if l.State == report.Partial {
				bv += 2
				bc++
				fmt.Fprintf(&body, `          <line number="%d" hits="%d" branch="true" condition-coverage="50%% (1/2)"/>`+"\n", l.N, l.Hits)
			} else {
				fmt.Fprintf(&body, `          <line number="%d" hits="%d" branch="false"/>`+"\n", l.N, l.Hits)
			}
		}
		lv += fv
		lc += fc
		p.valid += fv
		p.covered += fc
		fmt.Fprintf(&p.classes, `      <class name="%s" filename="%s" line-rate="%s" branch-rate="0" complexity="0">`+"\n        <methods/>\n        <lines>\n%s        </lines>\n      </class>\n",
			xmlEsc(f.Display), xmlEsc(reportPath(f, opt.Cwd)), rate(fc, fv), body.String())
	}
	ts := opt.Now.Unix()
	io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+"\n")
	io.WriteString(w, `<!DOCTYPE coverage SYSTEM "http://cobertura.sourceforge.net/xml/coverage-04.dtd">`+"\n")
	fmt.Fprintf(w, `<coverage line-rate="%s" branch-rate="%s" lines-covered="%d" lines-valid="%d" branches-covered="%d" branches-valid="%d" complexity="0" version="%s" timestamp="%d">`+"\n",
		rate(lc, lv), rate(bc, bv), lc, lv, bc, bv, xmlEsc(opt.Version), ts)
	fmt.Fprintf(w, "  <sources>\n    <source>%s</source>\n  </sources>\n  <packages>\n", xmlEsc(filepath.ToSlash(opt.Cwd)))
	for _, p := range pkgs {
		fmt.Fprintf(w, `    <package name="%s" line-rate="%s" branch-rate="0" complexity="0">`+"\n    <classes>\n%s    </classes>\n    </package>\n",
			xmlEsc(p.name), rate(p.covered, p.valid), p.classes.String())
	}
	io.WriteString(w, "  </packages>\n</coverage>\n")
	return nil
}

func xmlEsc(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// lcov writes the LCOV tracefile format (genhtml, Codecov, Coveralls, IDE
// gutters). Partial lines carry two branches, one taken.
func lcov(w io.Writer, opt Options) error {
	if opt.Data == nil {
		return fmt.Errorf("lcov needs the profile data")
	}
	fnRows := map[string][]report.Row{}
	for _, r := range opt.Data.Functions() {
		if r.Line > 0 {
			fnRows[r.File] = append(fnRows[r.File], r)
		}
	}
	for _, f := range opt.Data.Files {
		fmt.Fprintf(w, "TN:\nSF:%s\n", reportPath(f, opt.Cwd))
		fns := fnRows[f.Display]
		fnHit := 0
		for _, r := range fns {
			fmt.Fprintf(w, "FN:%d,%s\n", r.Line, r.Name)
		}
		for _, r := range fns {
			hit := 0
			if r.Covered > 0 {
				hit = 1
				fnHit++
			}
			fmt.Fprintf(w, "FNDA:%d,%s\n", hit, r.Name)
		}
		fmt.Fprintf(w, "FNF:%d\nFNH:%d\n", len(fns), fnHit)
		lf, lh, brf, brh := 0, 0, 0, 0
		for _, l := range f.Lines() {
			if l.State == report.Partial {
				fmt.Fprintf(w, "BRDA:%d,0,0,%d\nBRDA:%d,0,1,0\n", l.N, l.Hits, l.N)
				brf += 2
				brh++
			}
		}
		for _, l := range f.Lines() {
			fmt.Fprintf(w, "DA:%d,%d\n", l.N, l.Hits)
			lf++
			if l.Hits > 0 {
				lh++
			}
		}
		fmt.Fprintf(w, "BRF:%d\nBRH:%d\nLF:%d\nLH:%d\nend_of_record\n", brf, brh, lf, lh)
	}
	return nil
}

// ---- badge ---------------------------------------------------------------

// badge writes a flat SVG badge "coverage | 87.5%" for a README, coloured by
// the total: with -fail-under, green at or above it and red below; otherwise
// on a scale from red (under 50 %) to bright green (90 % and more).
func badge(w io.Writer, doc Doc) error {
	t := doc.Total.Tenths()
	value := report.FormatPct(t)
	colour := "#9f9f9f" // no statements
	switch {
	case t < 0:
	case doc.Threshold >= 0 && doc.Total.Below(doc.Threshold):
		colour = "#e05d44"
	case doc.Threshold >= 0:
		colour = "#4c1"
	case t >= 900:
		colour = "#4c1"
	case t >= 800:
		colour = "#97ca00"
	case t >= 700:
		colour = "#a4a61d"
	case t >= 600:
		colour = "#dfb317"
	case t >= 500:
		colour = "#fe7d37"
	default:
		colour = "#e05d44"
	}
	const label = "coverage"
	// Verdana 11px averages about 7px per character; textLength makes the
	// renderer fit the text exactly into the box.
	lw, vw := 7*len(label)+10, 7*len(value)+10
	tw := lw + vw
	_, err := fmt.Fprintf(w, `<svg xmlns="http://www.w3.org/2000/svg" width="%[1]d" height="20" role="img" aria-label="%[3]s: %[4]s">
<title>%[3]s: %[4]s</title>
<linearGradient id="s" x2="0" y2="100%%"><stop offset="0" stop-color="#bbb" stop-opacity=".1"/><stop offset="1" stop-opacity=".1"/></linearGradient>
<clipPath id="r"><rect width="%[1]d" height="20" rx="3" fill="#fff"/></clipPath>
<g clip-path="url(#r)"><rect width="%[2]d" height="20" fill="#555"/><rect x="%[2]d" width="%[6]d" height="20" fill="%[5]s"/><rect width="%[1]d" height="20" fill="url(#s)"/></g>
<g fill="#fff" text-anchor="middle" font-family="Verdana,Geneva,DejaVu Sans,sans-serif" font-size="11">
<text x="%[7]d" y="15" fill="#010101" fill-opacity=".3" textLength="%[8]d">%[3]s</text><text x="%[7]d" y="14" textLength="%[8]d">%[3]s</text>
<text x="%[9]d" y="15" fill="#010101" fill-opacity=".3" textLength="%[10]d">%[4]s</text><text x="%[9]d" y="14" textLength="%[10]d">%[4]s</text>
</g></svg>
`, tw, lw, label, html.EscapeString(value), colour, vw, lw/2, lw-10, lw+vw/2, vw-10)
	return err
}
