# Run from port/backend. `make help` lists the targets.

GO   ?= go
BIN  ?= bin/mautic
ADDR ?= 127.0.0.1:18600
ROOT ?= $(abspath ../..)
KIND ?= modules

.PHONY: help build test lint run run-ref module generate

help:
	@echo "build     build $(BIN)"
	@echo "test      go test -race ./..."
	@echo "lint      gofmt check, go vet, and staticcheck when it is installed"
	@echo "run       build, then serve on $(ADDR) with the Mautic root $(ROOT)"
	@echo "run-ref   run, with the port/ref DB on 127.0.0.1:13306 (local.php has the Docker-only host db; uploads in port/ref/state/files)"
	@echo "module    make a module: make module NAME=x [KIND=plugins]"
	@echo "generate  go generate ./... (PHP command list from port/inventory)"

build:
	$(GO) build -trimpath -o $(BIN) ./cmd/mautic

test:
	$(GO) test -race ./...

lint:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	$(GO) vet ./...
	@if command -v staticcheck >/dev/null 2>&1; then staticcheck ./...; else echo "staticcheck is not installed: skipped"; fi

run: build
	$(BIN) --root $(ROOT) serve --addr $(ADDR)

run-ref: build
	MAUTIC_DB_HOST=127.0.0.1 MAUTIC_DB_PORT=13306 MAUTIC_UPLOAD_DIR=$(abspath ../ref/state/files) $(BIN) --root $(ROOT) serve --addr $(ADDR)

module:
	@test -n "$(NAME)" || { echo "usage: make module NAME=x [KIND=plugins]"; exit 1; }
	$(GO) run ./tools/modtemplate -name $(NAME) -kind $(KIND)

generate:
	$(GO) generate ./...
