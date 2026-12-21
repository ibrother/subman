# Stage 1: Build embedded Svelte 5 frontend
FROM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund
COPY web/ ./
RUN npm run build

# Stage 2: Build static Go single binary (pure Go, CGO_ENABLED=0)
FROM golang:1.27.5-alpine AS go-builder
ARG VERSION=dev
ARG COMMIT=none
ARG BUILD_DATE=unknown
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/embed.go ./web/embed.go
COPY --from=web-builder /src/web/dist ./web/dist
RUN mkdir -m 0750 -p /data \
    && CGO_ENABLED=0 go build -trimpath -buildvcs=false -mod=readonly \
      -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${BUILD_DATE}" \
      -o /out/subman ./cmd/subman

# Stage 3: Minimal distroless runtime image (nonroot UID 65532, no shell, includes ca-certs & tzdata)
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=go-builder /out/subman /usr/local/bin/subman
COPY --from=go-builder --chown=65532:65532 /data /data
USER nonroot:nonroot
WORKDIR /data
ENV LISTEN_ADDR=0.0.0.0:8080 \
    DB_PATH=/data/subman.db
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s \
  CMD ["/usr/local/bin/subman", "-healthcheck"]
ENTRYPOINT ["/usr/local/bin/subman"]
