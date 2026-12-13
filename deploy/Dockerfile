# Stage 1: Build embedded React frontend
FROM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

# Stage 2: Build static Go single binary (pure Go, CGO_ENABLED=0)
FROM golang:1.27.5-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/embed.go ./web/embed.go
COPY --from=web-builder /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/subman ./cmd/subman

# Stage 3: Minimal runtime image
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 10001 subman \
    && mkdir -p /data && chown subman:subman /data
COPY --from=go-builder /out/subman /usr/local/bin/subman
USER subman
WORKDIR /data
ENV LISTEN_ADDR=0.0.0.0:8080 \
    DB_PATH=/data/subman.db
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s \
  CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["/usr/local/bin/subman"]
