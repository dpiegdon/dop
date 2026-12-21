GOLANGCI_LINT ?= golangci-lint

.PHONY: build test lint fmt check

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dop ./cmd/dop

test:
	go test -race ./...

lint:
	$(GOLANGCI_LINT) run

fmt:
	$(GOLANGCI_LINT) fmt

check: lint test
