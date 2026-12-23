# Load .env if it exists
ifneq (,$(wildcard .env))
  include .env
  export
endif

# Go packages of this module. apps/web has its own (empty) go.mod, so `./...`
# does not walk node_modules, where some npm packages ship stray .go files.
GO_PKGS := ./...

.PHONY: dev-api dev-web build build-searchd build-web migrate migrate-down test vet lint docker-build docker-up docker-down

# Run API server (requires .env or environment variables set)
dev-api:
	go run ./cmd/api

# Run frontend dev server (Vite, proxies /api to :8080)
dev-web:
	cd apps/web && npm run dev

# Build frontend into static/dist, then build Go binary (single binary with embedded frontend)
build: build-web
	go build -o bin/m-mail ./cmd/api

# Build the optional search index server (runs on the notmuch host)
build-searchd:
	go build -o bin/searchd ./cmd/searchd

# Build frontend only
build-web:
	cd apps/web && npm run build

# Run DB migrations (up) — only needed for manual use outside Docker
migrate:
	goose -dir db/migrations sqlite3 "$${DB_PATH:-./m-mail.db}" up

# Roll back last migration
migrate-down:
	goose -dir db/migrations sqlite3 "$${DB_PATH:-./m-mail.db}" down

# Run Go tests
test:
	go test $(GO_PKGS)

# Run go vet
vet:
	go vet $(GO_PKGS)

# Run linter (requires golangci-lint)
lint:
	golangci-lint run $(GO_PKGS)

# Build Docker image
docker-build:
	docker build -t m-mail:latest .

# Start production stack via docker compose
docker-up:
	docker compose up -d

# Stop production stack
docker-down:
	docker compose down
