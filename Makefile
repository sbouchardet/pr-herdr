VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/sbouchardet/pr-herdr/internal/cli.Version=$(VERSION)
BIN_DIR ?= $(HOME)/.local/bin

.PHONY: build test lint install clean

build: ## static binary in dist/
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/pr-herdr ./cmd/pr-herdr

test:
	go test -race ./...

lint:
	golangci-lint run ./...

install: build ## copy the binary to $(BIN_DIR)
	install -Dm755 dist/pr-herdr $(BIN_DIR)/pr-herdr

clean:
	rm -rf dist
