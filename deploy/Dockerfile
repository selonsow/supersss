# syntax=docker/dockerfile:1

FROM golang:1.24-alpine AS builder
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
COPY web ./web
COPY extensions ./extensions

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/supersss ./cmd/supersss

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
# Opsional: uncomment baris di bawah jika ingin remux HLS->MP4 & download video sosmed via yt-dlp
# RUN apk add --no-cache ffmpeg python3 py3-pip && pip3 install --break-system-packages yt-dlp

WORKDIR /app
COPY --from=builder /out/supersss /usr/local/bin/supersss

ENV SUPERSSS_LISTEN=:8080 \
    SUPERSSS_DATA_DIR=/data \
    SUPERSSS_TEMP_DIR=/tmp/supersss-staging \
    SUPERSSS_ROOTS="GDrive=/mnt/gdrive"

VOLUME ["/data", "/tmp/supersss-staging"]
EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/supersss"]
