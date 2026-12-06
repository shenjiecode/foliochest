# syntax=docker/dockerfile:1

FROM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM golang:1.26-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/embed.go ./web/embed.go
COPY --from=web-builder /src/web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/foliochest ./cmd/foliochest

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata && \
    adduser -D -u 10001 foliochest && \
    mkdir -p /data/config /data/vault && \
    chown -R foliochest:foliochest /data
USER foliochest
WORKDIR /data
COPY --from=go-builder /out/foliochest /usr/local/bin/foliochest

ENV FOLIOCHEST_LISTEN=0.0.0.0:7463 \
    FOLIOCHEST_DATA_DIR=/data/config \
    FOLIOCHEST_VAULT=/data/vault

EXPOSE 7463
VOLUME ["/data/config", "/data/vault"]
ENTRYPOINT ["/usr/local/bin/foliochest"]
