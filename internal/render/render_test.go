package render_test

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/romanitalian/coverage/internal/profile"
	"github.com/romanitalian/coverage/internal/render"
	"github.com/romanitalian/coverage/internal/report"
)

const src = `package p

func A(x int) int {
	if x > 0 { return 1 }
	return 0
}

func B() {
	println("never")
}
`

// data builds a module with one file and a matching profile: A ran with
// x <= 0 only, B never ran. Executable lines are 4 (partial), 5 and 9; the
// "func" lines hold no statement.
func data(t *testing.T) (*report.Data, string) {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), []byte("module example.com/m\n"), 0o644)
	mkdirAll(t, filepath.Join(dir, "p"), 0o755)
	writeFile(t, filepath.Join(dir, "p", "p.go"), []byte(src), 0o644)
	prof := "mode: set\n" +
		"example.com/m/p/p.go:3.19,4.11 1 1\n" +
		"example.com/m/p/p.go:4.11,4.22 1 0\n" +
		"example.com/m/p/p.go:5.2,5.10 1 1\n" +
		"example.com/m/p/p.go:8.10,10.2 1 0\n"
	p, err := profile.Parse(strings.NewReader(prof))
	if err != nil {
		t.Fatal(err)
	}
	d, err := report.Load(p, report.Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	return d, dir
}

func write(t *testing.T, format string, doc render.Doc, opt render.Options) string {
	t.Helper()
	var b bytes.Buffer
	if err := render.Write(&b, format, doc, opt); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func doc(d *report.Data, k render.Kind) render.Doc {
	dc := render.Doc{Kind: k, Total: d.Total, List: true, Summary: true, Threshold: -1}
	switch k {
	case render.Packages:
		dc.Rows = d.Packages()
	case render.Files:
		dc.Rows = d.FileRows()
	case render.Functions:
		dc.Rows = d.Functions()
	case render.Lines:
		dc.Rows = d.LineRows()
	}
	return dc
}

func TestTable(t *testing.T) {
	d, _ := data(t)
	out := write(t, "table", doc(d, render.Packages), render.Options{})
	if !strings.Contains(out, "PACKAGE") || !strings.Contains(out, "Total") || !strings.Contains(out, "50.0%") {
		t.Errorf("table:\n%s", out)
	}
	if strings.Contains(out, "\033[") {
		t.Error("colour without Colour")
	}
	if col := write(t, "table", doc(d, render.Packages), render.Options{Colour: true}); !strings.Contains(col, "\033[33m") {
		t.Errorf("no colour:\n%s", col)
	}
	lines := write(t, "table", doc(d, render.Lines), render.Options{})
	if !strings.Contains(lines, "p/p.go  4 (partial), 9") {
		t.Errorf("lines:\n%s", lines)
	}
	fn := write(t, "table", doc(d, render.Functions), render.Options{})
	if !strings.Contains(fn, "p/p.go:3") || !strings.Contains(fn, "p/p.go:8") {
		t.Errorf("functions:\n%s", fn)
	}
}

func TestJSON(t *testing.T) {
	d, _ := data(t)
	var out struct {
		Report string
		Total  struct {
			Statements, Covered int
			Percent             *float64
		}
		Rows []struct {
			Name      string
			Uncovered *[]struct {
				From, To int
				Partial  bool
			}
		}
	}
	if err := json.Unmarshal([]byte(write(t, "json", doc(d, render.Lines), render.Options{})), &out); err != nil {
		t.Fatal(err)
	}
	if out.Report != "lines" || out.Total.Statements != 4 || *out.Total.Percent != 50 || out.Rows[0].Uncovered == nil {
		t.Errorf("json = %+v", out)
	}
	if u := *out.Rows[0].Uncovered; len(u) != 2 || !u[0].Partial || u[1].From != 9 {
		t.Errorf("uncovered = %+v", u)
	}
}

func TestMarkdownAndHTML(t *testing.T) {
	d, _ := data(t)
	dc := doc(d, render.Files)
	dc.Threshold = 80
	md := write(t, "markdown", dc, render.Options{})
	for _, want := range []string{"### Coverage 🔴 50.0%", "is below the minimum of 80%", "| `p/p.go` |", "| **Total** |"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "style=") {
		t.Error("markdown has inline styles")
	}
	h := write(t, "html", doc(d, render.Lines), render.Options{})
	if !strings.HasPrefix(h, "<!doctype html>") || !strings.Contains(h, "4 (partial), 9") {
		t.Errorf("html:\n%s", h)
	}
}

func TestCobertura(t *testing.T) {
	d, dir := data(t)
	out := write(t, "cobertura", render.Doc{}, render.Options{Data: d, Cwd: dir, Version: "v1", Now: time.Unix(1700000000, 0)})
	var cov struct {
		LinesValid   int `xml:"lines-valid,attr"`
		LinesCovered int `xml:"lines-covered,attr"`
		Timestamp    int `xml:"timestamp,attr"`
		Packages     []struct {
			Classes []struct {
				Filename string `xml:"filename,attr"`
				Lines    []struct {
					Number int    `xml:"number,attr"`
					Hits   int    `xml:"hits,attr"`
					Branch string `xml:"branch,attr"`
				} `xml:"lines>line"`
			} `xml:"classes>class"`
		} `xml:"packages>package"`
	}
	if err := xml.Unmarshal([]byte(out), &cov); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	c := cov.Packages[0].Classes[0]
	if c.Filename != "p/p.go" || cov.LinesValid != 3 || cov.LinesCovered != 2 || cov.Timestamp != 1700000000 {
		t.Errorf("cobertura = %+v", cov)
	}
	if c.Lines[0].Number != 4 || c.Lines[0].Branch != "true" || c.Lines[2].Number != 9 || c.Lines[2].Hits != 0 {
		t.Errorf("lines = %+v", c.Lines)
	}
}

func TestLCOV(t *testing.T) {
	d, dir := data(t)
	out := write(t, "lcov", render.Doc{}, render.Options{Data: d, Cwd: dir})
	for _, want := range []string{"SF:p/p.go\n", "FN:3,A\n", "FNDA:0,B\n", "FNF:2\nFNH:1\n", "BRDA:4,0,0,1\nBRDA:4,0,1,0\n", "DA:9,0\n", "LF:3\nLH:2\n", "end_of_record\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("lcov lacks %q:\n%s", want, out)
		}
	}
}

