# syntax=docker/dockerfile:1

# ── Stage 1: build frontend ──────────────────────────────────────────────────
FROM node:22-alpine AS frontend
WORKDIR /src/apps/web
COPY apps/web/package*.json ./
RUN npm ci --prefer-offline
COPY apps/web/ ./
# Output goes to ../../static/dist relative to apps/web → /src/static/dist
RUN npm run build

# ── Stage 2: build Go binary ─────────────────────────────────────────────────
FROM golang:1.26-alpine AS builder
WORKDIR /src

# Cache Go module downloads
COPY go.mod go.sum ./
RUN go mod download

# Copy all source (including static/dist written by the frontend stage)
COPY . .
COPY --from=frontend /src/static/dist static/dist

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /bin/m-mail ./cmd/api

# ── Stage 3: minimal runtime image ───────────────────────────────────────────
# Use alpine for wget-based healthchecks; add non-root user for security
FROM alpine:3.20
# su-exec: lightweight setuid helper used by entrypoint to drop to mmail after
# fixing /data ownership at runtime (needed for Colima/macOS volume mounts).
RUN apk add --no-cache su-exec \
    && addgroup -S mmail && adduser -S -G mmail mmail \
    && mkdir -p /data
COPY --from=builder /bin/m-mail /m-mail
COPY entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh
WORKDIR /data
EXPOSE 8080
ENTRYPOINT ["/entrypoint.sh"]
