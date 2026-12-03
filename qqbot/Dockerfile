FROM golang:1.25-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /app/qqbot ./cmd/qqbot/

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
  && adduser -D -u 10002 qqbot
WORKDIR /app
COPY --from=builder /app/qqbot .
USER qqbot
EXPOSE 8090
CMD ["/app/qqbot"]
