# coverage: exact reports from Go coverage profiles.
#
#   make          list targets
#   make check    what CI runs: format, lint, vulnerabilities, tests, coverage gate
#
# Works with GNU Make 3.81+ on macOS, Linux and Windows (WSL or Git Bash).

GOLANGCI_LINT_VERSION ?= v2.15.0
GOVULNCHECK_VERSION   ?= v1.10.0
COVER_MIN             ?= 85
FUZZTIME              ?= 20s

GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
GOVULNCHECK   := go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

.DEFAULT_GOAL := help
.PHONY: help build test cover cover-gate bench fuzz fmt lint vuln check

help: ## Show this list
	@awk 'BEGIN {FS = ":.*## "} /^[a-z-]+:.*## / {printf "  %-12s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build bin/coverage
	go build -o bin/coverage ./cmd/coverage

test: ## Tests with the race detector
	go test -race -count=1 ./...

cover: ## Tests with a coverage profile, reported by this tool
	go test -count=1 -coverpkg=./... -coverprofile=coverage.out ./...
	go run ./cmd/coverage packages

cover-gate: cover ## Fail when this repository's coverage is below COVER_MIN
	go run ./cmd/coverage files -hide-above 100 -fail-under $(COVER_MIN)

bench: ## Parser benchmark on a 300k-line profile
	go test -run '^$$' -bench . -benchmem ./internal/profile

fuzz: ## Fuzz the profile parser for FUZZTIME
	go test -run '^$$' -fuzz '^FuzzParse$$' -fuzztime $(FUZZTIME) ./internal/profile

fmt: ## Format the code
	$(GOLANGCI_LINT) fmt ./...

lint: ## golangci-lint
	$(GOLANGCI_LINT) run ./...

vuln: ## Known vulnerabilities in dependencies and the Go toolchain
	$(GOVULNCHECK) ./...

check: lint vuln test cover-gate ## Everything CI runs
