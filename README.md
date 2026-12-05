# coverage

[![ci](https://github.com/romanitalian/coverage/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/romanitalian/coverage/actions/workflows/ci.yml)
[![coverage](https://raw.githubusercontent.com/romanitalian/coverage/badges/coverage.svg)](https://github.com/romanitalian/coverage/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/romanitalian/coverage)](https://github.com/romanitalian/coverage/releases)
[![Go Reference](https://pkg.go.dev/badge/github.com/romanitalian/coverage.svg)](https://pkg.go.dev/github.com/romanitalian/coverage/cmd/coverage)
[![Go Report Card](https://goreportcard.com/badge/github.com/romanitalian/coverage)](https://goreportcard.com/report/github.com/romanitalian/coverage)
[![go](https://img.shields.io/github/go-mod/go-version/romanitalian/coverage)](go.mod)
[![license](https://img.shields.io/github/license/romanitalian/coverage)](LICENSE)

Exact, fast reports from Go coverage profiles: per package, file, function
and line, a CI gate, and Cobertura, LCOV, Markdown, HTML or JSON output.
Standard library only; it reads files and runs nothing.

```text
$ go test -coverpkg=./... -coverprofile=coverage.out ./...
$ coverage packages
PACKAGE           STATEMENTS  COVERED  COVERAGE
cmd/coverage             106      101     95.2%
internal/profile         136      130     95.5%
internal/render          280      263     93.9%
internal/report          165      161     97.5%
internal/source           95       87     91.5%
internal/term             10       10    100.0%
-----------------------------------------------
Total                    792      752     94.9%
```

## Why

`go test -cover` prints one number per test binary. With `-coverpkg` those
numbers mislead: for this repository they range from 1.3 % to 68.4 %, while
the real coverage is 94.9 %. `go tool cover -func` merges the profile
correctly, but it only lists functions, needs the `go` command and the module,
and rounds its numbers.

This tool merges the profile the same way as `go tool cover`, then reports it
in the shapes CI and reviewers need.

## Install

```bash
go install github.com/romanitalian/coverage/cmd/coverage@latest
```

Without installing, or as a project tool:

```bash
go run github.com/romanitalian/coverage/cmd/coverage@latest packages   # one-off, e.g. in CI
go get -tool github.com/romanitalian/coverage/cmd/coverage             # Go 1.24+, then: go tool coverage
```

## Reports

| Command | Shows |
|---|---|
| `coverage packages` | statements and coverage per package |
| `coverage files` | per file |
| `coverage functions` | per function and method, like `go tool cover -func`, without running `go` |
| `coverage lines` | lines not fully covered (`12-14, 20, 31 (partial)`) and line totals per file |
| `coverage version` | the version |

## Flags

| Flag | Default | Meaning |
|---|---|---|
| `-profile` | `coverage.out` | profile to read; repeat or comma-separate to merge several (unit + integration) |
| `-module` | from the nearest `go.mod` | module path stripped from names; without one, full paths are shown |
| `-exclude` | | glob on the shown file or package path, repeatable: `cmd/...` (a subtree), `*_mock.go`, `internal/gen/*` |
| `-fail-under` | off | exit 3 when total coverage is below this percentage |
| `-hide-above` | off | hide rows at or above this percentage (and rows without statements), to show what needs work |
| `-format` | `table` | `table`, `json`, `markdown`, `html`, `cobertura`, `lcov`, `badge` (SVG) |
| `-o` | stdout | write to a file |
| `-list`, `-summary` | `true` | `lines` only: the list of lines, the per-file table |

Exit codes: `0` ok, `1` error, `2` usage, `3` coverage below `-fail-under`.
Warnings (an exclude that matched nothing, sources not found) go to stderr and
reports to stdout, so `-format json | jq` is safe.

## How the numbers are computed

- **Statements, as Go counts them.** Coverage is covered statements divided
  by all statements, using the `NumStmt` of each block, as `go test -cover`
  does. Every report and the gate use this one total.
- **Repeated blocks are merged.** `go test -coverpkg=./... ./...` writes each
  block once per test binary. Repeats of the same range become one block: in
  `set` mode it counts as run if any copy ran; in `count` and `atomic` mode the
  counts are added. Several `-profile` files, or profiles concatenated into one
  file, merge the same way. Mixing `set` with `count` is an error.
- **Functions** come from the source (`go/parser`): a block belongs to the
  function whose extent it overlaps, as in `go tool cover -func`. Statements
  outside any function declaration (package-level function literals) form a
  `(package level)` row, so the rows add up to the total. `go tool cover -func`
  leaves those statements out of its total, so its total can differ slightly.
  A function without statements shows `-`, not 0 %.
- **Lines.** A line counts when a statement starts on it, so comments, blank
  lines and closing braces do not. A line where some statements ran and some
  did not, such as `if err != nil { return err }` when no error happened, is
  *partial*. Without the source files (another checkout, a profile from
  elsewhere), lines fall back to block ranges and a warning says so.
- **Percentages are rounded down** to one decimal, so a failing 79.96 % never
  shows as 80.0 %. The gate compares the exact ratio.
- **An empty measurement fails the gate.** When the profile is empty or
  everything is excluded, `-fail-under` exits 1 instead of passing on nothing.

The test suite runs `go test -coverpkg` on a fixture module and checks every
total and function against `go tool cover`.

## Use in CI

GitHub Actions, with a table in the job summary and a gate:

```yaml
- run: go test -coverpkg=./... -coverprofile=coverage.out ./...
- run: go run github.com/romanitalian/coverage/cmd/coverage@latest packages -format markdown >> "$GITHUB_STEP_SUMMARY"
- run: go run github.com/romanitalian/coverage/cmd/coverage@latest packages -fail-under 80
```

GitLab, with coverage in merge requests (Cobertura) and the total taken from
the job log:

```yaml
test:
  script:
    - go test -coverpkg=./... -coverprofile=coverage.out ./...
    - go run github.com/romanitalian/coverage/cmd/coverage@latest files -format cobertura -o coverage.xml
    - go run github.com/romanitalian/coverage/cmd/coverage@latest packages -fail-under 80
  coverage: '/^Total\s+\d+\s+\d+\s+(\d+\.\d+)%/'
  artifacts:
    reports:
      coverage_report:
        coverage_format: cobertura
        path: coverage.xml
```

A coverage badge without an external service: `-format badge` writes a
shields-style SVG (green at or above `-fail-under`, red below; otherwise a
red-to-green scale). Commit it to a branch from CI and link it from the README;
this repository does exactly that (see `.github/workflows/ci.yml`, job
`badge`):

```bash
coverage packages -format badge -o coverage.svg
```

Codecov, Coveralls and editor gutters read `-format lcov`. Cobertura and LCOV
are line based; a partial line is reported as one of two branches taken. File
paths are relative to the directory the tool runs in, normally the repository
root.

## Effect on your project

- Reads the profiles, the nearest `go.mod` and the source files the profile
  names. Writes stdout, or the `-o` file. Nothing else.
- No network and no `go` subprocess. Environment: `NO_COLOR`, `FORCE_COLOR`,
  `CLICOLOR_FORCE`, `TERM`, and `SOURCE_DATE_EPOCH` for the Cobertura
  timestamp.
- Nothing to add to `go.mod`, unless you choose `go get -tool`.
- Output is sorted the same way on every run; colours only on a terminal.
- macOS, Linux and Windows.

## Performance

A synthetic monorepo profile of 300,000 lines (6,000 files, every block twice,
as with `-coverpkg`), on an Apple M4 Pro:

| | Time | Memory |
|---|---|---|
| parse and merge (`make bench`) | 28 ms | 37 MB allocated, 30k allocations |
| `coverage packages`, whole process | 0.04 s | 30 MB max RSS |
| `coverage lines`, whole process | 0.10 s | 65 MB max RSS |

The parser reads bytes in one pass without per-line allocations, and output is
buffered.

## Development

```bash
make            # list targets
make check      # lint, vulnerabilities, race tests, coverage gate (what CI runs)
make bench      # parser benchmark
make fuzz       # fuzz the parser
```

## License

[MIT](LICENSE)
