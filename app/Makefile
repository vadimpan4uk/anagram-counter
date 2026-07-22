BINARY := anagram
PKG := ./...

.PHONY: build test race bench lint run clean

build:
	go build -o bin/$(BINARY) ./cmd/anagram

test:
	go test $(PKG)

race:
	go test -race $(PKG)

bench:
	go test -bench=. -run=^$$ $(PKG)

lint:
	go vet $(PKG)
	gofmt -l .

run: build
	./bin/$(BINARY) $(ARGS)

clean:
	rm -rf bin
