# syntax=docker/dockerfile:1

# ---- build stage ----------------------------------------------------------
FROM golang:1.23-alpine AS build

WORKDIR /src

# Dependencies first so Docker layer caching survives source edits.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# Static binary: no libc, no shell needed at runtime.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

# ---- runtime stage --------------------------------------------------------
FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata wget \
    && addgroup -S app && adduser -S -G app -u 10001 app

COPY --from=build /out/server /usr/local/bin/server

USER app
EXPOSE 8080

# /healthz is liveness only; /readyz additionally pings Postgres and Redis.
HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=12 \
    CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/server"]
