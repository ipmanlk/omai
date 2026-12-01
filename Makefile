BINARY        := omai
PACKAGE       := ./cmd/omai
DIST          := dist
VERSION       ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GO            ?= go
GOOS          ?= $(shell $(GO) env GOOS)
GOARCH        ?= $(shell $(GO) env GOARCH)
CGO_ENABLED   ?= 0
LDFLAGS       := -s -w -X main.version=$(VERSION)
RELEASE_NAME  := $(BINARY)-$(GOOS)-$(GOARCH)
RELEASE_PATH  := $(DIST)/$(RELEASE_NAME)

.DEFAULT_GOAL := build

.PHONY: all build release release-current release-linux-amd64 release-linux-arm64 \
	test race vet fmt fmt-check tidy check staticcheck coverage clean install help

all: build

## build: build a local binary with the current version
build:
	$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) $(PACKAGE)

## release-current: build a release binary for the current GOOS/GOARCH
release-current:
	@mkdir -p $(DIST)
	CGO_ENABLED=$(CGO_ENABLED) GOOS=$(GOOS) GOARCH=$(GOARCH) \
		$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(RELEASE_PATH) $(PACKAGE)
	@printf 'Wrote %s (version %s)\n' '$(RELEASE_PATH)' '$(VERSION)'

## release-linux-amd64: build the Linux amd64 release binary
release-linux-amd64:
	@mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
		$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/$(BINARY)-linux-amd64 $(PACKAGE)

## release-linux-arm64: build the Linux arm64 release binary
release-linux-arm64:
	@mkdir -p $(DIST)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
		$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/$(BINARY)-linux-arm64 $(PACKAGE)

## release: build both Linux release binaries and generate SHA256SUMS
release: release-linux-amd64 release-linux-arm64
	cd $(DIST) && sha256sum $(BINARY)-linux-amd64 $(BINARY)-linux-arm64 > SHA256SUMS
	@printf 'Wrote %s and %s/SHA256SUMS\n' '$(DIST)/$(BINARY)-linux-amd64' '$(DIST)'

## test: run the full test suite
test:
	$(GO) test ./...

## race: run the full test suite with the race detector
race:
	$(GO) test -race ./...

## vet: run go vet
vet:
	$(GO) vet ./...

## staticcheck: run staticcheck
staticcheck:
	staticcheck ./...

## fmt: format Go source
fmt:
	$(GO) fmt ./...

## fmt-check: fail when any Go source needs formatting
fmt-check:
	@out="$$(gofmt -l .)"; \
	if [ -n "$$out" ]; then \
		printf 'gofmt needed for:\n%s\n' "$$out"; \
		exit 1; \
	fi

## tidy: tidy the module graph
tidy:
	$(GO) mod tidy

## check: run formatting, vet, and tests
check: fmt-check vet test

## coverage: write and print a coverage report
coverage:
	$(GO) test ./... -coverprofile=coverage.out
	$(GO) tool cover -func=coverage.out

## install: install the local binary with go install
install:
	$(GO) install -trimpath -ldflags "$(LDFLAGS)" $(PACKAGE)

## clean: remove build and coverage outputs
clean:
	rm -rf $(DIST) $(BINARY) coverage.out

## help: show available targets
help:
	@printf 'Usage: make <target>\n\nTargets:\n'
	@sed -n 's/^## /  /p' $(MAKEFILE_LIST)
