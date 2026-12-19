# SR Code — build helpers.
#
.PHONY: build frontend test vet check install run clean dist icons lark test-lark help

OUTPUT  := srcode
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GO_ENV  := CGO_ENABLED=0
GO_LD   := -ldflags="-s -w -X main.Version=$(VERSION)"
GO_TAGS := -trimpath
PNPM ?= pnpm

# Default target: build a stripped, statically-linked binary in the repo root.
build: frontend
	$(GO_ENV) go build $(GO_TAGS) $(GO_LD) -o $(OUTPUT) ./cmd/srcode

frontend:
	$(PNPM) --dir frontend install --frozen-lockfile
	$(PNPM) --dir frontend build

# Run the full test suite.
test:
	go test ./...

# Run `go vet` across all packages.
vet:
	go vet ./...

# Lint + test — what to run before committing.
check: vet test

# Install into $GOBIN (typically ~/go/bin) so `srcode` is on PATH everywhere.
install: frontend
	$(GO_ENV) go install $(GO_TAGS) $(GO_LD) ./cmd/srcode

# Build then start the server with safe defaults (loopback only).
run: build
	./$(OUTPUT) serve

# Build the Lark IM plugin (separate module: its SDK deps stay out of the server's go.mod).
lark:
	cd plugins/lark && $(GO_ENV) go build $(GO_TAGS) $(GO_LD) -o ../../srcode-lark .

# Test the Lark plugin module.
test-lark:
	cd plugins/lark && go test ./... && go vet ./...

# Regenerate web and Android icons with the system SVG renderer (gdk-pixbuf-thumbnailer).
icons:
	node internal/web/icons-src/gen-icons.mjs

# Remove build artifacts.
clean:
	rm -rf $(OUTPUT) srcode-lark dist internal/web/static/components

# Cross-compile release binaries for common targets into dist/.
# Each binary is statically linked (CGO off) and has debug info stripped.
dist: clean
	$(MAKE) frontend
	mkdir -p dist
	GOOS=linux  GOARCH=amd64 $(GO_ENV) go build $(GO_TAGS) $(GO_LD) -o dist/$(OUTPUT)-linux-amd64  ./cmd/srcode
	GOOS=linux  GOARCH=arm64 $(GO_ENV) go build $(GO_TAGS) $(GO_LD) -o dist/$(OUTPUT)-linux-arm64  ./cmd/srcode
	GOOS=darwin GOARCH=amd64 $(GO_ENV) go build $(GO_TAGS) $(GO_LD) -o dist/$(OUTPUT)-darwin-amd64 ./cmd/srcode
	GOOS=darwin GOARCH=arm64 $(GO_ENV) go build $(GO_TAGS) $(GO_LD) -o dist/$(OUTPUT)-darwin-arm64 ./cmd/srcode
	@echo
	@echo "built:" && ls -lh dist/

help:
	@echo "Common targets:"
	@echo "  build    compile ./$(OUTPUT) (default)"
	@echo "  frontend  build Vue and TDesign assets"
	@echo "  test     go test ./..."
	@echo "  vet      go vet ./..."
	@echo "  check    vet + test"
	@echo "  run      build + ./$(OUTPUT) serve"
	@echo "  install  go install (into \$$GOBIN)"
	@echo "  dist     cross-compile linux/darwin amd64+arm64 into dist/"
	@echo "  lark     build the Lark IM plugin (./srcode-lark)"
	@echo "  icons    regenerate web and Android icons from static/icons/icon.svg"
	@echo "  clean    remove $(OUTPUT) and dist/"
