# syntax=docker/dockerfile:1

FROM golang:1.27-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=v0.2.0
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/dalil-guard ./cmd/dalil-guard

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata wget \
    && addgroup -S dalil \
    && adduser -S -G dalil dalil \
    && mkdir -p /data \
    && chown -R dalil:dalil /data

COPY --from=builder /out/dalil-guard /usr/local/bin/dalil-guard

USER dalil
WORKDIR /data

ENV DALIL_GUARD_DB=/data/corpus.db
VOLUME ["/data"]
EXPOSE 8088

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8088/healthz >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/dalil-guard"]
CMD ["proxy", "--api-only", "--listen", ":8088"]
