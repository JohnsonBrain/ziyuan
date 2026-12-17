# 影视资源采集与下载聚合系统开发文档 (Development Document)

本文档作为系统开发实施的工程规范指南，指导从后端 Gin 核心到前端 React + TypeScript 完整模块的落地实现。

---

## 1. 数据库与数据模型设计 (SQLite)

采用嵌入式 SQLite（通过 `modernc.org/sqlite` 实现无 CGO 依赖的快速部署）。

### 1.1 数据表定义

#### 1) 采集源表 (`sources`)
```sql
CREATE TABLE IF NOT EXISTS sources (
    id TEXT PRIMARY KEY,            -- 源唯一标识 (如: 360zy, ffzy)
    name TEXT NOT NULL,             -- 资源站名称
    api_url TEXT NOT NULL,          -- API 地址
    api_type TEXT DEFAULT 'json',   -- 接口类型 (json / xml)
    speed TEXT,                     -- 标称速度 (fast / medium / slow)
    uptime TEXT,                    -- 标称可用率
    total_resources INTEGER,        -- 资源总数
    enabled INTEGER DEFAULT 1,      -- 是否启用 (1: 启用, 0: 禁用)
    latency_ms INTEGER DEFAULT -1,  -- 实际测速延迟 (毫秒, -1表示未测或超时)
    last_check_at DATETIME,         -- 最近测速时间
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
```

#### 2) 下载任务表 (`download_tasks`)
```sql
CREATE TABLE IF NOT EXISTS download_tasks (
    id TEXT PRIMARY KEY,            -- UUID 任务ID
    title TEXT NOT NULL,            -- 视频主标题 (如: "三体")
    episode TEXT NOT NULL,          -- 集数/分集名 (如: "第01集")
    source_name TEXT NOT NULL,      -- 来源站名
    source_url TEXT NOT NULL,       -- 原始播放/下载地址 (m3u8 / mp4)
    file_path TEXT NOT NULL,        -- 本地最终保存文件路径
    temp_dir TEXT NOT NULL,         -- 临时分片目录
    status TEXT NOT NULL,           -- 状态: pending, downloading, paused, merging, completed, failed
    total_segments INTEGER DEFAULT 0,  -- 总分片数 (针对 m3u8)
    downloaded_segments INTEGER DEFAULT 0, -- 已下载分片数
    total_bytes INTEGER DEFAULT 0,  -- 总字节数 (估算或已合并大小)
    speed_bytes_sec INTEGER DEFAULT 0, -- 当前瞬时速度 (Byte/s)
    progress REAL DEFAULT 0.0,      -- 进度百分比 (0.0 ~ 100.0)
    error_msg TEXT,                 -- 错误信息
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
```

#### 3) 系统配置表 (`settings`)
```sql
CREATE TABLE IF NOT EXISTS settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    description TEXT
);
-- 预置项:
-- download_dir: 本地下载保存目录 (默认: ./downloads)
-- max_concurrent_tasks: 最大同时下载任务数 (默认: 3)
-- max_threads_per_task: 单任务分片并发协程数 (默认: 8)
-- enable_ffmpeg: 是否优先使用 FFmpeg 合成 MP4 (默认: true)
-- allowRegistration: 是否允许用户自主注册 (默认: true)
-- jwtSecret: JWT 签名密钥
```

#### 4) 用户表 (`users`)
```sql
CREATE TABLE IF NOT EXISTS users (
    id TEXT PRIMARY KEY,               -- UUID 用户ID
    username TEXT UNIQUE NOT NULL,     -- 登录用户名
    password_hash TEXT NOT NULL,       -- Bcrypt 加密密码哈希
    role TEXT NOT NULL DEFAULT 'user', -- 角色: 'admin' (系统管理员) 或 'user' (普通用户)
    status INTEGER NOT NULL DEFAULT 1, -- 状态: 1 (正常), 0 (已封禁)
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
-- 系统预置默认管理员: admin (初始密码首次启动随机生成并打印到控制台; 可通过 ADMIN_PASSWORD 环境变量指定)
```

