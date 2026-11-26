# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.27 AS builder

ARG TARGETOS
ARG TARGETARCH

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-$(go env GOARCH)} \
    go build -trimpath -ldflags="-s -w" -o /out/gosonic ./cmd/gosonic

# Lightweight CPU-only Alpine runtime with FFmpeg audio codecs, root CAs, and timezone data.
FROM alpine:3.23

ENV GOSONIC_ADDR=:4533 \
    GOSONIC_DATA_DIR=/data \
    GOSONIC_FFMPEG=/usr/bin/ffmpeg \
    GOSONIC_LANG=en \
    GOSONIC_QUALITY=lossless

RUN apk add --no-cache ffmpeg ca-certificates tzdata && \
    mkdir -p /data

COPY --from=builder /out/gosonic /usr/local/bin/gosonic

EXPOSE 4533
VOLUME ["/data"]

ENTRYPOINT ["/usr/local/bin/gosonic"]
CMD ["serve"]
