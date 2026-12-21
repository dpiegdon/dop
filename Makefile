GOLANGCI_LINT ?= golangci-lint
# A tagged commit builds as its tag, anything else as e.g. 0.1.0-3-gabc1234-dirty.
VERSION ?= $(shell git describe --tags --match 'v[0-9]*' --dirty 2>/dev/null | sed 's/^v//')
LDFLAGS = -s -w $(if $(VERSION),-X main.version=$(VERSION))

.PHONY: build test lint fmt check

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o dop ./cmd/dop

test:
	go test -race ./...

lint:
	$(GOLANGCI_LINT) run

fmt:
	$(GOLANGCI_LINT) fmt

check: lint test
