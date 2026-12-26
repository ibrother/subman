.PHONY: build build-web build-go build-agent test clean

BINARY := bin/subman
AGENT_BINARY := bin/subman-agent

build: build-web build-go build-agent

build-web:
	cd web && npm ci --ignore-scripts --no-audit --no-fund && npm run build

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)

build-go:
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -mod=readonly -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/subman

build-agent:
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -mod=readonly -ldflags="$(LDFLAGS)" -o $(AGENT_BINARY) ./cmd/subman-agent

test:
	go test -v ./...

clean:
	rm -rf bin web/dist
