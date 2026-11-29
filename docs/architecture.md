# 影视资源采集与下载聚合系统架构设计文档 (Architecture Document)

> **系统定位**：基于 `ziyuanzu-cms-interfaces.json` 聚合全国优质 MacCMS (苹果CMS) 资源接口，实现多源高并发检索、源质量探测、在线 HLS/M3U8 播放解析，以及高并发多分片 M3U8/MP4 视频流下载引擎。

---

## 1. 系统总体架构

系统采用前后端分离架构（B/S），后端使用 Go + Gin 框架以获得极致的并发性能与极低的资源消耗；前端基于 Vite + React 18 + TypeScript + TailwindCSS 构建流畅且现代化的暗黑质感控制台；前后端通过 RESTful API 与 WebSocket/SSE 双工通道实现实时采集与下载进度推送。

```mermaid
flowchart TB
    subgraph Frontend["前端层 (React + TypeScript + Vite)"]
        UI["UI 组件库 / 响应式暗黑布局"]
        SearchModule["聚合检索 & 过滤模块"]
        PlayerModule["Hls.js 在线播放器"]
        DownloaderModule["下载任务管理中心"]
        SourceMgrModule["采集源管理 & 测速模块"]
    end

    subgraph Backend["后端层 (Go + Gin Engine)"]
        Router["Gin HTTP / WebSocket 路由层"]
        
        subgraph Aggregator["多源并发采集与聚合引擎"]
            WorkerPool["并发协程池 (Goroutine Pool)"]
            CMSClient["MacCMS V10 标准协议客户端"]
            Deduplicator["智能去重 & 排序评分算法"]
            HealthChecker["源健康与延迟探测器"]
        end

        subgraph DownloadEngine["流媒体多线程下载引擎"]
            TaskQueue["优先级下载队列管理器"]
            M3U8Parser["M3U8 Index & Key 解析器"]
            TSDownloader["并发分片下载器 (带断点续传/重试)"]
            Decrypter["AES-128 解密管道"]
            Merger["TS 分片合并 & FFmpeg MP4 转封装器"]
        end

        subgraph StorageLayer["持久化与缓存层"]
            SQLite["SQLite 本地数据库 (配置、任务、历史)"]
            MemoryCache["内存缓存 (搜索热点缓存、源状态)"]
        end
    end

    subgraph External["外部资源接口层"]
        Source1["360资源站"]
        Source2["非凡资源站"]
        Source3["暴风资源站"]
        SourceN["其他 70+ CMS 采集源..."]
    end

    UI --> Router
    SearchModule --> Router
    PlayerModule --> Router
    DownloaderModule --> Router
    SourceMgrModule --> Router

    Router --> WorkerPool
    WorkerPool --> CMSClient
    CMSClient --> Source1
    CMSClient --> Source2
    CMSClient --> Source3
    CMSClient --> SourceN
    
    CMSClient --> Deduplicator
    Deduplicator --> MemoryCache
    
    Router --> TaskQueue
    TaskQueue --> M3U8Parser
    M3U8Parser --> TSDownloader
    TSDownloader --> Decrypter
    Decrypter --> Merger
    Merger --> StorageLayer
    TaskQueue --> SQLite
```

---

## 2. 核心技术栈选型

| 层次 | 技术选型 | 说明 |
| :--- | :--- | :--- |
| **后端语言** | **Go (Golang 1.22+)** | 原生并发模型（Goroutines/Channels），处理 70+ 采集源并发搜索及几百个 TS 分片下载无压力 |
| **Web 框架** | **Gin (`github.com/gin-gonic/gin`)** | 高性能轻量路由框架，具备中间件链、CORS、参数校验等完备能力 |
| **本地存储** | **SQLite3 / GORM (`modernc.org/sqlite`)** | 免 CGO/轻量嵌入式数据库，存储下载任务、用户配置、采集源及收藏夹 |
| **流推送** | **SSE (Server-Sent Events) / WebSocket** | 实时向前端高频推送下载速度、分片进度、采集进度与控制指令 |
| **下载/转码** | **Go 原生分片调度 + FFmpeg 集成** | 支持原生并发抓取 TS 并拼接，同时支持调用本地 FFmpeg 执行高速无损 remux MP4 |
| **前端框架** | **React 18 + TypeScript** | 组件化开发，强类型约束，提升代码健壮度 |
| **构建工具** | **Vite** | 极速冷启动与 HMR 热重载 |
| **样式与图标** | **Tailwind CSS + Lucide React** | 现代化暗色系视效与高度自定义组件库 |
| **播放核心** | **Hls.js + HTML5 Video** | 浏览器端原生流媒体解复用，支持多清晰度无缝切线和低延迟起播 |
