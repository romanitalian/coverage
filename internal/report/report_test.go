package report_test

import (
	"bufio"
	"bytes"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/romanitalian/coverage/internal/profile"
	"github.com/romanitalian/coverage/internal/report"
)

// fixtureProfile copies testdata/fixture to a temp dir, runs its tests with
// -coverpkg=./... (two test binaries, so every block appears twice) and
// leaves the working directory there. It needs the go command.
func fixtureProfile(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go command not available")
	}
	src, err := filepath.Abs("testdata/fixture")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	cmd := exec.Command("go", "test", "-coverpkg=./...", "-coverprofile=c.out", "./...")
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local", "GOFLAGS=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go test: %v\n%s", err, out)
	}
	return filepath.Join(dir, "c.out")
}

type goFunc struct {
	file string
	line int
	pct  float64
}

// goToolCover runs `go tool cover -func`, the reference.
func goToolCover(t *testing.T, prof string) (funcs []goFunc, total float64) {
	t.Helper()
	out, err := exec.Command("go", "tool", "cover", "-func="+prof).Output()
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`^(\S+?):(\d+):\s+\S+\s+([\d.]+)%$`)
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "total:") {
			f := strings.Fields(line)
			total, _ = strconv.ParseFloat(strings.TrimSuffix(f[len(f)-1], "%"), 64)
			continue
		}
		m := re.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("unexpected go tool cover line %q", line)
		}
		n, _ := strconv.Atoi(m[2])
		p, _ := strconv.ParseFloat(m[3], 64)
		funcs = append(funcs, goFunc{strings.TrimPrefix(m[1], "example.com/fixture/"), n, p})
	}
	return funcs, total
}

