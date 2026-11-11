# ZebraCICD 镜像（平台自身的源码构建用）
#
# 说明：这个仓库之前没有 Dockerfile，本地镜像一直是外部临时文件构建的，
# 于是「用平台发自己」跑不通（Jenkins 报 unable to evaluate symlinks in Dockerfile path）。
# 补上之后，ZebraCICD 也能用自己的发布系统做源码构建。
FROM docker.m.daocloud.io/library/golang:1.25.0 AS build
WORKDIR /src
# GOPROXY 走国内源；构建时也可用 --build-arg GOPROXY=... 覆盖
ARG GOPROXY=https://goproxy.cn,direct
ENV GOPROXY=${GOPROXY} GOTOOLCHAIN=local CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -o /out/cicd .

FROM docker.m.daocloud.io/library/alpine:3.20
RUN apk add --no-cache ca-certificates tzdata curl
WORKDIR /app
COPY --from=build /out/cicd /app/cicd
COPY config /app/config
EXPOSE 4123
ENTRYPOINT ["/app/cicd"]