---

## 2. API 接口契约定义 (API Contract)

所有接口统一返回标准 JSON 结构：
```json
{
  "code": 200,
  "message": "success",
  "data": {}
}
```

### 2.1 采集源管理 API

- **`GET /api/sources`**
  - 获取采集源列表，Query 参数 `only_enabled=true` 可仅筛选已启用的源。
- **`PUT /api/sources/:id/toggle`**
  - 单个切换采集源启用/停用状态，请求体必须包含布尔字段 `enabled`。
- **`PUT /api/sources/batch-toggle`**
  - 批量切换采集源启用/停用状态：`{ "ids": ["id1", "id2"], "enabled": true }`。
- **`POST /api/sources/test`**
  - 参数：`{ "ids": ["all"] }` 或指定 ID 列表。
  - 说明：并发对选定采集源发送探活探测包，更新响应延迟。
- **`POST /api/sources`**
  - 添加自定义源。

### 2.2 资源聚合检索 API

- **`GET /api/search`**
  - Query 参数：
    - `wd`: 搜索关键词（必填）
    - `page`: 分页页码（默认 1）
    - `sources` 可选，多个源 ID 以逗号分隔。为空时按延迟与可用性选择最多 60 个已启用的源。
  - 搜索和详情接收不超过 8 MiB 的 CMS 响应。JSON 需要提供 `list` 数组，若有 `code` 则接受数字或字符串形式的 `1`、`200`。XML 可用 `recordcount="0"` 表示空列表。视频编号超过 JavaScript 安全整数上限时以字符串返回，客户端应原样传回。
  - 自动选源时，所有已启用源都在故障冷却期会返回错误。替换源地址后新地址可以立即参与搜索。
  - 返回数据：
    ```json
    {
      "code": 200,
      "message": "success",
      "data": {
        "keyword": "三体",
        "total": 12,
        "results": [
          {
            "title": "三体",
            "type": "国产剧",
            "year": "2023",
            "poster": "https://...jpg",
            "remarks": "全30集",
            "sources": [
              {
                "source_id": "360zy",
                "source_name": "360资源站",
                "vod_id": 109224,
                "vod_remarks": "30集全",
                "vod_time": "2024-01-10 12:00:00"
              }
            ]
          }
        ]
      }
    }
    ```

- **`GET /api/detail`**
  - Query 参数：
    - `source_id`: 源 ID
    - `vod_id`: 该源对应的视频 ID。上游返回多条记录时只取 ID 匹配的影片，未匹配时返回错误。
  - 返回数据：
    ```json
    {
      "code": 200,
      "message": "success",
      "data": {
        "vod_id": 109224,
        "vod_name": "三体",
        "type_name": "国产剧",
        "vod_pic": "https://...jpg",
        "vod_actor": "张鲁一, 于和伟...",
        "vod_content": "故事讲述...",
        "playlists": [
          {
            "from": "360m3u8",
            "player_name": "360专线",
            "episodes": [
              {
                "name": "第01集",
                "url": "https://vod.example.com/2023/ep1/index.m3u8"
              },
              {
                "name": "第02集",
                "url": "https://vod.example.com/2023/ep2/index.m3u8"
              }
            ]
          }
        ]
      }
    }
    ```

### 2.3 下载引擎管理 API

- **`POST /api/download/tasks`**
  - 单次最多 150 集。多次请求自动合并时传 `autoMerge: true` 和同一个 `autoMergeBatchId`，前面的请求传 `moreEpisodes: true`，最后一次传 `false`。末批和前面分集的合并关联在同一事务提交。
  - 自动合并按用户、剧名和批次号分组。同一批次内按集号升序合并，未编号的花絮等内容排在编号分集之后。
  - 请求体：
    ```json
    {
      "title": "三体",
      "sourceName": "360资源站",
      "episodes": [
        {
          "name": "第01集",
          "url": "https://vod.example.com/ep1/index.m3u8"
        }
      ]
    }
    ```
