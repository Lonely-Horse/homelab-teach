FROM golang:1.25-alpine AS builder

WORKDIR /app

ENV GOPROXY=https://goproxy.cn,direct

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o ./homelab-teach .

FROM alpine:3.24

ARG UID=1000
ARG GID=1000

RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -g $GID -S appgroup && \
    adduser -u $UID -S appuser -G appgroup

WORKDIR /app

COPY --from=builder /app/homelab-teach .

RUN mkdir -p /data && chown -R appuser:appgroup /app /data

USER appuser

EXPOSE 4399

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:4399/healthz || exit 1

ENTRYPOINT ["./homelab-teach"]
CMD ["-addr", "0.0.0.0:4399", "-db", "/data/app.db"]
