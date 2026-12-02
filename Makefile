.PHONY: dev build test sqlc docker-up docker-down fmt tidy

# Local docker Postgres only (5434, clear of stickynotes' 5433). Tests use their own database there (made on first run),
# so they never touch the dev one's topics; they make their own unique accounts.
TEST_DATABASE_URL ?= postgres://puzzlecafe:puzzlecafe@localhost:5434/puzzlecafe_test?sslmode=disable

dev:
	go run ./cmd/api

build:
	go build -o bin/api ./cmd/api

test:
	-@docker compose exec -T postgres createdb -U puzzlecafe puzzlecafe_test 2>/dev/null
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
