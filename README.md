# 聚合影视资源采集与流媒体并发下载系统

基于 `ziyuanzu-cms-interfaces.json` 配置的 70+ 个全国优质 MacCMS (苹果CMS) 采集接口，开发的高并发、全网影视聚合检索、在线 HLS/M3U8 播放以及多分片视频并发下载转码系统。

---

## 🌟 核心特性与生产级优化

1. **70+ CMS 采集源高并发聚合检索 & 内存 TTL 缓存**：
   - 自动搜索优先调度响应快的采集源，每次最多选取 60 个源，同时请求最多 28 个。手动选源保留指定顺序。
   - 搜索结果分批显示，结束后按相关度排序。相同影片合并线路，优先展示响应快、清晰度高的播放源。
   - 内置 5 分钟热点内存搜索缓存与 UTF-8 BOM 自动清洗；
2. **HLS 在线流媒体秒播 & 播放器增强**：
   - 前端基于 `Hls.js` + HTML5 Video，支持免下载直接在线试看与多专线切换；
   - 支持多倍速调节（0.75x ~ 2.0x）、全屏播放模式；
   - 结合本地和云端记录恢复播放进度。切集后，上一集迟到的进度不会改变当前播放位置。
   - 自动连播功能（当前集播放结束后无缝自动播放下一集）；
3. **高性能 M3U8/MP4 双模流媒体并发下载引擎**：
   - 原生 Go 协程池多线程抓取 TS 分片（默认 8~16 协程并发）；
   - 支持 AES-128 自动密钥获取与解密；
   - 按 `maxConcurrentTasks` 控制并发数。等待重试的任务会让出位置，冷却结束后自动参与调度。
   - 服务重启后继续调度排队任务，中断的下载转为暂停。中断的本地合并需从已完成的分集重新发起。
   - 删除视频时若服务中断，重启后会根据任务记录还原视频或清理暂存文件。原路径已有新文件时会保留两份文件，并在日志中标明 `.deleting-*.part` 暂存路径。
   - 支持直链 MP4/MKV 断点续传 HTTP 下载；
   - 自动检测并集成本地 `FFmpeg` 封装为标准 `.mp4` 视频；若无 FFmpeg 则自动降级采用二进制拼接为 `.ts` 视频；
4. **实时 SSE 流式进度与网速仪表盘**：
   - 后端高频计算瞬时下载速度（KB/s、MB/s）、已下载分片数、文件大小与剩余时间预估 (ETA)；
   - 支持全局批量控制：全部暂停、全部恢复、清理已完成历史记录；
5. **综合运营管理控制台 (Admin Console，仅管理员可访问)**：
   - **权限隔离体系**：采集源站点管理与系统配置已全部移入【管理页】，仅拥有管理员角色的账号允许查看与配置；
   - **采集源站点管理**：支持批量勾选启用/停用、按启用状态与响应延迟过滤、分页展示、全量源并发测速以及自定义 CMS 源新增；
   - 测速会校验 CMS 返回的 JSON 或 XML 资源列表。错误页面、无效响应和超过 128 KiB 的测速响应会被判为不可用。更换地址后，旧地址的测速结果会被丢弃。
   - **系统配置中心**：本地下载存储根目录、并发下载限制、协程池大小、FFmpeg 自动 MP4 转封装以及新用户自主注册策略；
   - **运营监控看板**：注册用户总数、源在线率、实时下载数、已归档视频磁盘体积、Go 运行时协程与内存监控；
   - **用户权限生命周期**：用户列表检索、一键启用/禁用封号、角色提升/降级、管理员重置密码与注销删除；
6. **用户注册、登录鉴权与权限体系 (JWT + Bcrypt)**：
   - 支持多用户自助注册与安全登录，基于标准 HMAC-SHA256 JWT 与 Bcrypt 强加密存储；
   - 细粒度角色访问控制（RBAC）：系统管理员 (`admin`) 与普通用户 (`user`)，接口级越权拦截防御；
7. **生产级容器化支持**：
   - 提供多阶段优化 `Dockerfile`（内置 Alpine + FFmpeg + 时区）；
   - 提供 `docker-compose.yml` 容器编排配置，支持一键无状态/挂载持久化运行。

---

## 🏗️ 技术架构

- **后端**：
  - 核心框架：Go 1.27.3+ & Gin (`github.com/gin-gonic/gin`)
  - 数据存储：SQLite 嵌入式数据库 (`modernc.org/sqlite`，无 CGO 依赖)
  - 下载调度：自定义 WorkerPool + Queue Scheduler + M3U8 Index & Key 解密管道
- **前端**：
  - 框架：React 18 + TypeScript + Vite (带 Rollup Manual Chunks 性能拆包)
  - 样式设计：Tailwind CSS (暗黑主题与毛玻璃质感) + Lucide React 图标
  - 提示体系：全局轻量级优雅 Toast 提示
  - 播放器：`hls.js`

