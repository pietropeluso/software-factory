PREFIX ?= $(HOME)/.local

.PHONY: build install test lint clean

build:
	go build -o bin/factory ./cmd/factory

install: build
	mkdir -p $(PREFIX)/bin
	cp bin/factory $(PREFIX)/bin/factory

test:
	go test ./...

lint:
	go vet ./...

clean:
	rm -rf bin