func TestUnknownFormat(t *testing.T) {
	d, _ := data(t)
	if err := render.Write(&bytes.Buffer{}, "yaml", doc(d, render.Files), render.Options{}); err == nil {
		t.Error("unknown format accepted")
	}
	if err := render.Write(&bytes.Buffer{}, "lcov", render.Doc{}, render.Options{}); err == nil {
		t.Error("lcov without data accepted")
	}
}

func writeFile(t *testing.T, name string, data []byte, perm os.FileMode) {
	t.Helper()
	if err := os.WriteFile(name, data, perm); err != nil {
		t.Fatal(err)
	}
}

func mkdirAll(t *testing.T, name string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(name, perm); err != nil {
		t.Fatal(err)
	}
}

func TestBadge(t *testing.T) {
	d, _ := data(t)
	dc := doc(d, render.Packages)
	svg := write(t, "badge", dc, render.Options{})
	if err := xml.Unmarshal([]byte(svg), new(struct{})); err != nil {
		t.Fatalf("badge is not XML: %v\n%s", err, svg)
	}
	for _, want := range []string{"coverage: 50.0%", `fill="#fe7d37"`} {
		if !strings.Contains(svg, want) {
			t.Errorf("badge lacks %q:\n%s", want, svg)
		}
	}
	dc.Threshold = 40
	if svg := write(t, "badge", dc, render.Options{}); !strings.Contains(svg, `fill="#4c1"`) {
		t.Errorf("above the threshold must be green:\n%s", svg)
	}
	dc.Threshold = 60
	if svg := write(t, "badge", dc, render.Options{}); !strings.Contains(svg, `fill="#e05d44"`) {
		t.Errorf("below the threshold must be red:\n%s", svg)
	}
	dc.Total, dc.Threshold = report.Counts{}, -1
	if svg := write(t, "badge", dc, render.Options{}); !strings.Contains(svg, "coverage: -") {
		t.Errorf("empty badge:\n%s", svg)
	}
}
