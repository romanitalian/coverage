// Package profile reads Go coverage profiles, the files written by
// `go test -coverprofile`, and merges repeated blocks the way `go tool cover`
// does.
//
// A profile is a "mode:" line followed by one line per basic block:
//
//	example.com/mod/pkg/file.go:12.34,15.2 3 1
//	                            ^start ^end ^statements ^count
//
// The same block appears several times when the profile comes from several
// test binaries (go test -coverpkg=./... ./...) or from several profiles
// concatenated or passed together. Such repeats are merged into one block, so
// statements are never counted twice.
package profile

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

// Mode is the counting mode of a profile.
type Mode string

// The modes written by `go test -covermode`.
const (
	ModeSet    Mode = "set"
	ModeCount  Mode = "count"
	ModeAtomic Mode = "atomic"
)

// Block is one basic block of a source file. Lines and columns are 1-based;
// the end position is exclusive in the column.
type Block struct {
	StartLine, StartCol int
	EndLine, EndCol     int
	NumStmt             int
	Count               int64
}

// Before reports whether b starts before o (by start, then end position).
func (b Block) Before(o Block) bool {
	if b.StartLine != o.StartLine {
		return b.StartLine < o.StartLine
	}
	if b.StartCol != o.StartCol {
		return b.StartCol < o.StartCol
	}
	if b.EndLine != o.EndLine {
		return b.EndLine < o.EndLine
	}
	return b.EndCol < o.EndCol
}

func (b Block) sameRange(o Block) bool {
	return b.StartLine == o.StartLine && b.StartCol == o.StartCol &&
		b.EndLine == o.EndLine && b.EndCol == o.EndCol
}

// File holds the merged blocks of one source file, sorted by position.
type File struct {
	// Name is the file as the profile names it: an import path plus the file
	// name ("example.com/mod/pkg/a.go"), or an absolute path for files outside
	// a module.
	Name   string
	Blocks []Block
}

// Profile is a parsed, merged coverage profile.
type Profile struct {
	Mode  Mode
	Files []*File // sorted by Name
}

// ParseFiles reads and merges the profiles at paths.
func ParseFiles(paths ...string) (*Profile, error) {
	if len(paths) == 0 {
		return nil, errors.New("no profile given")
	}
	b := newBuilder()
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		err = b.read(f, p)
		_ = f.Close()
		if err != nil {
			return nil, err
		}
	}
	return b.build()
}

// Parse reads one profile. Several profiles concatenated into one stream are
// accepted as long as their modes agree.
func Parse(r io.Reader) (*Profile, error) {
	b := newBuilder()
	if err := b.read(r, "profile"); err != nil {
		return nil, err
	}
	return b.build()
}

type builder struct {
	mode  Mode
	files map[string]*File
}

func newBuilder() *builder { return &builder{files: map[string]*File{}} }

func (b *builder) read(r io.Reader, name string) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	sawMode := false
	for n := 1; sc.Scan(); n++ {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if rest, ok := bytes.CutPrefix(line, []byte("mode:")); ok {
			if err := b.setMode(Mode(strings.TrimSpace(string(rest)))); err != nil {
				return fmt.Errorf("%s:%d: %w", name, n, err)
			}
			sawMode = true
			continue
		}
		if !sawMode {
			return fmt.Errorf("%s:%d: expected a \"mode:\" line first; is this a coverage profile?", name, n)
		}
		file, blk, err := parseBlock(line)
		if err != nil {
			return fmt.Errorf("%s:%d: %w", name, n, err)
		}
		f := b.files[string(file)] // no allocation for the lookup
		if f == nil {
			f = &File{Name: string(file)}
			b.files[f.Name] = f
		}
		f.Blocks = append(f.Blocks, blk)
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if !sawMode {
		return fmt.Errorf("%s: empty profile (no \"mode:\" line)", name)
	}
	return nil
}

