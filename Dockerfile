# Stage 1: Build Vue frontend
FROM node:22-alpine AS frontend-builder
WORKDIR /app/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

# Stage 2: Build Go backend
FROM golang:1.25-alpine AS backend-builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /app/server ./cmd/server/

# Stage 3: Runtime
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata libwebp-tools exiftool curl
WORKDIR /app
# Copy frontend assets and config before the Go binary so backend-only changes
# reuse cached layers in BuildKit and container registries (GHCR/ACR).
COPY --from=frontend-builder /app/frontend/dist ./frontend/dist
COPY config.yaml .
COPY --from=backend-builder /app/server .
EXPOSE 8080
CMD ["./server"]
