# Stage 1: Build the Go application
FROM golang:1.24-alpine AS builder

RUN apk add --no-cache build-base

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY configs/ ./configs/

ENV CGO_ENABLED=1
ENV GOOS=linux
ENV GOARCH=amd64

RUN go build -trimpath -ldflags="-s -w" -o /driftctl ./cmd/driftctl

# Stage 2: Lightweight runtime
FROM alpine:3.22

RUN apk add --no-cache ca-certificates libgcc

WORKDIR /app

COPY --from=builder /driftctl /driftctl

ENTRYPOINT ["/driftctl"]
