.PHONY: sqlc lint vet test build run-core run-mock seed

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
	go build -o bin/payment-mock ./cmd/payment-mock
	go build -o bin/seed ./cmd/seed

run-core:
	go run ./cmd/commerce-core

run-mock:
	go run ./cmd/payment-mock

seed:
	go run ./cmd/seed
