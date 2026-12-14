# ==========================================
# 阶段 1: 前端构建 (Vite + React + TS)
# ==========================================
FROM --platform=$BUILDPLATFORM node:22-alpine AS frontend-builder
WORKDIR /app/frontend

COPY frontend/package.json frontend/package-lock.json* ./
RUN if [ -f package-lock.json ]; then npm ci; else npm install; fi

COPY frontend/ ./
RUN npm run build

# ==========================================
# 阶段 2: 后端多架构交叉构建 (Golang + Gin)
# ==========================================
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS backend-builder
ARG TARGETOS
ARG TARGETARCH
WORKDIR /app/backend

RUN apk add --no-cache git ca-certificates

COPY backend/go.mod backend/go.sum* ./
RUN go mod download

COPY backend/ ./
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -ldflags="-s -w" -o server ./cmd/server

# ==========================================
# 阶段 3: 最小生产运行镜像 (Alpine + FFmpeg)
# ==========================================
FROM alpine:3.21
WORKDIR /app

# 安装 ffmpeg、tzdata 和 ca-certificates 证书库
RUN apk add --no-cache ffmpeg tzdata ca-certificates && \
    cp /usr/share/zoneinfo/Asia/Shanghai /etc/localtime && \
    echo "Asia/Shanghai" > /etc/timezone

WORKDIR /app/backend

# 复制产物
COPY --from=backend-builder /app/backend/server /app/backend/server
COPY --from=frontend-builder /app/frontend/dist /app/frontend/dist
COPY ziyuanzu-cms-interfaces.json /app/ziyuanzu-cms-interfaces.json

# 创建数据与下载持久化目录
RUN mkdir -p /app/backend/data /app/backend/downloads

ENV PORT=8080
EXPOSE 8080

VOLUME ["/app/backend/data", "/app/backend/downloads"]

ENTRYPOINT ["/app/backend/server"]
