# Stage 1: Build the frontend SPA
FROM node:22-alpine AS web-builder
WORKDIR /src/web

COPY web/package.json web/package-lock.json* ./
RUN if [ -f package-lock.json ]; then npm ci; else npm install; fi

COPY web/index.html web/tsconfig.json web/vite.config.ts ./
COPY web/src ./src
RUN npm run build

# Stage 2: Build the Go server binary with embedded frontend assets
FROM golang:1.24-alpine AS go-builder
WORKDIR /src

ARG VERSION=1.0.0-dev
COPY go.mod go.sum* ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal
COPY web/embed.go ./web/embed.go
COPY --from=web-builder /src/web/dist ./web/dist

RUN CGO_ENABLED=0 go build \
    -trimpath \
    -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/webradio-station-manager \
    ./cmd/server

# Stage 3: Minimal runtime image
FROM alpine:3.21
RUN addgroup -S -g 10001 app && adduser -S -u 10001 -G app app \
    && mkdir -p /data/mock-radio \
    && chown -R app:app /data/mock-radio

WORKDIR /app
COPY --from=go-builder /out/webradio-station-manager /app/webradio-station-manager

ENV LISTEN_ADDR=:8080 \
    NO_BROWSER=1 \
    MOCK_RADIO_DIR=/data/mock-radio \
    MOCK_SEED=true \
    ENABLE_YOBBRADIO=false

USER app
VOLUME ["/data/mock-radio"]
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8080/api/health > /dev/null || exit 1

ENTRYPOINT ["/app/webradio-station-manager"]