func load(t *testing.T, prof string, opt report.Options) *report.Data {
	t.Helper()
	p, err := profile.ParseFiles(prof)
	if err != nil {
		t.Fatal(err)
	}
	if opt.Dir == "" {
		opt.Dir = "."
	}
	d, err := report.Load(p, opt)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestMatchesGoToolCover(t *testing.T) {
	prof := fixtureProfile(t)
	raw, _ := os.ReadFile(prof)
	if lines := bytes.Count(raw, []byte("\n")) - 1; lines < 25 {
		t.Fatalf("fixture profile has %d blocks; -coverpkg duplicates are missing", lines)
	}
	want, wantTotal := goToolCover(t, prof)
	d := load(t, prof, report.Options{})

	got := map[[2]string]report.Row{}
	var pkgLevel report.Counts
	var sum report.Counts
	for _, r := range d.Functions() {
		sum.Statements += r.Statements
		sum.Covered += r.Covered
		if r.Name == "(package level)" {
			pkgLevel = r.Counts
			continue
		}
		got[[2]string{r.File, strconv.Itoa(r.Line)}] = r
	}
	if sum != d.Total {
		t.Errorf("function rows add up to %+v, total is %+v", sum, d.Total)
	}
	for _, w := range want {
		r, ok := got[[2]string{w.file, strconv.Itoa(w.line)}]
		if !ok {
			t.Errorf("no row for %s:%d", w.file, w.line)
			continue
		}
		if r.Statements == 0 {
			continue // go tool cover prints 0.0% for empty functions; we print "-"
		}
		exact := float64(r.Covered) * 100 / float64(r.Statements)
		if math.Abs(exact-w.pct) > 0.05+1e-9 {
			t.Errorf("%s:%d %s: %.2f%%, go tool cover %.1f%%", w.file, w.line, r.Name, exact, w.pct)
		}
	}
	// go tool cover -func leaves package-level literals out of its total.
	inFuncs := report.Counts{Statements: d.Total.Statements - pkgLevel.Statements, Covered: d.Total.Covered - pkgLevel.Covered}
	if exact := float64(inFuncs.Covered) * 100 / float64(inFuncs.Statements); math.Abs(exact-wantTotal) > 0.05+1e-9 {
		t.Errorf("total in functions %.2f%%, go tool cover %.1f%%", exact, wantTotal)
	}
	if pkgLevel.Statements != 1 || pkgLevel.Covered != 1 {
		t.Errorf("package-level literal row = %+v", pkgLevel)
	}
	if d.Total != (report.Counts{Statements: 16, Covered: 10}) {
		t.Errorf("total = %+v, want 10 of 16 statements", d.Total)
	}
}

func TestLinesFromSource(t *testing.T) {
	d := load(t, fixtureProfile(t), report.Options{})
	var calc *report.File
	for _, f := range d.Files {
		if f.Display == "calc/calc.go" {
			calc = f
		}
	}
	if calc == nil || !calc.Exact() {
		t.Fatal("calc/calc.go not found or source not read")
	}
	state := map[int]report.LineState{}
	for _, l := range calc.Lines() {
		state[l.N] = l.State
	}
	checks := []struct {
		line int
		want report.LineState
		why  string
	}{
		{18, report.Partial, "one-line if whose body never ran"},
		{19, 0, "comment"},
		{21, 0, "closing brace"},
		{20, report.Covered, "return after the if"},
		{28, report.Uncovered, "case never taken"},
		{36, report.Uncovered, "unused function body"},
		{15, 0, "empty function"},
	}
	for _, c := range checks {
		if state[c.line] != c.want {
			t.Errorf("line %d (%s): state %d, want %d", c.line, c.why, state[c.line], c.want)
		}
	}
	rows := d.LineRows()
	for _, r := range rows {
		if r.Name == "calc/calc.go" {
			if got := strings.TrimSpace(rangesString(r.Ranges)); got != "18p 28 36-38" {
				t.Errorf("ranges = %q", got)
			}
		}
	}
}

func rangesString(rs []report.Range) string {
	var b strings.Builder
	for _, r := range rs {
		b.WriteString(strconv.Itoa(r.From))
		if r.To != r.From {
			b.WriteString("-" + strconv.Itoa(r.To))
		}
		if r.Partial {
			b.WriteString("p")
		}
		b.WriteString(" ")
	}
	return b.String()
}

func TestWithoutSources(t *testing.T) {
	// A profile whose files are not on disk: line data comes from block
	// ranges, a block ending at column 1 does not claim that line, and the
	// numbers are unchanged.
	dir := t.TempDir()
	t.Chdir(dir)
	prof := filepath.Join(dir, "c.out")
	writeFile(t, prof, []byte("mode: set\n"+
		"example.com/x/a.go:3.10,5.1 2 1\n"+
		"example.com/x/a.go:5.1,7.2 1 0\n"), 0o644)
	d := load(t, prof, report.Options{Module: "example.com/x"})
	if len(d.Warnings) == 0 || !strings.Contains(d.Warnings[0], "not found") {
		t.Errorf("warnings = %v", d.Warnings)
	}
	f := d.Files[0]
	if f.Exact() || f.Display != "a.go" || f.Package != "." {
		t.Fatalf("file = %+v", f)
	}
	var got []string
	for _, l := range f.Lines() {
		got = append(got, strconv.Itoa(l.N)+":"+strconv.Itoa(int(l.State)))
	}
	if strings.Join(got, " ") != "3:1 4:1 5:3 6:3 7:3" {
		t.Errorf("lines = %v", got)
	}
	if fr := d.Functions(); len(fr) != 1 || fr[0].Name != "(source not found)" || fr[0].Counts != d.Total {
		t.Errorf("functions = %+v", fr)
	}
}

func TestExcludes(t *testing.T) {
	d := load(t, fixtureProfile(t), report.Options{Excludes: []string{"app/...", "nope/..."}})
	for _, f := range d.Files {
		if strings.HasPrefix(f.Display, "app/") {
			t.Errorf("%s not excluded", f.Display)
		}
	}
	if len(d.Warnings) != 1 || !strings.Contains(d.Warnings[0], `"nope/..."`) {
		t.Errorf("warnings = %v", d.Warnings)
	}
	// A glob on the file name.
	d = load(t, filepath.Join(".", "c.out"), report.Options{Excludes: []string{"calc/*.go"}})
	if len(d.Files) != 1 || d.Files[0].Display != "app/app.go" {
		t.Errorf("files = %v", d.Files)
	}
	// Prefixes do not leak: "cal" must not drop "calc".
	d = load(t, "c.out", report.Options{Excludes: []string{"cal/..."}})
	if len(d.Files) != 2 {
		t.Errorf("cal/... dropped files: %d left", len(d.Files))
	}
	p, _ := profile.ParseFiles("c.out")
	if _, err := report.Load(p, report.Options{Dir: ".", Excludes: []string{"[bad"}}); err == nil {
		t.Error("bad glob accepted")
	}
}

func TestPackagesAndFiles(t *testing.T) {
	d := load(t, fixtureProfile(t), report.Options{})
	pk := d.Packages()
	if len(pk) != 2 || pk[0].Name != "app" || pk[1].Name != "calc" {
		t.Fatalf("packages = %+v", pk)
	}
	if pk[0].Counts != (report.Counts{Statements: 2, Covered: 1}) {
		t.Errorf("app = %+v", pk[0].Counts)
	}
	if fr := d.FileRows(); len(fr) != 2 || fr[1].Name != "calc/calc.go" {
		t.Errorf("files = %+v", fr)
	}
}

func TestPercentages(t *testing.T) {
	cases := []struct {
		c    report.Counts
		want string
	}{
		{report.Counts{Statements: 10000, Covered: 7996}, "79.9%"}, // never rounded up to 80.0
		{report.Counts{Statements: 3, Covered: 2}, "66.6%"},
		{report.Counts{Statements: 1, Covered: 1}, "100.0%"},
		{report.Counts{}, "-"},
	}
	for _, c := range cases {
		if got := report.FormatPct(c.c.Tenths()); got != c.want {
			t.Errorf("%+v: %s, want %s", c.c, got, c.want)
		}
	}
	c := report.Counts{Statements: 10000, Covered: 7996}
	if !c.Below(80) || c.Below(79.96) {
		t.Error("Below must use the exact ratio")
	}
}

func writeFile(t *testing.T, name string, data []byte, perm os.FileMode) {
	t.Helper()
	if err := os.WriteFile(name, data, perm); err != nil {
		t.Fatal(err)
	}
}
