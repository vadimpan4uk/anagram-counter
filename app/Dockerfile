# ---- build stage: compile a static Linux binary ----
FROM golang:1.26 AS build
WORKDIR /src
# Stdlib-only project: no go.sum, nothing to download. Copy go.mod for the
# module context, then the sources.
COPY go.mod ./
COPY . .
# CGO disabled => fully static binary that runs on scratch / any Linux.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/anagram ./cmd/anagram

# ---- test stage: run the suite (optional target: --target test) ----
FROM golang:1.26 AS test
WORKDIR /src
COPY . .
RUN go vet ./... && go test ./...

# ---- runtime stage: minimal image with just the static binary ----
FROM scratch AS runtime
COPY --from=build /out/anagram /anagram
ENTRYPOINT ["/anagram"]
