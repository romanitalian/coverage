package profile_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/romanitalian/coverage/internal/profile"
)

func parse(t *testing.T, s string) *profile.Profile {
	t.Helper()
	p, err := profile.Parse(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParse(t *testing.T) {
	p := parse(t, "mode: count\n\nexample.com/m/a.go:3.14,5.2 2 7\nexample.com/m/a.go:1.1,2.2 1 0\n")
	if p.Mode != profile.ModeCount || len(p.Files) != 1 {
		t.Fatalf("profile = %+v", p)
	}
	b := p.Files[0].Blocks
	if len(b) != 2 || b[0].StartLine != 1 || b[1] != (profile.Block{StartLine: 3, StartCol: 14, EndLine: 5, EndCol: 2, NumStmt: 2, Count: 7}) {
		t.Errorf("blocks = %+v (want sorted)", b)
	}
}

func TestMergeDuplicates(t *testing.T) {
	// go test -coverpkg writes the same block once per test binary.
	set := parse(t, "mode: set\na.go:1.1,2.2 5 0\na.go:1.1,2.2 5 1\na.go:1.1,2.2 5 0\n")
	if b := set.Files[0].Blocks; len(b) != 1 || b[0].Count != 1 || b[0].NumStmt != 5 {
		t.Errorf("set merge = %+v", b)
	}
	cnt := parse(t, "mode: atomic\na.go:1.1,2.2 5 2\na.go:1.1,2.2 5 3\n")
	if b := cnt.Files[0].Blocks; len(b) != 1 || b[0].Count != 5 {
		t.Errorf("count merge = %+v", b)
	}
	if _, err := profile.Parse(strings.NewReader("mode: set\na.go:1.1,2.2 5 0\na.go:1.1,2.2 4 1\n")); err == nil {
		t.Error("inconsistent NumStmt accepted")
	}
}

func TestConcatenatedAndSeveralProfiles(t *testing.T) {
	p := parse(t, "mode: count\na.go:1.1,2.2 1 0\nmode: atomic\na.go:1.1,2.2 1 4\n")
	if p.Files[0].Blocks[0].Count != 4 {
		t.Errorf("concatenated = %+v", p.Files[0].Blocks)
	}
	if _, err := profile.Parse(strings.NewReader("mode: set\na.go:1.1,2.2 1 0\nmode: count\n")); err == nil {
		t.Error("set and count merged")
	}
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.out"), filepath.Join(dir, "b.out")
	writeFile(t, a, []byte("mode: set\nx/a.go:1.1,2.2 2 0\n"), 0o644)
	writeFile(t, b, []byte("mode: set\nx/a.go:1.1,2.2 2 1\nx/b.go:1.1,2.2 1 0\n"), 0o644)
	m, err := profile.ParseFiles(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Files) != 2 || m.Files[0].Blocks[0].Count != 1 {
		t.Errorf("merged = %+v", m.Files)
	}
	if _, err := profile.ParseFiles(filepath.Join(dir, "missing.out")); err == nil {
		t.Error("missing file accepted")
	}
	if _, err := profile.ParseFiles(); err == nil {
		t.Error("no files accepted")
	}
}

func TestWindowsPath(t *testing.T) {
	p := parse(t, `mode: set`+"\n"+`C:\src\m\a.go:1.1,2.2 1 1`+"\n")
	if p.Files[0].Name != `C:\src\m\a.go` {
		t.Errorf("name = %q", p.Files[0].Name)
	}
}

func TestErrors(t *testing.T) {
	for _, in := range []string{
		"",
		"a.go:1.1,2.2 1 1\n",
		"mode: weird\n",
		"mode: set\na.go 1 1\n",
		"mode: set\na.go:1.1,2.2 x 1\n",
		"mode: set\na.go:1.1,2.2 1 -1\n",
		"mode: set\na.go:1.1-2.2 1 1\n",
		"mode: set\n:1.1,2.2 1 1\n",
		"mode: set\na.go:1.1,2.2 1\n",
	} {
		if _, err := profile.Parse(strings.NewReader(in)); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add("mode: set\na.go:1.1,2.2 1 1\n")
	f.Add("mode: count\nx/y.go:10.3,12.9 4 0\nx/y.go:10.3,12.9 4 2\n")
	f.Fuzz(func(t *testing.T, s string) {
		p, err := profile.Parse(strings.NewReader(s))
		if err != nil {
			return
		}
		for _, f := range p.Files {
			for i := 1; i < len(f.Blocks); i++ {
				if f.Blocks[i].Before(f.Blocks[i-1]) {
					t.Fatalf("blocks not sorted in %q", s)
				}
			}
		}
	})
}

// synthetic writes a profile of n lines: n/100 files of 50 blocks, every
// block twice (as with -coverpkg and two test binaries).
func synthetic(n int) string {
	var b strings.Builder
	b.WriteString("mode: set\n")
	for rep := range 2 {
		for i := range n / 2 {
			file := i / 50
			fmt.Fprintf(&b, "github.com/acme/monorepo/svc%d/pkg%d/file%d.go:%d.%d,%d.%d %d %d\n",
				file%40, file%300, file, i%50*10+1, 2, i%50*10+5, 3, 1+i%4, (i+rep)%3)
		}
	}
	return b.String()
}

func BenchmarkParse300k(b *testing.B) {
	data := synthetic(300_000)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := profile.Parse(strings.NewReader(data)); err != nil {
			b.Fatal(err)
		}
	}
}

func writeFile(t *testing.T, name string, data []byte, perm os.FileMode) {
	t.Helper()
	if err := os.WriteFile(name, data, perm); err != nil {
		t.Fatal(err)
	}
}
