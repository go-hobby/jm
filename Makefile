.PHONY: build package-linux-amd64 test test-proxy test-datasafe

VERSION ?= 2.0.0
GO ?= go
VERSION_LDFLAGS = -X data-safe/app/global/variable.Version=v$(VERSION)

build:
	$(GO) build -ldflags "$(VERSION_LDFLAGS)" -o bin/jm ./cmd/jm

package-linux-amd64:
	rm -rf dist/jm-v$(VERSION)-linux-amd64
	mkdir -p dist/jm-v$(VERSION)-linux-amd64/bin dist/jm-v$(VERSION)-linux-amd64/deploy
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -trimpath \
		-ldflags "-s -w $(VERSION_LDFLAGS)" \
		-o dist/jm-v$(VERSION)-linux-amd64/bin/jm ./cmd/jm
	cp README.md dist/jm-v$(VERSION)-linux-amd64/
	cp deploy/srun-jm.service deploy/single-node-acceptance.sh dist/jm-v$(VERSION)-linux-amd64/deploy/
	tar -C dist -czf dist/jm-v$(VERSION)-linux-amd64.tar.gz jm-v$(VERSION)-linux-amd64

test: test-proxy test-datasafe

test-proxy:
	$(GO) test -race ./...

test-datasafe:
	cd modules/datasafe && $(GO) test ./app/... ./bootstrap ./cli/... ./migrations ./route ./utils/... ./web
