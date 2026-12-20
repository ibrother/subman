.PHONY: build build-web build-go test clean

BINARY := bin/subman

build: build-web build-go

build-web:
	cd web && npm ci --ignore-scripts --no-audit --no-fund && npm run build

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)

build-go:
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -mod=readonly -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/subman

test:
	go test -v ./internal/...

clean:
	rm -rf bin web/dist