- **`GET /api/download/tasks`**
  - 获取所有任务及状态，包含 `relativePath` (如: `三体/三体 - 第01集.mp4`)。
- **`POST /api/download/tasks/:id/pause`**
  - 暂停下载。
- **`POST /api/download/tasks/:id/resume`**
  - 继续下载。
- **`DELETE /api/download/tasks/:id`**
  - Query 参数 `delete_file=true` 可连同已下载文件一并删除。
- **`POST /api/download/merge-episodes`**
  - 按用户指定顺序将已完成的分集合并为单个大视频文件。
  - `taskIds` 需要包含 2 到 500 个不同的同剧任务。`title` 省略或留空时使用首条任务的剧名，填写时须与分集一致。重复 ID 或剧名不一致会返回 HTTP 400。
  - 同一用户和剧名下，按相同顺序再次提交相同分集会复用正在执行的合并任务。更换分集或调整顺序会生成独立的输出文件。
  - 请求体：
    ```json
    {
      "title": "三体",
      "taskIds": ["id_ep1", "id_ep2", "id_ep3"],
      "outputName": "三体 - 全集合并.mp4"
    }
    ```
  - 底层基于 FFmpeg Concat Demuxer 实现无损快速拼接，并保存至剧集子目录 `downloads/{剧集名}/` 下。
- **`GET /api/download/events`** (SSE)
  - 长连接推送下载进度数据帧，包含：
    `{ "taskId": "...", "status": "downloading", "progress": 45.2, "speed": "4.5 MB/s", "downloadedSegments": 120, "totalSegments": 265 }`

### 2.4 用户注册、登录鉴权 API

- **`POST /api/auth/register`**
  - 参数：`{ "username": "...", "password": "..." }`
  - 逻辑：检验用户名与密码有效性，若 `allowRegistration` 开启，创建账号并自动签发 JWT Token（首个账号自动提升为管理员）。
- **`POST /api/auth/login`**
  - 参数：`{ "username": "...", "password": "..." }`
  - 逻辑：验证 Bcrypt 哈希，检查账号是否被封禁，签发 7 天有效期的 JWT Token。
- **`GET /api/auth/me`**
  - 请求头：`Authorization: Bearer <token>`
  - 逻辑：获取当前已登录用户的个人基础资料。
- **`PUT /api/auth/password`**
  - 参数：`{ "oldPassword": "...", "newPassword": "..." }`
  - 逻辑：修改当前账号登录密码。

### 2.5 综合运营管理 API (需要系统管理员角色权限)

- **`GET /api/admin/stats`**
  - 获取监控总览看板（注册用户数、活跃用户数、采集源在线数、任务并发数、累计视频占用体积、内存使用与协程数）。
- **`GET /api/admin/users`**
  - 获取全部注册用户列表（包含角色权限、封禁状态与注册时间）。
- **`POST /api/admin/users`**
  - 管理员手动直接添加新用户并指定角色权限。
- **`PUT /api/admin/users/:id/status`**
  - 切换用户封禁/解禁状态（`status: 1` 启用，`status: 0` 封禁）。
- **`PUT /api/admin/users/:id/role`**
  - 调整用户角色权限（`admin` 或 `user`）。
- **`PUT /api/admin/users/:id/reset-password`**
  - 管理员重置指定用户的密码。
- **`DELETE /api/admin/users/:id`**
  - 彻底注销并删除用户账号（禁止删除自身）。

---

## 3. M3U8 流媒体分片下载核心算法与流程

