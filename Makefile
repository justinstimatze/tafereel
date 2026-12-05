.PHONY: check test vet fmt big build dist mcpb vuln

check: fmt vet test

fmt:
	@test -z "$$(gofmt -l .)" || { echo "gofmt needed:"; gofmt -l .; exit 1; }

vet:
	go vet ./...

test:
	go test ./... -count=1
	cd connector && go vet ./... && go test ./... -count=1
	cd bench/tokencount && go vet ./... && go test ./... -count=1

# Known vulnerabilities in code tafereel and the connector actually call.
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.10.0
vuln:
	go run $(GOVULNCHECK) ./...
	cd connector && go run $(GOVULNCHECK) ./...

# The 10,000-event incremental-read measurement.
big:
	TAFEREEL_BIG=1 go test ./internal/kernel/ -run Cost10k -count=1 -v -timeout 1200s

VERSION := $(shell git describe --tags --always --dirty)
LDFLAGS := -X main.buildVersion=$(VERSION)

build:
	go build -ldflags "$(LDFLAGS)" -o bin/tafereel ./cmd/tafereel

# Static release binaries, one tarball per platform, with checksums (GNU tar).
# The same commit gives the same bytes: a tree with uncommitted changes is
# refused, and each tarball's order, times and owners are fixed.
PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64
dist:
	@case "$(VERSION)" in *-dirty) echo "dist: commit or drop the changes first ($(VERSION))"; exit 1;; esac
	rm -rf dist
	mkdir -p dist/.bin
	set -e; when=$$(git log -1 --format=%ct); for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; n=tafereel_$(VERSION)_$${os}_$${arch}; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -buildvcs=false -ldflags "-s -w $(LDFLAGS)" -o dist/.bin/tafereel ./cmd/tafereel; \
		tar -c --sort=name --mtime=@$$when --owner=0 --group=0 --numeric-owner \
			--transform "s,^\(dist/.bin/\)\?,$$n/," dist/.bin/tafereel LICENSE README.md | gzip -n > dist/$$n.tar.gz; \
	done
	rm -rf dist/.bin
	cd dist && sha256sum *.tar.gz > checksums.txt

# Per-verb token counts on a 500-task fixture. Needs ANTHROPIC_API_KEY in
# $(TAFEREEL_ENV), mode 600; see .env.example.
TAFEREEL_ENV ?= $(HOME)/.config/tafereel/.env
TOKDIR ?= $(HOME)/.cache/tafereel-bench/tok500
tokens:
	go run ./bench render -n 500 -out $(TOKDIR)
	set -a; . $(TAFEREEL_ENV); set +a; cd bench/tokencount && go run . -dir $(TOKDIR)

# One MCP Bundle per platform for Claude Desktop (deploy/mcpb).
mcpb:
	deploy/mcpb/build.sh
