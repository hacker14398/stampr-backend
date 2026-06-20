.PHONY: run/api build test lint deps

run/api:
	go run ./cmd/api

build:
	go build -o bin/api ./cmd/api

test:
	go test ./...

lint:
	golangci-lint run ./...

deps:
	go mod tidy
