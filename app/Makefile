BINARY := anagram
PKG := ./...

.PHONY: build test race bench lint run clean docker-build docker-run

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

docker-build:
	docker build -t anagram:latest .

docker-run:
	docker run --rm -v $(DATA):/data anagram:latest $(ARGS)
