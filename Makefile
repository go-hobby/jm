.PHONY: build test test-proxy test-datasafe

build:
	go build -o bin/jm ./cmd/jm

test: test-proxy test-datasafe

test-proxy:
	go test -race ./...

test-datasafe:
	cd modules/datasafe && go test ./app/... ./bootstrap ./cli/... ./migrations ./route ./utils/... ./web
