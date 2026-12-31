.PHONY: sqlc lint vet test build run-core seed

sqlc:
	sqlc generate

vet:
	go vet ./...

lint:
	golangci-lint run ./...

test:
	go test -race -v ./...

build:
	go build -o bin/commerce-core ./cmd/commerce-core
	go build -o bin/seed ./cmd/seed

run-core:
	go run ./cmd/commerce-core

seed:
	go run ./cmd/seed
