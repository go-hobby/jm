.PHONY: build package-linux-amd64 test test-proxy test-datasafe

VERSION ?= 2.0.0
GO ?= go
VERSION_LDFLAGS = -X data-safe/app/global/variable.Version=v$(VERSION)
PACKAGE_FILE = dist/pack-v$(VERSION).tgz
PACKAGE_SHA = $(PACKAGE_FILE).sha256

build:
	$(GO) build -buildvcs=false -ldflags "$(VERSION_LDFLAGS)" -o bin/jm ./cmd/jm

package-linux-amd64:
	rm -rf dist/jm-v$(VERSION)-linux-amd64
	mkdir -p dist/jm-v$(VERSION)-linux-amd64/bin dist/jm-v$(VERSION)-linux-amd64/deploy dist/jm-v$(VERSION)-linux-amd64/docs
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -buildvcs=false -trimpath -ldflags "$(VERSION_LDFLAGS)" \
		-o dist/jm-v$(VERSION)-linux-amd64/bin/jm ./cmd/jm
	cp install.sh dist/jm-v$(VERSION)-linux-amd64/install.sh
	chmod 0755 dist/jm-v$(VERSION)-linux-amd64/install.sh
	cp deploy/pack-installer.sh dist/jm-v$(VERSION)-linux-amd64/installer.sh
	chmod 0755 dist/jm-v$(VERSION)-linux-amd64/installer.sh
	cp docs/INSTALL-AND-OPERATIONS.md dist/jm-v$(VERSION)-linux-amd64/README.md
	cp docs/INSTALL-AND-OPERATIONS.md dist/jm-v$(VERSION)-linux-amd64/docs/
	cp deploy/install-jm.sh deploy/srun-proxy.service deploy/single-node-acceptance.sh \
		deploy/backup-mariadb-encrypted.sh deploy/backup-clickhouse-encrypted.sh \
		deploy/jm-offsite-export.sh deploy/pull-latest-backup.sh \
		deploy/srun-mariadb-backup.service deploy/srun-mariadb-backup.timer \
		deploy/srun-clickhouse-backup.service deploy/srun-clickhouse-backup.timer \
		dist/jm-v$(VERSION)-linux-amd64/deploy/
	cd dist/jm-v$(VERSION)-linux-amd64 && sha256sum bin/jm deploy/* install.sh installer.sh > SHA256SUMS
	rm -rf dist/.jm-pack-stage
	mkdir -p dist/.jm-pack-stage/srun3/install-pkg
	cp -R dist/jm-v$(VERSION)-linux-amd64 dist/.jm-pack-stage/jm-v$(VERSION)-linux-amd64
	cp deploy/pack-installer.sh dist/.jm-pack-stage/srun3/install-pkg/installer.sh
	chmod 0755 dist/.jm-pack-stage/srun3/install-pkg/installer.sh
	tar -C dist/.jm-pack-stage -czf $(PACKAGE_FILE) jm-v$(VERSION)-linux-amd64 srun3
	rm -rf dist/.jm-pack-stage
	cd dist && shasum -a 256 pack-v$(VERSION).tgz > pack-v$(VERSION).tgz.sha256

test: test-proxy test-datasafe

test-proxy:
	$(GO) test -race ./...

test-datasafe:
	cd modules/datasafe && $(GO) test ./app/... ./bootstrap ./cli/... ./migrations ./route ./utils/... ./web
