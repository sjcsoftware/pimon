VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
GOBUILD := CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)"

.PHONY: build mock release clean

build:
	$(GOBUILD) -o pimon .

# Serve the UI with generated data on :8420 (no root needed).
mock: build
	./pimon -mock -state ./.state

release:
	mkdir -p dist
	GOOS=linux GOARCH=arm64 $(GOBUILD) -o dist/pimon-linux-arm64 .
	GOOS=linux GOARCH=amd64 $(GOBUILD) -o dist/pimon-linux-amd64 .
	GOOS=linux GOARCH=arm GOARM=7 $(GOBUILD) -o dist/pimon-linux-arm .
	cd dist && sha256sum pimon-linux-* > SHA256SUMS

clean:
	rm -rf pimon dist .state
