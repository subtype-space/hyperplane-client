.PHONY: build linux packages run

VERSION ?= $(shell git describe --tags --dirty 2>/dev/null || echo v0.0.0-$$(git rev-parse --short HEAD))
LDFLAGS := -X main.Version=$(VERSION)
NFPM := go run github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.0

build:
	go build -o bin/hyperplane-client ./cmd/hyperplane-client

linux:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o bin/hpc-linux-amd64 ./cmd/hyperplane-client
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o bin/hpc-linux-arm64 ./cmd/hyperplane-client

# dist/: .deb, .rpm and the standalone binary for each arch, the units (install.sh
# uses it with the binary), and SHA256SUMS
# over all of them, which the release workflow signs
packages: linux
	rm -rf dist && mkdir dist && cp LICENSE deploy/systemd/hyperplane-client.service deploy/systemd/hyperplane-client.user.service dist/
	for a in amd64 arm64; do cp bin/hpc-linux-$$a bin/hpc; cp bin/hpc-linux-$$a dist/; for p in deb rpm; do \
		ARCH=$$a PKGVER=$(VERSION:v%=%) $(NFPM) pkg -f deploy/package/nfpm.yaml -p $$p -t dist/ || exit 1; \
	done; done
	cd dist && shasum -a 256 * > SHA256SUMS

run:
	go run ./cmd/hyperplane-client
