.PHONY: dev build test sqlc docker-up docker-down fmt tidy

# Local docker Postgres only (5434, clear of stickynotes' 5433). Tests make their own unique accounts.
TEST_DATABASE_URL ?= postgres://puzzlecafe:puzzlecafe@localhost:5434/puzzlecafe?sslmode=disable

dev:
	go run ./cmd/api

build:
	go build -o bin/api ./cmd/api

test:
	TEST_DATABASE_URL="$(TEST_DATABASE_URL)" go test ./...

sqlc:
	sqlc generate

docker-up:
	docker compose up -d --wait

docker-down:
	docker compose down

fmt:
	go fmt ./...

tidy:
	go mod tidy
