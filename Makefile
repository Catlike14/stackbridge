BIN := bin/stackbridge
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
PKG := ./...
# Exported so recipes use "$$VERSION" instead of expanding it into shell text.
export VERSION

.PHONY: build doctor run seed test race lint fmt smoke integration tidy docker release

build:
	go build -ldflags "-X main.version=$$VERSION" -o $(BIN) ./cmd/stackbridge

doctor:
	./scripts/doctor.sh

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

docker:
	docker build --build-arg VERSION="$$VERSION" -t "stackbridge:$$VERSION" -t stackbridge:latest .

# Cross-compiled binaries and checksums in dist/.
release:
	@printf '%s' "$$VERSION" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$$' || { echo "release: VERSION must look like v1.2.3"; exit 1; }
	mkdir -p dist
	: > dist/SHA256SUMS
	@set -e; for os in linux darwin windows; do for arch in amd64 arm64; do \
		ext=""; [ "$$os" = windows ] && ext=".exe"; \
		name=stackbridge_$${os}_$${arch}$$ext; \
		echo "building dist/$$name"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath \
			-ldflags "-s -w -X main.version=$$VERSION" \
			-o dist/$$name ./cmd/stackbridge; \
		(cd dist && sha256sum $$name >> SHA256SUMS); \
	done; done
