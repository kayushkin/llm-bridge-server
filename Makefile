.PHONY: build test vet fmt check

build:
	go build -o short-name-store ./cmd/short-name-store

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

check: fmt vet test build
