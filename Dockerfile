# GoBlog 容器镜像（Podman / Docker 通用），GitHub Actions 自动编译 amd64 和 arm64 两个架构。
# 用法见 README 的“容器运行”一节。本地自己编译：
#   podman build -t goblog .
#
# 数据全部放在 /data：配置文件 goblog.conf、密钥 secret.key、数据库、附件、备份。
# 第一次启动时用环境变量（GOBLOG_SMTP_HOST 等）自动生成配置文件。

# ---------- 编译：在构建机的架构上交叉编译，不用模拟器，很快 ----------
FROM --platform=$BUILDPLATFORM golang:alpine AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY . .
# 仓库里没有 go.sum 时，先下载 SQLite 驱动生成它（和 GitHub Actions 里的二进制编译一样）
RUN --mount=type=cache,target=/go/pkg/mod \
    [ -f go.sum ] || (go get modernc.org/sqlite@v1.50.1 && go mod tidy)
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/goblog .

# ---------- 运行 ----------
FROM alpine:3
# ca-certificates：用 SSL/STARTTLS 连接发信服务器时要校验证书
RUN apk add --no-cache ca-certificates && mkdir -p /data
COPY --from=build /out/goblog /usr/local/bin/goblog

# 容器里的命令（podman exec goblog goblog backup 等）不用再写 -c
ENV GOBLOG_CONFIG=/data/goblog.conf \
    GOBLOG_DATA_DIR=/data \
    GOBLOG_IN_CONTAINER=1

# 以容器里的 root 运行：rootless Podman 下它就是宿主机上运行 podman 的那个普通用户，
# 挂载目录里的文件在宿主机上也归这个用户，可以直接编辑 goblog.conf、拷贝备份。
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 CMD ["goblog", "healthcheck"]
STOPSIGNAL SIGTERM
ENTRYPOINT ["goblog"]
CMD ["run"]