```mermaid
stateDiagram-v2
    [*] --> Pending: 任务加入队列
    Pending --> Downloading: 调度器获取空闲槽位
    Downloading --> Paused: 用户手动暂停
    Paused --> Downloading: 用户恢复
    Downloading --> Failed: 超过最大重试次数/解析失败
    Failed --> Downloading: 用户重试
    Downloading --> Merging: 所有 TS 分片校验完成
    Merging --> Completed: FFmpeg/TS 拼接完成
    Completed --> [*]
```

### 3.1 分片并发抓取策略
1. **M3U8 解析器**：获取 master playlist / media playlist，解析出所有 `#EXTINF` 对应分片 URL（处理相对路径补全）；若检测到 `#EXT-X-KEY:METHOD=AES-128,URI="..."`，预先同步拉取密钥。
2. **分片任务分发**：以 TS 分片序号作为切片标识，进入 `chan SegmentTask`。
3. **分片重试机制**：每个 TS 分片最大支持 3 次重试，使用指数退避算法（500ms、1000ms、2000ms），单分片写入临时缓存。
4. **合成逻辑**：
   - 如果系统检测到 `ffmpeg` 命令可用，自动生成分片清单文本，使用 `ffmpeg -f concat -safe 0 -i list.txt -c copy output.mp4` 进行无重编码的极速封装。
   - 若系统无 `ffmpeg`，直接将所有解密后的 TS 按序拼接为单个 `.ts` 视频文件。

---

## 4. 前端应用界面与交互设计

前端以响应式仪表盘设计，包含四大主要模块：

```mermaid
flowchart TD
    App[前端 App 入口] --> SearchTab[1. 聚合搜索中心]
    App --> DownloadsTab[2. 下载任务监控室]
    App --> SourcesTab[3. 采集源管理台]
    App --> SettingsTab[4. 系统全局设置]

    SearchTab --> SearchBar[搜索栏 + 快捷分类]
    SearchTab --> VideoCards[影视卡片流]
    VideoCards --> DetailDrawer[影视详情抽屉]
    DetailDrawer --> OnlinePlayer[在线 HLS 播放器]
    DetailDrawer --> EpisodeBatch[批量多选下载器]
    EpisodeBatch --> DownloadsTab
```

1. **暗黑现代视效**：深度灰/黑背景，强调色彩高亮（Emerald / Indigo 霓虹渐变），清晰展示网络吞吐与下载状态；
2. **智能在线播放**：集成 `hls.js`，用户无需下载即可在弹窗内秒开预览任何 CMS 站的 M3U8 视频流；
3. **批量下载操作**：支持“全选”、“选单集”、“反选”一键加入后台队列；
4. **采集源测速看板**：一键“全部测速”，实时显示各站点延迟（绿色 < 500ms，黄色 500~1500ms，红色 > 1500ms），支持一键禁用超时源。

---

## 5. 项目研发落地实施路线图

| 阶段 | 模块 | 关键目标与交付物 |
| :--- | :--- | :--- |
| **阶段 1** | **基础环境与配置初始化** | 创建 `backend` 与 `frontend`，从 `ziyuanzu-cms-interfaces.json` 读取初始化采集源，建立 SQLite 存储 |
| **阶段 2** | **CMS 采集与多源聚合引擎** | 实现 Go 语言高并发 MacCMS 客户端、超时控制、字段解析、多源去重与聚合检索 |
| **阶段 3** | **流媒体 M3U8 并发下载核心** | 实现 M3U8 解析器、TS 并发下载管道、AES-128 解密、无损 FFmpeg/TS 拼接以及断点续传队列 |
| **阶段 4** | **后端 Gin API 与 SSE 推送** | 完成 RESTful API（源管理、搜索、详情、下载控制）与 SSE 实时进度下发通道 |
| **阶段 5** | **React + TS + Vite 前端实现** | 搭建搜索页、多集预览播放器、下载管理监控大屏、源健康度面板及系统设置 |
| **阶段 6** | **联调测试与启动交付** | 全链路联调测试：搜索真实剧目 -> 在线试看 -> 触发分片下载 -> 生成 MP4 -> 交付文档 |
