.PHONY: build test check install

build:
	cliamp plugins build .

test:
	go test ./...

check: test build
	cliamp plugins check zvuk.wasm
	cliamp plugins test zvuk.wasm

install: check
	cliamp plugins install ./zvuk.wasm