func (b *builder) setMode(m Mode) error {
	switch m {
	case ModeSet, ModeCount, ModeAtomic:
	default:
		return fmt.Errorf("unknown mode %q", m)
	}
	// count and atomic both carry execution counts and merge the same way.
	norm := func(m Mode) Mode {
		if m == ModeAtomic {
			return ModeCount
		}
		return m
	}
	if b.mode != "" && norm(b.mode) != norm(m) {
		return fmt.Errorf("cannot merge mode %q with mode %q: run the tests with one -covermode", m, b.mode)
	}
	if b.mode == "" {
		b.mode = m
	}
	return nil
}

func (b *builder) build() (*Profile, error) {
	p := &Profile{Mode: b.mode, Files: make([]*File, 0, len(b.files))}
	for _, f := range b.files {
		if err := merge(f, b.mode); err != nil {
			return nil, err
		}
		p.Files = append(p.Files, f)
	}
	slices.SortFunc(p.Files, func(a, b *File) int { return strings.Compare(a.Name, b.Name) })
	return p, nil
}

// merge sorts the blocks of f and folds repeats of the same range into one.
func merge(f *File, mode Mode) error {
	slices.SortFunc(f.Blocks, func(a, b Block) int {
		switch {
		case a.Before(b):
			return -1
		case b.Before(a):
			return 1
		}
		return 0
	})
	out := f.Blocks[:0]
	for _, blk := range f.Blocks {
		if n := len(out); n > 0 && out[n-1].sameRange(blk) {
			last := &out[n-1]
			if last.NumStmt != blk.NumStmt {
				return fmt.Errorf("%s:%d.%d,%d.%d: the same block has %d and %d statements; the profiles come from different sources",
					f.Name, blk.StartLine, blk.StartCol, blk.EndLine, blk.EndCol, last.NumStmt, blk.NumStmt)
			}
			if mode == ModeSet {
				last.Count = max(last.Count, blk.Count)
			} else {
				last.Count += blk.Count
			}
			continue
		}
		out = append(out, blk)
	}
	f.Blocks = out
	return nil
}

// parseBlock splits "file:l.c,l.c stmts count" from the right, so file names
// may contain ':' (Windows drive letters).
func parseBlock(line []byte) ([]byte, Block, error) {
	var blk Block
	sp := bytes.LastIndexByte(line, ' ')
	if sp < 0 {
		return nil, blk, fmt.Errorf("malformed block line %q", line)
	}
	count, ok := atoi(line[sp+1:])
	if !ok {
		return nil, blk, fmt.Errorf("bad count in %q", line)
	}
	line = line[:sp]
	sp = bytes.LastIndexByte(line, ' ')
	if sp < 0 {
		return nil, blk, fmt.Errorf("malformed block line %q", line)
	}
	stmts, ok := atoi(line[sp+1:])
	if !ok {
		return nil, blk, fmt.Errorf("bad statement count in %q", line)
	}
	line = line[:sp]
	colon := bytes.LastIndexByte(line, ':')
	if colon <= 0 {
		return nil, blk, fmt.Errorf("missing file name in %q", line)
	}
	file, rng := line[:colon], line[colon+1:]
	nums, ok := parseRange(rng)
	if !ok {
		return nil, blk, fmt.Errorf("bad range %q", rng)
	}
	blk = Block{
		StartLine: int(nums[0]), StartCol: int(nums[1]),
		EndLine: int(nums[2]), EndCol: int(nums[3]),
		NumStmt: int(stmts), Count: count,
	}
	return file, blk, nil
}

// parseRange reads "l.c,l.c".
func parseRange(b []byte) ([4]int64, bool) {
	var out [4]int64
	seps := [3]byte{'.', ',', '.'}
	for i := range 4 {
		end := len(b)
		if i < 3 {
			end = bytes.IndexByte(b, seps[i])
			if end < 0 {
				return out, false
			}
		}
		v, ok := atoi(b[:end])
		if !ok {
			return out, false
		}
		out[i] = v
		if i < 3 {
			b = b[end+1:]
		}
	}
	return out, true
}

// atoi parses a non-negative decimal number without allocating.
func atoi(b []byte) (int64, bool) {
	if len(b) == 0 || len(b) > 18 {
		return 0, false
	}
	var n int64
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int64(c-'0')
	}
	return n, true
}
