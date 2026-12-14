PREFIX ?= $(HOME)/.local

.PHONY: build install test lint clean

build:
	go build -o bin/factory ./cmd/factory

install: build
	mkdir -p $(PREFIX)/bin
	rm -f $(PREFIX)/bin/factory # macOS SIGKILLs a signed binary overwritten in place; a fresh file avoids it
	cp bin/factory $(PREFIX)/bin/factory

test:
	go test ./...

lint:
	go vet ./...

clean:
	rm -rf bin
