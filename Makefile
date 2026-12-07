BIN := bin/stackbridge
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
PKG := ./...

.PHONY: build run seed test race lint fmt smoke integration tidy

build:
	go build -ldflags "-X main.version=$(VERSION)" -o $(BIN) ./cmd/stackbridge

run: build
	STACKBRIDGE_DEMO=1 ./$(BIN) -seed

seed: build
	./$(BIN) -seed -seed-only

test:
	go test $(PKG)

race:
	go test -race $(PKG)

fmt:
	gofmt -w .

lint:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	go vet $(PKG)
	go tool staticcheck $(PKG)

smoke: build
	./scripts/smoke.sh ./$(BIN)

integration:
	go test -tags integration -run Live -v ./internal/agent/

tidy:
	go mod tidy
