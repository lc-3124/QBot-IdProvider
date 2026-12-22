# ---- 构建阶段：纯 Go，无 Node ----
# 构建阶段固定原生平台，按 TARGETARCH 交叉编译（CGO 已关，可安全交叉）
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
RUN apk add --no-cache git ca-certificates tzdata
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/qbot-idprovider ./cmd/server

# ---- 运行阶段 ----
FROM alpine:3.20
WORKDIR /app
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /usr/share/zoneinfo /usr/share/zoneinfo
COPY --from=build /out/qbot-idprovider /app/qbot-idprovider

ENV TZ=Asia/Shanghai \
    HTTP_ADDR=:8080

USER 10001:10001
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null 2>&1 || exit 1

ENTRYPOINT ["/app/qbot-idprovider"]
