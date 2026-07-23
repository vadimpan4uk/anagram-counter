BINARY := anagram
PKG := ./...

.PHONY: build test race bench lint fmt fuzz run clean docker-build docker-run

FUZZTIME ?= 20s

build:
	go build -o bin/$(BINARY) ./cmd/anagram

test:
	go test $(PKG)

race:
	go test -race $(PKG)

bench:
	go test -bench=. -run=^$$ $(PKG)

# Native Go fuzzing of the canonical key and tokenizer invariants.
# Override duration with: make fuzz FUZZTIME=1m
fuzz:
	go test -run=^$$ -fuzz=FuzzCanonical -fuzztime=$(FUZZTIME) ./internal/anagram
	go test -run=^$$ -fuzz=FuzzTokenizer -fuzztime=$(FUZZTIME) ./internal/tokenize

# Prefers golangci-lint (config in .golangci.yml); falls back to go vet + gofmt
# so `make lint` still works where golangci-lint isn't installed.
lint:
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run $(PKG); \
	else \
		echo "golangci-lint not found; falling back to go vet + gofmt"; \
		go vet $(PKG); \
		unformatted="$$(gofmt -l .)"; if [ -n "$$unformatted" ]; then \
			echo "gofmt needs to run on:"; echo "$$unformatted"; exit 1; \
		fi; \
	fi

fmt:
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint fmt $(PKG); else gofmt -w .; fi

run: build
	./bin/$(BINARY) $(ARGS)

clean:
	rm -rf bin

docker-build:
	docker build -t anagram:latest .

docker-run:
	docker run --rm -v $(DATA):/data anagram:latest $(ARGS)
