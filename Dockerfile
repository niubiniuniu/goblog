# 可选：用 Docker 运行。不用 Docker 的话可以忽略这个文件。
# 配置文件放在挂载的 /data/goblog.conf（其中 data_dir 保持默认 ./data 即可，会存到 /data/data）
#   docker build -t goblog .
#   docker run --rm -v $PWD/blog:/data goblog init      # 生成配置文件，编辑后再启动
#   docker run -d --name blog -p 8080:8080 -v $PWD/blog:/data goblog
FROM golang:alpine AS build
WORKDIR /src
COPY . .
RUN [ -f go.sum ] || (go get modernc.org/sqlite@v1.50.1 && go mod tidy)
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /goblog .

FROM alpine:3.20
RUN adduser -S -D -H goblog && mkdir -p /data && chown goblog /data
COPY --from=build /goblog /usr/local/bin/goblog
USER goblog
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/goblog", "-c", "/data/goblog.conf"]
CMD ["run"]