---

## 🚀 启动与部署指南

### 1. 本地 Windows 一键启动（最便捷）
直接双击根目录下的 `start.bat`：
👉 [`start.bat`](start.bat)

启动脚本会自动完成以下工作：
- 若 `frontend/dist` 不存在或传入 `--build`，自动执行前端依赖安装与打包（需要 Node.js/npm）；
- 检测到 Go 时**始终从源码重新编译** `server.exe`，避免运行仓库中提交的旧二进制；
- 启动后端服务并在默认浏览器中打开控制中心。

> 首次启动建议加上 `--build` 参数（或直接双击，脚本同样会按需构建）：
> ```bat
> start.bat --build
> ```
>
> **运行环境要求**：Go 1.27.3+；Node.js 22.22.2+（22.x）、24.15.0+（24.x）或 26+（仅构建与测试前端时需要）。新环境请先安装 Node.js，再执行 `cd frontend && npm ci && npm run build`。

> 可复制根目录的 `.env.example` 为 `.env` 配置首次管理员密码、可信代理网段等可选参数。留空 `ADMIN_PASSWORD` 时，首次启动会生成随机密码并输出到日志。

> **Web 访问入口**：`http://localhost:8080`
> 
> **初始默认系统管理员账号**：
> - 用户名：`admin`
> - 初始密码：首次启动时**随机生成并打印在控制台日志**中；如需自定义，请在首次启动前设置 `ADMIN_PASSWORD` 环境变量
> *(登录后可点击右上角管理菜单修改密码，并进入【管理页】进行用户与策略维护)*

### 2. 生产 Docker 一键部署（Linux / 云服务器）
```bash
# 启动生产容器
docker compose up -d

# 查看运行状态
docker compose ps
docker compose logs -f
```
访问宿主机 IP 的 `8080` 端口即可。数据文件和下载好的视频会自动持久化在宿主机的 `./data` 和 `./downloads` 目录中。

#### 反向代理部署（Nginx / Caddy / Traefik）

若在 8080 端口前放置反向代理，**请显式声明可信代理**，否则服务只能看到代理自身的 IP，登录、验证码、搜索限流会退化成全站共用一个桶（一个人触发，所有人一起 429），访问日志里的客户端 IP 也全是代理地址：

```bash
TRUSTED_PROXIES=127.0.0.1 docker compose up -d
```

`TRUSTED_PROXIES` 支持逗号分隔的 IP / CIDR（例如 `127.0.0.1,172.18.0.0/16`）；同机反代填 `127.0.0.1` 即可，容器网络按实际网段填写。未配置时启动日志会打印提示。

上游 HTTPS 证书默认严格校验。只有已确认来源证书配置异常且接受连接被中间人拦截风险时，才设置 `ALLOW_INSECURE_TLS=true` 启用兼容回退；需要临时关闭回退时可设置 `DISABLE_TLS_FALLBACK=true`。

### 3. 前端独立开发模式
```bash
cd frontend
npm run dev
```
开发服务器地址：`http://localhost:5173`（自动代理 API 至 `8080` 后端）。

---

## 📁 目录结构

```
ziyuan/
├── backend/                  # Go Gin 后端服务
│   ├── cmd/server/main.go    # 后端程序入口 (含平滑退出信号处理)
│   ├── internal/
│   │   ├── api/              # RESTful API 路由与 SSE 控制器
│   │   ├── crawler/          # MacCMS 客户端、多源聚合、内存缓存与测速
│   │   ├── downloader/       # M3U8/MP4 双模下载器、任务队列与FFmpeg合并
│   │   ├── model/            # 数据结构实体定义
│   │   └── storage/          # SQLite 数据库存储层 (自动导入源配置)
│   ├── data/ziyuan.db        # SQLite 数据库文件
│   └── server.exe            # Windows 本地构建生成的后端程序
├── frontend/                 # React + TypeScript + Vite 前端
│   ├── src/
│   │   ├── components/       # 增强播放器、Toast、卡片、批量下载弹窗
│   │   ├── pages/            # 检索页(含历史与分类)、下载中心、源管理、设置
│   │   ├── services/         # API 请求客户端与 SSE 订阅
│   │   └── types/            # TypeScript 契约模型
│   └── dist/                 # 编译完成的前端生产构建产物
├── docs/                     # 架构与开发设计文档
│   ├── architecture.md       # 系统总体架构设计
│   └── development.md        # 详细开发实施文档
├── ziyuanzu-cms-interfaces.json # 原始 70+ CMS 接口配置文件
├── Dockerfile                # 多阶段生产环境容器镜像文件
├── docker-compose.yml        # 生产容器编排文件
├── start.bat                 # Windows 一键启动脚本
└── README.md
```

项目优化的问题清单、处理顺序和验收结果见 [优化审计](docs/optimization-audit.md)。
