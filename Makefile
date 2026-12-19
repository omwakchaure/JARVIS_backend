.PHONY: run migrate-up migrate-down tidy test
run:
	go run ./cmd/api
migrate-up:
	go run ./cmd/migrate up
migrate-down:
	go run ./cmd/migrate down 1
tidy:
	go mod tidy
test:
	go test ./...
