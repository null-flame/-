# Ghost Union — Go build targets.
# CGO is disabled everywhere: the sqlite driver is pure Go,
# so the same source cross-compiles to Linux and FreeBSD.

BINARY := ghost
LDFLAGS := -s -w

.PHONY: all build run test clean cross

all: build

## Build for the current platform.
build:
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o $(BINARY) .

## Run locally (needs GHOST_ROOT_PASSWORD).
run:
	GHOST_ROOT_PASSWORD="$${GHOST_ROOT_PASSWORD:?set it first}" CGO_ENABLED=0 go run .

## Unit tests.
test:
	go test ./...

## Static checks.
vet:
	go vet ./...

## Cross-compile everything into dist/.
cross: clean
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o dist/ghost-linux-amd64 .
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o dist/ghost-linux-arm64 .
	CGO_ENABLED=0 GOOS=freebsd GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o dist/ghost-freebsd-amd64 .
	@echo "binaries in dist/"

clean:
	rm -rf dist $(BINARY) ghost.db ghost.db-wal ghost.db-shm
