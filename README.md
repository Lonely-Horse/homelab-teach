# homelab-teach

自托管的单文件 HTML 课件站：把 teach skill 产出的课件存进 SQLite，按课程文件夹组织，公开只读浏览，管理员在后台维护。

- 后端：Go 1.25 标准库 + `modernc.org/sqlite`（纯 Go，无 cgo）+ 官方 `modelcontextprotocol/go-sdk`（MCP）
- 前端：原生 HTML/CSS/JS，`go:embed` 打进二进制，无模板引擎、无构建步骤
- 部署：单二进制或 Docker Compose，SQLite 单文件，备份就是一次 `VACUUM INTO`
- 双通道写入：人走浏览器后台（cookie 会话），AI 走 MCP（scoped Bearer token），两条通道共用同一套数据库和可见性规则

定位：个人 / 单管理员的学习课件站，不是多租户 SaaS。优先可读、可维护、可回滚，不追求云原生全家桶。

当前状态：本地已跑通；Docker 镜像已在本机构建，并以 UID 1000 用临时数据卷做过容器冒烟（healthz 200）；MCP 端点、令牌限流、`pages.source` 覆盖保护已在真实服务上实测；10 个 MCP 工具用 `/` 根 token 做过「上传 → 改名 → 移动 → 检索 → 改可见性 → 删除」整链路冒烟；按单用户、低并发设计，未做多用户与公网压测。

设计依据是两份本地文档：`homelab-teach 需求文档.md` 与 `homelab-teach 接口文档.md`（v1.0）。实现过程中有三处接口扩展和一处部署调整，另加了一条 MCP 通道（官方文档里没有），见 [§9](#9-与接口文档的差异)。

---

## 1. 它能做什么

**公开侧（只读）**

- 首页 / 课件 / 个人三个视图
- 课程树按文件夹展开，只显示对匿名访问者可见的内容
- 课件列表、标题与正文全文搜索（LIKE，不是 FTS5）
- 单文件 HTML 课件直接渲染，支持内联 `<script>` 与样式（导入会忽略 css/js/图片等非 HTML 文件，课件请把资源全部内联）
- 私有课件默认 404；后台生成的签名 URL 可在 5 分钟内打开

**管理侧（单管理员）**

- 文件夹：新建、改名、拖拽移动、上移/下移、三态可见性（公开 / 私有 / 继承）、递归删除
- 课件：上传（单文件 ≤ 8MB）、批量导入目录（整批 ≤ 200MB）、改标题、拖拽移动、预览、删除
- 站点页面：首页与个人页的标题/正文编辑
- 会话：查看活跃会话、踢掉单个或全部其他会话
- 备份：一键 `VACUUM INTO` 生成一致性快照

**AI 侧（MCP，可选）**

- 客户端用 scoped Bearer token 连接 `/mcp`（或老客户端的 `/sse`），不需要管理员密码
- 能做的：列目录、确保目录存在、上传/批量上传 `.html`、列课件元数据、全子树检索、删除/改名/移动 **自己写的** 课件、改 **自己建的** 目录可见性
- 不能做的：读课件正文、改/删/移 `source=admin` 的课件、改 admin 目录的可见性、碰 token 根目录之外的内容
- 新目录默认显式私有；`admin` 课件对 AI 只读；按 token 限速与每日配额

**交互特点**

- 后台没有原生 `alert` / `confirm` / `prompt` / `window.open`
- 新建与改名是行内输入框，回车提交、Esc 取消
- 移动靠拖拽：把课件或文件夹拖到左侧目标文件夹
- 删除是两段式：第一次点变「确认删除」，4 秒内再点才执行

---

## 2. 快速开始

三条路，按场景选一条，都不用改代码：

**A. 本机跑起来（30 秒，仓库里凭证已填）**

```bash
cd ~/go_learn/homelab-teach
go run . -dev
```

- 外壳：<http://localhost:4399/>　后台：<http://localhost:4399/admin/>
- 健康检查：`curl -s http://localhost:4399/healthz`
- 数据落在 `./data/app.db`，Ctrl+C 停止
- 换过密码或第一次部署，先做 [2.2](#22-生成管理员凭证只需一次)

**B. Docker 常态部署（ser7 构建 → mp9 运行）**

```bash
# ser7
cd ~/go_learn/homelab-teach && docker compose build && docker compose push

# mp9
cd ~/server/homelab-teach && docker compose pull && docker compose up -d
curl -s http://100.64.0.1:4399/healthz        # 期望 200
```

只在本机跑：`BIND_IP=127.0.0.1 docker compose up -d`。永远不要设 `0.0.0.0`，细节见 [2.4](#24-docker-部署)。

**C. 只接 MCP（服务已经在跑）**

```bash
docker compose exec homelab-teach ./homelab-teach \
  -db /data/app.db \
  -mcp-token-create root-rw \
  -mcp-token-scopes 'folders:read,folders:create,folders:write,lessons:read,lessons:write,lessons:manage' \
  -mcp-token-root /
```

明文只打印一次。客户端填 `https://teach.lonelyhorse.top/mcp` + `Authorization: Bearer hlteach_mcp_...`，详见 [2.7](#27-mcp-客户端接入)。

**升级后验收（4 条，1 分钟）**

```bash
curl -s -o /dev/null -w '%{http_code}\n' http://100.64.0.1:4399/healthz   # 1. 200
sqlite3 data/app.db 'PRAGMA user_version;'                                # 2. 期望 4（没装 sqlite3 可跳过）
docker compose exec homelab-teach ./homelab-teach -db /data/app.db -mcp-token-list
# 3. 新 token 的 SCOPES 列是 6 个；老 token 只有 4 个，需要重建
# 4. 让客户端 tools/list，应看到 10 个工具
```

### 2.1 环境要求

- Go 1.25+（`go.mod` 声明 `go 1.25.0`）
- 可选：Docker + Docker Compose

### 2.2 生成管理员凭证（只需一次）

凭证硬编码在 `internal/config/config.go`，不经过数据库、不经过任何路由。

```bash
cd ~/go_learn/homelab-teach
go run . -hash
```

输入密码后，把输出的 `const` 块粘贴进 `internal/config/config.go`，替换原来的 `adminSalt` / `adminHash` / `adminIters` / `pwdSecret`。

建议：密码 ≥ 20 位随机串，或把 `adminIters` 提到 ≥ 1,000,000。`salt/hash` 会随源码进入版本库，安全性完全依赖密码强度与迭代次数。

> 当前仓库里的凭证已经填好；只有换密码或重新部署时才需要再跑一次。

### 2.3 本地运行

```bash
go run . -dev
```

`-dev` 做两件事：把站点 Origin 设为 `http://localhost:<addr 的端口>`（默认 `http://localhost:4399`），并关闭 cookie 的 `Secure`。

打开：

- 外壳：<http://localhost:4399/>
- 后台：<http://localhost:4399/admin/>
- 课件：`http://localhost:4399/f/{folder_id}/{filename}`

端口被占用时：

```bash
go run . -dev -addr 127.0.0.1:18080
```

换端口后 Origin 会跟着变成 `http://localhost:18080`，不用改代码。

### 2.4 Docker 部署

和 homelab-blog 一样：ser7 构建并推 registry，mp9 只拉取运行。

```bash
# 1. ser7：构建并推送
cd ~/go_learn/homelab-teach
docker compose build
docker compose push

# 2. mp9：拉取并启动（docker-compose.yml 同步到 mp9）
cd ~/server/homelab-teach
docker compose pull
docker compose up -d
docker compose logs -f
```

镜像默认以 `UID=1000 / GID=1000` 运行（mp9 的 `lonelyhorse`），`./data` 归 1000 就能直接写，不需要 `sudo chown`。`data/` 挂到容器内 `/data`。

如果宿主机用户不是 1000，构建时覆盖：

```bash
docker build --build-arg UID=$(id -u) --build-arg GID=$(id -g) \
  -t 100.64.0.4:5000/homelab-teach:latest .
```

Compose 默认值（与 `docker-compose.yml` 一致）：

| 项 | 默认 |
|---|---|
| 宿主机发布 | `${BIND_IP:-100.64.0.1}:4399`（默认 mp9 的 Tailscale 地址） |
| 容器内监听 | `0.0.0.0:4399`（端口映射需要） |
| 数据卷 | `./data:/data` |
| 运行用户 | `1000:1000`（appuser） |
| 环境 | `TZ=Asia/Shanghai` |
| 权限 | `no-new-privileges`、`cap_drop: ALL` |
| 日志 | json-file，10MB × 3 |
| 健康检查 | 每 30s `wget -q -O /dev/null http://127.0.0.1:4399/healthz`，连续 3 次失败标记 unhealthy |
| 停止宽限 | 15s（应用自身优雅关闭超时 10s） |

默认发布到 mp9 的 Tailscale 地址，不经过公网；Nginx 在另一台机器时也能直连。镜像本身也内置同样的 `HEALTHCHECK`，单独 `docker run` 时也会报告 healthy。只在本机跑（或在 VPS 上只给本机 Nginx 反代）时：

```bash
BIND_IP=127.0.0.1 docker compose up -d
```

不要设成 `0.0.0.0`。首次构建需要拉取 `golang:1.25-alpine` 与 `alpine:3.24`。

### 2.5 数据库没写权限怎么办

容器里的 UID 和 `data/` 的属主必须一致。先看两边：

```bash
docker compose exec homelab-teach id
ls -ldn data
```

默认都应该是 `1000:1000`（mp9）。不一致时：

- `data/` 里已有旧文件属于别的 UID：`sudo chown -R 1000:1000 data`
- 宿主机用户不是 1000：构建时加 `--build-arg UID=$(id -u) --build-arg GID=$(id -g)`
- 改完必须重新 build → push → mp9 pull，`restart` 不会换镜像

### 2.6 反向代理（示例）

TLS 在 VPS/Nginx 终止。用 `upstream` 收敛一个后端地址，三个 location 共用：

- Nginx 在 VPS：`100.64.0.1:4399`（mp9 的 Tailscale 地址）
- Nginx 和容器同在 mp9：`127.0.0.1:4399`

端口以 `docker-compose.yml` 实际发布为准（本仓库是 `4399`）。线上如果写的是别的端口（比如中间还有一层端口转发），按实际链路填，别直接照抄。

`upstream` 必须放在 `http` 上下文（和 `server` 同级），一般就是 `/etc/nginx/conf.d/teach.conf` 里 `server` 块的上面。已有 `server` 块的话只合并 location，不要贴第二份。

```nginx
upstream teach_backend {
    server 100.64.0.1:4399;   # 同在 mp9 时改成 127.0.0.1:4399
}

server {
    listen 443 ssl http2;
    server_name teach.lonelyhorse.top;

    client_max_body_size 210m;   # 批量导入上限 200MB，覆盖所有 location

    # MCP：Streamable HTTP（POST/GET/DELETE /mcp）
    location ^~ /mcp {
        proxy_pass http://teach_backend;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header Connection "";
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        proxy_buffering off;          # 流式响应不能缓冲
        proxy_cache off;
        gzip off;                     # 不能让压缩层攒数据
        proxy_read_timeout 1h;        # GET /mcp 的 SSE 流
        proxy_send_timeout 1h;
        client_max_body_size 40m;     # MCP 单批上限 32MB，留余量
    }

    # 老客户端：HTTP+SSE。GET /sse 建流，POST /sse?sessionid=... 回传消息
    location ^~ /sse {
        proxy_pass http://teach_backend;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header Connection "";
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        proxy_buffering off;
        proxy_cache off;
        gzip off;
        proxy_read_timeout 1h;
        proxy_send_timeout 1h;
    }

    location / {
        proxy_pass http://teach_backend;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

改完先 `nginx -t`，再 `systemctl reload nginx`（reload 不断开现有连接）。

三个容易踩的点：

- **不要清 Authorization**：`proxy_set_header Authorization ...` 或某些模板里的 `proxy_set_header Authorization "";` 会让所有 MCP 请求变 401。
- **不要给 `/mcp` 加 `auth_basic` / `limit_req`**：应用已按 token 限速；再加一层 IP 限速会让同一个 NAT 后的多个客户端互相挤掉。若全局配了 `limit_req`，用 `limit_req off;`（或单独 zone）把它从 `/mcp` 排除。
- **`^~` 要保留**：否则被子路径的正则 location（静态资源之类）抢走。`/sse` 的 POST 也走 `?sessionid=` 同一路径，不需要额外 location。

如果站点前面还有 Cloudflare 且开了橙云，SSE 可能被边缘节点缓冲或超时；MCP 这条域名建议灰云（DNS only），或者让它直连 VPS。

建议传 `Host`（或 `X-Forwarded-Host`）：登录与写操作的 Origin 校验会拿它和请求的 `Origin` 对比；反代改写 Host 时，`siteOrigin` 仍可作为兜底。

`Authorization` 头默认会被透传，不要用 `proxy_set_header Authorization ...` 覆盖它；MCP token 就靠这个头。

### 2.7 MCP 客户端接入

MCP 是给 AI 客户端用的第二条写入通道：它只认 Bearer token，不认管理员 cookie，也不需要管理员密码。

```bash
# 本地先编译出二进制（或把下面的 ./homelab-teach 换成 go run .）
go build -o homelab-teach .

# 创建 token（明文只打印一次）
./homelab-teach -db ./data/app.db -mcp-token-create rikkahub

# 默认 root 是私有目录 AI-Inbox；指定其它根目录也行，不存在会自动建
./homelab-teach -db ./data/app.db -mcp-token-create dsh -mcp-token-root 课程/Go

# 查看 / 撤销
./homelab-teach -db ./data/app.db -mcp-token-list
./homelab-teach -db ./data/app.db -mcp-token-revoke <id 或唯一前缀>
```

Docker 部署里没有宿主机上的 `./homelab-teach`，进容器执行同一套命令（`/data` 就是挂载卷，服务运行中也能安全读写）：

```bash
docker compose exec homelab-teach ./homelab-teach -db /data/app.db -mcp-token-create rikkahub
docker compose exec homelab-teach ./homelab-teach -db /data/app.db -mcp-token-list
```

`-db` 必须写容器内的 `/data/app.db`，不要写宿主机的 `./data/app.db`。token 明文只在创建时打印一次，之后库里只有 sha256，丢了只能重建。

客户端配置（RikkaHub、DSH、Claude Desktop 的 remote MCP 等通用写法）：

| 项 | 值 |
|---|---|
| 传输 | Streamable HTTP（老客户端选 HTTP+SSE） |
| URL | `https://teach.lonelyhorse.top/mcp`（老客户端 `/sse`） |
| Header | `Authorization: Bearer hlteach_mcp_...` |

Token 的语义：

- `scopes` 六个：`folders:read`、`folders:create`、`folders:write`、`lessons:read`、`lessons:write`、`lessons:manage`
- `folders:write` 只允许改 **MCP 自己建的目录** 的可见性；`lessons:manage` 允许删除/改名/移动 **`source=mcp`** 的课件
- `root_folder_id`：所有路径都相对这个根目录，越界路径（`..`、绝对路径）直接拒绝
- 有 `expires_at`，到期自动失效；撤销后立即 401
- 新建目录默认**显式私有**（`is_public=0`，不继承父级）；要让 AI 传的课件公开展示，用 `set_folder_visibility` 改成 `public`，或由你手动改
- 上传时路径不存在会**自动建**（需要 `folders:create`），建的目录会出现在返回的 `created_folders` 里；目录已存在时只要求 `lessons:write`
- 同名课件：只能覆盖 `source=mcp`（AI 自己写的）；撞上 `source=admin` 的课件会直接报错，需要你删掉或改名后它才能写
- 限速：每个 token 60 次/分钟（突发 30），每天请求体总量 1GiB，超限 429 + `Retry-After`

可用工具（10 个）：

| 工具 | scope | 作用 |
|---|---|---|
| `list_folders` | `folders:read` | 列出 token 根目录下的目录树 |
| `list_lessons` | `lessons:read` | 列出某个目录的课件元数据（含 `source`） |
| `search_lessons` | `lessons:read` | 在 token 根子树内按文件名/标题/正文检索，只返回元数据 |
| `ensure_folder` | `folders:create` | 创建目录（已存在则复用） |
| `upload_lesson` | `lessons:write` | 上传单个 HTML |
| `upload_lessons` | `lessons:write` | 批量上传 |
| `delete_lesson` | `lessons:manage` | 删除课件（仅 `source=mcp`） |
| `rename_lesson` | `lessons:manage` | 同目录改名（仅 `source=mcp`） |
| `move_lesson` | `lessons:manage` | 移动到另一目录（仅 `source=mcp`） |
| `set_folder_visibility` | `folders:write` | 改目录可见性（仅 MCP 建的目录，且子树内没有 admin 课件） |

**AI 能改什么、不能改什么**：所有课件都能被 `list_lessons` / `search_lessons` 发现并检索到，返回里带 `source`。但只有 `source=mcp` 的课件能被覆盖、改名、移动、删除；`source=admin` 的课件对 MCP 是**只读**的。这条规则不看你当初用哪个 token 传的——同 root 下有 `lessons:manage` 的 token 都能管。

**多文件课件怎么放**：一个目录里有多个 HTML 时，用 `upload_lessons` 一次调用传整批（`folder_path` + `files[]`）。整批在一个 SQLite 事务里写入：任何一篇校验失败、超限或写库出错，整批回滚，目录也不会留下。批内同名文件直接拒绝，不会让后一个静默覆盖前一个。上限 50 个文件、单篇 8MB、整批 32MB。

它不是上传文件夹，也不支持 CSS/JS/图片等资源文件——`pages` 表只存单个 HTML。

重试是安全的：同目录同内容会返回 `skipped`，不会产生重复页面。

**让它放对位置**：token 的视野只有自己的根目录。你手动建的目录必须在 `-mcp-token-root` 指定的子树内，否则 AI 看不到也写不进去。目标目录在别处时，要么在根目录下重建，要么重新建一个 root 指过去的 token。

---

## 3. 命令行参数

| 参数 | 默认 | 说明 |
|---|---|---|
| `-addr` | `127.0.0.1:4399` | 监听地址 |
| `-db` | `./data/app.db` | SQLite 文件路径 |
| `-dev` | `false` | 开发模式：Origin 用 `http://localhost:<port>`，cookie 不设 `Secure` |
| `-hash` | `false` | 生成管理员凭证常量后退出 |
| `-mcp-token-create` | 空 | 创建 MCP token（值为名称），明文打印一次后退出 |
| `-mcp-token-scopes` | 全部 6 个 scope | 逗号或空格分隔 |
| `-mcp-token-root` | `AI-Inbox` | token 根目录，相对站点根，不存在自动创建为私有 |
| `-mcp-token-days` | `90` | token 有效天数 |
| `-mcp-token-list` | `false` | 列出 token |
| `-mcp-token-revoke` | 空 | 按 id 或唯一 id 前缀撤销 |

域名不在参数里：生产值写死在 `internal/config/config.go` 的 `siteOrigin`，改完要重新编译/构建镜像。

---

## 4. 代码结构

```
.
├── main.go                    启动、flag 解析、-hash、优雅关闭
├── internal/
│   ├── config/
│   │   └── config.go          凭证常量、siteOrigin、flag 校验、PBKDF2 生成
│   ├── db/
│   │   ├── db.go              打开 SQLite、PRAGMA、按版本迁移（v1 建站、v2 mcp_tokens、v3 pages.source、v4 folders.source）
│   │   ├── folders.go         文件夹 CRUD、递归删除、可见性继承算法
│   │   ├── pages.go           课件 CRUD、搜索候选、按 SHA 去重
│   │   ├── sessions.go        会话创建/续期/删除/列表
│   │   ├── mcp_tokens.go      MCP token 存取、撤销、AI-Inbox 创建
│   │   ├── site.go            首页/个人页读写
│   │   └── backup.go          VACUUM INTO 备份
│   ├── auth/
│   │   ├── auth.go            PBKDF2 校验、cookie、会话续期
│   │   ├── mcp.go             MCP token 生成/哈希/scopes 解析
│   │   └── ratelimit.go       IP 失败锁定 + 全局限速
│   ├── content/
│   │   └── content.go         <title> 抽取、正文纯文本化、HTML 最低校验
│   └── server/
│       ├── server.go          路由、中间件、安全头、Host/Origin/限流辅助
│       ├── mcp.go             MCP 端点、Bearer 校验、路径解析
│       ├── mcp_tools.go       MCP 十个工具的实现（读写/搜索/管理）
│       ├── mcp_limit.go       MCP 按 token 的令牌桶 + 每日字节配额
│       ├── public.go          公开树、列表、搜索、站点页面
│       ├── courseware.go      /f/ 课件读取、签名 URL 校验
│       ├── auth_handlers.go   登录/登出
│       ├── admin.go           /admin/api 路由分发、方法守卫
│       ├── admin_folders.go   文件夹管理接口
│       ├── admin_pages.go     课件上传/列表/修改/删除/预览
│       ├── admin_import.go    流式 multipart 目录导入
│       ├── admin_site.go      站点页面管理
│       ├── admin_backup.go    备份接口
│       ├── admin_sessions.go  会话管理接口
│       ├── json.go            JSON 响应与错误格式
│       ├── mcp_test.go        MCP 集成测试（SDK 客户端 + 临时 SQLite）
│       ├── mcp_limit_test.go  令牌桶与每日配额单测
│       └── server_test.go     端到端集成测试（httptest + 临时 SQLite）
├── web/
│   ├── index.html             公开外壳
│   ├── admin.html             管理后台
│   ├── login.html             登录页
│   ├── 404.html               404 页
│   ├── app.js                 公开：树、搜索、课件 iframe
│   ├── admin.js               后台：行内编辑、拖拽、两段式删除
│   ├── app.css                全站样式（含亮/暗主题）
│   └── favicon.svg
├── Dockerfile
├── docker-compose.yml
├── go.mod / go.sum
└── README.md
```

分层原则：`server` 只做 HTTP 与参数校验，`db` 只做 SQL，`auth` 只做密码/会话，`content` 只做 HTML 文本抽取。没有 ORM，没有依赖注入框架。

### 4.1 设计取舍

| 选择 | 原因 | 代价 |
|---|---|---|
| Go 标准库 + `net/http` | 路由简单、依赖少、单二进制 | 没有框架的中间件生态，路由要自己写 |
| `modernc.org/sqlite`（纯 Go） | 无 cgo，`CGO_ENABLED=0` 直接交叉编译 | 比 cgo 版慢一些，但单用户足够 |
| SQLite + WAL + 单连接 | 单文件、备份简单、写入串行化 | 不适合高并发写入 |
| 不用 FTS5 | 数据量小，`LIKE` 够用，少一个依赖 | 课件多了搜索会变慢 |
| 无应用级后台任务 / 定时器 | 行为可预测，退出干净 | 备份、导入都在请求内同步完成 |
| 原生前端 + `go:embed` | 无 Node、无构建链，改完直接编译 | 没有组件化，DOM 代码偏长 |
| 单管理员 + 源码凭证 | 不需要用户表、注册、权限系统 | 换密码要重新编译 |
| 官方 MCP Go SDK，而不是手写 JSON-RPC | 协议版本、SSE 分帧、会话管理由 SDK 维护 | 多一个依赖；传输细节受 SDK 约束 |
| 单域名 | 部署简单，不用第二个证书 | 课件与后台同源，见 §7 |

---

## 5. 它是怎么工作的

### 5.1 请求路由

所有请求先过中间件：panic 恢复 → 访问日志 → 分流（MCP 或人类路由）。

**MCP 分流**：路径为 `/mcp`、`/mcp/*`、`/sse`、`/sse/*` 的请求在方法守卫之前就被截走，交给 MCP 的 Bearer 中间件和令牌桶。这条轨道需要 `POST`（Streamable HTTP）和 `DELETE`（结束会话），所以**不受**下面的方法守卫约束；安全头仍由 `setAppHeaders` 统一设置。SSE 会长期挂起，只对这条轨道清掉 `WriteTimeout`。

**方法守卫**（人类路由）只放行两类请求：

- `GET` / `HEAD`
- 路径以 `/admin/` 开头的请求（具体方法再由各 handler 校验）

其他方法一律 `405`。也就是说，公开接口天然只读，人类写操作只能从后台走；MCP 的写权限完全由 token scope 决定。

| 路径 | 作用 |
|---|---|
| `/`、`/static/*` | 公开外壳与静态资源（embed） |
| `/api/tree` | 公开课程树（只含可见文件夹） |
| `/api/pages?folder_id=` | 公开课件列表 |
| `/api/search?q=` | 公开搜索（最多 50 条，只搜公开内容） |
| `/api/site/{home\|about}` | 首页/个人页 |
| `/healthz` | `SELECT 1` 健康检查 |
| `/f/{folder_id}/{filename}` | 课件正文；私有内容必须带签名参数 |
| `/admin/login`、`/admin/logout` | 登录/登出 |
| `/admin/` | 后台页面 |
| `/admin/preview/{id}` | 后台预览跳转（303 到签名 URL） |
| `/admin/api/*` | 管理接口，全部需要会话 |
| `/mcp` | MCP Streamable HTTP（Bearer token，不走 `guard`） |
| `/sse` | MCP HTTP+SSE，老客户端兼容（Bearer token，不走 `guard`） |

### 5.2 数据模型

```
folders(id, parent_id, name, is_public, sort, source)
pages(id, folder_id, filename, title, html, body_text, size, sha256, sort, source, created_at, updated_at)
sessions(id, created_at, renewed_at, pwd_fp, ip, ua)
site_pages(slug, title, body, updated_at)
mcp_tokens(id, name, token_hash, prefix, scopes, root_folder_id, created_at, last_used_at, expires_at, revoked_at)
```

- 根文件夹固定 `id=1`、`name=_root`、`is_public=0`，不可删除/修改。
- 课件 ID 是随机 base32 字符串，不暴露自增序号。
- `sha256` 用于同一文件夹内的重复上传判定：内容相同则 `skipped`，不同则覆盖（能否覆盖还看 `source`，见 §5.5）。
- `pages.source` 记录最后写入者：`admin`（后台/批量导入）或 `mcp`（AI），决定覆盖/删除/改名/移动权限；v3 迁移时老课件全部记为 `admin`。
- `folders.source` 记录目录创建者：`admin`（后台/批量导入/建站时的 `_root`）或 `mcp`（MCP 或 CLI 创建）。决定 AI 能否改它的可见性；v4 迁移时老目录全部记为 `admin`。
- `body_text` 是去掉 `<script>`、`<style>`、注释和标签后的纯文本，只用于搜索与摘要，不参与渲染。
- `mcp_tokens.token_hash` 是 token 明文的 sha256，库里不存明文；`prefix` 只用于后台/CLI 辨认；`root_folder_id` 外键指向允许操作的最上层目录。

### 5.3 可见性：三态继承

`folders.is_public`：

| 值 | 含义 |
|---|---|
| `1` | 公开 |
| `0` | 私有 |
| `NULL` | 继承父级 |

解析时从当前文件夹向上找，第一个非 `NULL` 的值就是结果；根节点是 `0`，保证循环一定终止、默认私有。

公开树只返回解析为公开的文件夹。私有课件即使知道 `/f/{id}/{filename}` 也返回 404，除非带上有效签名。

### 5.4 签名预览

后台点「预览」→ `GET /admin/preview/{id}` → 服务端生成：

```
/f/{folder_id}/{filename}?e={exp}&t={hmac}
```

- 有效期 5 分钟
- `t = hex(HMAC-SHA256(pwdSecret, "{folder_id}/{filename}|{exp}"))`
- 校验用 `hmac.Equal`，过期或签名不对都是 404
- 签名 URL 不依赖会话，适合从后台跳到新标签页打开

### 5.5 上传与导入

上传：

1. `multipart` 解析，单文件上限 8MB
2. 校验 UTF-8、文件名、最低 HTML 结构（含 `<html` 或 `<!doctype`）
3. 抽取 `<title>`（缺失时用文件名）、正文纯文本、SHA-256
4. 同文件夹同文件名：内容相同跳过；内容不同时先看 `source`——admin 可以覆盖任何页面（覆盖后归属变成 `admin`），MCP 只能覆盖 `source=mcp` 的页面，撞上 `admin` 页面直接报错
5. 同文件夹不同文件名但 SHA 相同：也跳过（避免重复课件）

批量导入：

- 整批上限 200MB，流式读取，不把整批塞进内存
- 读取 `webkitRelativePath`，按目录自动创建文件夹（`is_public=NULL`，即继承父级）
- 非 HTML 文件记入 `ignored`，坏文件记入 `errors`，不影响其他文件
- 整个过程在一个事务里；致命错误会回滚

MCP 上传走同一套 `ingestPage`，差别只有两点：`source=mcp`，以及路径不存在时自动创建**显式私有**（`is_public=0`）、`source=mcp` 的目录。所以 AI 新建的目录不会因为父级公开就意外公开。

MCP 的管理动作（`delete_lesson` / `rename_lesson` / `move_lesson`）都走同一道闸门：先按 `folder_path + filename` 定位，再检查 `pages.source == mcp`，不是就拒绝。改名和移动还会先查目标目录里有没有同名文件，撞名直接报错而不是静默覆盖。

`set_folder_visibility` 有三层限制：目录必须是 `folders.source=mcp`；子树里不能有 `source=admin` 的课件；站点根 `/`（`folders.source=admin`）永远拒绝。第二条是为了避免 AI 把一个"顺便放了人工课件"的目录整个公开。

### 5.6 认证与会话

- 密码：PBKDF2-HMAC-SHA256，默认 600,000 次迭代，32 字节 salt/hash，常量时间比较
- Cookie：`sid`，`HttpOnly`、`SameSite=Lax`、生产环境 `Secure`，有效期 7 天
- 续期：每 24 小时续一次；7 天不活跃失效
- 密码指纹：`hex(sha256(adminSalt字符串 + adminHash字符串))[:16]` 写进会话；换密码后旧会话自动失效
- 登录限流：单 IP 连续失败 5 次锁 15 分钟；全局 60 次/分钟
- 写操作 Origin 校验：优先看 `Sec-Fetch-Site`，没有则比较 Origin 与请求 Host / `X-Forwarded-Host` / `siteOrigin`

MCP 认证（与人类会话完全隔离）：

- 只认 `Authorization: Bearer hlteach_mcp_...`，管理员 cookie 拿到 MCP 端点是 401
- 每个请求都按 sha256 查库 + 校验过期/撤销，不是会话级缓存，撤销立即生效
- `scopes` 六个：`folders:read`、`folders:create`、`folders:write`、`lessons:read`、`lessons:write`、`lessons:manage`
- `root_folder_id` 限定视野：所有路径都相对它解析，接口不接受 `folder_id`，从设计上避免越权访问别的子树
- 限流按 token id 记账：60 次/分钟、突发 30、每 UTC 日请求体 1GiB；超限 `429` + `Retry-After`
- `last_used_at` 最多每 5 分钟更新一次，避免每个请求都写库

### 5.7 前端

- `web/` 通过 `//go:embed web` 打进二进制，服务端不做模板渲染
- 公开页与后台共用 `app.css`，支持亮/暗/跟随系统
- 后台无原生对话框：行内输入、拖拽移动、两段式删除
- 预览用普通 `<a target="_blank">`，避免 `window.open` 被浏览器拦截

### 5.8 备份与退出

- 备份：`VACUUM INTO '<dataDir>/backups/app-YYYY-MM-DD-HHMMSS.db'`，同步执行，不覆盖已有文件
- 退出：收到 SIGINT/SIGTERM 后用 10 秒超时优雅关闭 HTTP 服务并关闭数据库
- 日志：`slog` JSON，输出方法、路径、状态码、耗时、IP

---

## 6. 数据库与可靠性

- DSN 固化三个 PRAGMA：`journal_mode=WAL`、`foreign_keys=1`、`busy_timeout=5000`
- `SetMaxOpenConns(1)`：单连接串行化，避免 SQLite 写锁竞争
- 迁移用 `PRAGMA user_version`，整个迁移在一个事务里；数据库版本高于程序版本时拒绝启动。当前 `schemaVersion=4`：v1 建站，v2 加 `mcp_tokens`，v3 加 `pages.source`，v4 加 `folders.source`
- 删除文件夹用递归 CTE 收集后代，先删课件、再按深度倒序删文件夹，单事务完成
- MCP 批量上传同样单事务：任何一篇失败，整批页面和自动建的目录一起回滚

---

## 7. 安全边界

这个项目是**单管理员、单域名**部署，安全模型按这个前提设计：

1. 后台 cookie 是 `HttpOnly + SameSite=Lax + Secure`，JS 读不到 token。
2. 公开接口只读，写操作全部在 `/admin/` 下并要求会话。
3. 私有课件靠 HMAC 签名 URL 放行，5 分钟过期。
4. 登录有 IP 锁定和全局速率限制。
5. 应用默认只监听 `127.0.0.1`；Docker Compose 默认只发布到 mp9 的 Tailscale 地址（`100.64.0.1`），不经过公网。
6. 响应头带 `X-Content-Type-Options: nosniff`、`X-Robots-Tag: noindex`、`frame-ancestors`。
7. MCP 走独立 scoped token（`hlteach_mcp_...`）：数据库只存 sha256，可过期、可撤销、可限定根目录；管理员 cookie 不能当 MCP 凭证。
8. MCP 按 token 限速：60 次/分钟（突发 30），每 UTC 日请求体上限 1GiB，超限返回 429 + `Retry-After`。计数在内存里，重启清零。
9. MCP 不能覆盖/删除/改名/移动人上传的课件：`pages.source` 记录 `admin`/`mcp`，AI 动 `admin` 页面会被拒绝；admin 覆盖 AI 页面后归属变回 `admin`。迁移 v3 时老课件全部记为 `admin`，所以升级后 AI 无法直接操作任何历史课件。
10. MCP 不能改人建目录的可见性：`folders.source` 记录 `admin`/`mcp`，且子树里有 admin 课件时也拒绝公开，防止把人工内容一起放出去。
11. 每日字节配额：有 `Content-Length` 时先预扣；chunked 请求按实际读取字节在请求结束后补记账，所以最多超一个请求的量。

**必须知道的取舍**：当前是单域名，课件和后台同源。课件是任意 HTML + JS，课件里的脚本可以带着你的会话调用 `/admin/api/*`。所以：

- 只上传你自己信任的课件（自己写的、teach skill 生成的、review 过的）
- **AI 通过 MCP 上传的内容同样适用这条**：token 限定了它能写哪个子树，但内容仍然落在同源下。默认根目录 `AI-Inbox` 是私有的，先审再公开
- 不要把来源不明的 HTML 直接扔进来
- 如果想彻底隔离，有两条路：把代码改回按 Host 分流的独立课件域名，或给 `/f/` 加 `CSP: sandbox`（课件会失去 localStorage/cookie）

---

## 8. API 一览

公开：

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/tree` | 公开课程树 |
| GET | `/api/pages?folder_id=` | 公开课件列表 |
| GET | `/api/search?q=` | 公开搜索 |
| GET | `/api/site/{home\|about}` | 站点页面 |
| GET | `/f/{folder_id}/{filename}` | 课件（私有需签名） |
| GET | `/healthz` | 健康检查 |

管理（需要会话）：

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/admin/login` | 表单登录 |
| POST | `/admin/logout` | 登出 |
| GET | `/admin/api/tree` | 全部文件夹（含私有） |
| POST | `/admin/api/folders` | 新建文件夹 |
| PATCH/DELETE | `/admin/api/folders/{id}` | 改名/移动/可见性/删除 |
| GET | `/admin/api/pages?folder_id=` | 管理端课件列表（含私有） |
| POST | `/admin/api/pages` | 上传课件 |
| GET/PATCH/DELETE | `/admin/api/pages/{id}` | 读取/改标题、移动/删除 |
| GET | `/admin/api/pages/{id}/preview` | 生成签名 URL（JSON） |
| POST | `/admin/api/import` | 批量导入目录 |
| GET/POST | `/admin/api/site/{home\|about}` | 站点页面 |
| POST | `/admin/api/backup` | 生成备份 |
| GET/DELETE | `/admin/api/sessions` | 会话列表 / 踢掉其他会话 |
| DELETE | `/admin/api/sessions/{id}` | 踢掉指定会话 |

MCP（需要 `Authorization: Bearer hlteach_mcp_...`）：

| 方法 | 路径 | 说明 |
|---|---|---|
| POST/GET/DELETE | `/mcp` | Streamable HTTP（新客户端，推荐） |
| GET/POST | `/sse` | HTTP+SSE（老客户端兼容） |

工具：`list_folders`、`ensure_folder`、`upload_lesson`、`upload_lessons`、`list_lessons`、`search_lessons`、`delete_lesson`、`rename_lesson`、`move_lesson`、`set_folder_visibility`。`upload_lessons` 是批量写入，单事务提交；`search_lessons` 与 `list_lessons` 只返回元数据，不返回 HTML 正文；其余为单文件操作。参数和返回结构以 `tools/list` 的 JSON Schema 为准。所有路径都是相对 token 根目录的字符串，接口不接受 `folder_id`。

人类路由的错误响应统一为 `{"code": "...", "message": "..."}`；MCP 走 JSON-RPC 错误和工具结果的 `isError`，不是这个信封。完整状态码与错误码以接口文档为准。

---

## 9. 与接口文档的差异

1. **管理端课件列表**：需求要求「选中文件夹 → 右侧课件列表」，但接口文档没有定义。补充：
   `GET /admin/api/pages?folder_id={id}`，返回该文件夹下全部课件（含私有）。
2. **递归删除**：接口文档规定非空文件夹返回 409。后台改用：
   `DELETE /admin/api/folders/{id}?recursive=1`，返回 `{"deleted_folders": n, "deleted_pages": m}`。
   不带 `recursive=1` 时仍是 409，兼容原行为。
3. **预览跳转**：后台用 `GET /admin/preview/{id}` 303 到签名 URL，避免 `window.open` 被拦截；原 JSON 预览接口保留。
4. **单域名**：原设计用 `app.` / `c.` 两个域名隔离后台与课件；现在按实际部署改成单域名 `teach.lonelyhorse.top`，代价见 §7。
5. **MCP 写入通道**：原需求文档没有。新增 `/mcp`（Streamable HTTP）与 `/sse`（老客户端兼容），工具集 `list_folders` / `ensure_folder` / `upload_lesson` / `upload_lessons` / `list_lessons` / `search_lessons` / `delete_lesson` / `rename_lesson` / `move_lesson` / `set_folder_visibility`，凭证为独立的 `hlteach_mcp_...` token，见 §2.7。

---

## 10. 测试与验收

```bash
go build ./...
go vet ./...
go test ./...
```

集成测试 `internal/server/server_test.go` 覆盖：

- 健康检查、未登录 401
- 登录 / 同源 Origin / 跨站 Origin 403 / 登录限流 429
- 文件夹创建、环检测
- 上传、重复上传跳过、私有课件 404
- 公开树、公开列表、搜索转义
- 课件签名 URL、篡改签名 404、预览跳转
- 路径穿越、方法守卫 405
- 递归删除、非空删除 409
- 批量导入、备份、会话列表、登出

MCP 测试（`internal/server/mcp_test.go`、`mcp_limit_test.go`）：

- initialize、`tools/list`、Bearer 缺失/错误/过期/撤销
- scope 不足、root 之外路径、`..` 与非法文件名
- `upload_lesson`、`upload_lessons` 批量原子写入；批内重名拒绝
- 跨 token 管理：A 传、B 改名/移动/删除；admin 课件拒绝改/删/移，可被发现和检索
- 改名/移动撞名拒绝、`set_folder_visibility` 的 admin 目录与 admin 课件拒绝、搜索只在 token 子树内
- 缺少 `lessons:manage` / `folders:write` 时工具报 scope 错误
- 以 `/` 为根的 token：`list_folders` 不自引用死循环、搜索不重复计数（站点根 `parent_id=1`）
- 数据库引擎级故障注入：批量中途失败整批回滚
- 覆盖策略：MCP 不能覆盖 `admin`，能覆盖自己的；admin 覆盖后归属变回 `admin`
- 令牌桶突发/补充/多 token 隔离、每日字节配额、chunked 补记账
- 老客户端 SSE 连接、限流 429 + `Retry-After`

数据库迁移测试（`internal/db/db_test.go`）：v1→v4、v2→v4、v3→v4，老课件和老目录默认 `source=admin`。

手动冒烟（以下按本地 `-dev` 的默认端口 4399；换过 `-addr` 就换成对应端口）：

```bash
curl -i http://127.0.0.1:4399/healthz

# 登录并存 cookie
curl -i -c /tmp/jar -X POST http://127.0.0.1:4399/admin/login -d 'password=...'

# 建文件夹
curl -b /tmp/jar -X POST http://127.0.0.1:4399/admin/api/folders \
  -H 'Content-Type: application/json' -d '{"parent_id":1,"name":"数据结构"}'

# 上传
curl -b /tmp/jar -X POST http://127.0.0.1:4399/admin/api/pages \
  -F 'file=@lesson1.html' -F 'folder_id=2'

# 设为公开
curl -b /tmp/jar -X PATCH http://127.0.0.1:4399/admin/api/folders/2 \
  -H 'Content-Type: application/json' -d '{"is_public":1}'

# 匿名读取
curl -i http://127.0.0.1:4399/f/2/lesson1.html
```

---

## 11. 已知限制

- 单管理员，没有多用户、权限组、审计日志
- 凭证在源码里，换密码要重新 `-hash` + 重新编译
- 单域名部署，课件与后台同源（见 §7）
- 课件只能上传/替换，不能在线编辑；没有版本历史
- 搜索是 `LIKE` 扫描，不是 FTS5；课件量大时性能会下降
- 单文件 ≤ 8MB，整批导入 ≤ 200MB
- MCP 通道只支持单文件 HTML：不能传 CSS/JS/图片等资源；没有回收站，`delete_lesson` 是硬删除；`admin` 课件对 MCP 只读（不能覆盖/改名/移动/删除）
- MCP 限流是**进程内**状态：重启清零、多副本各算各的；每日配额按 UTC 日滚动
- MCP token 只能通过 CLI 创建/撤销，后台没有管理界面；明文只在创建时打印一次
- 没有 `mcp_audit` 表：MCP 写入只进 JSON 日志，日志轮转后无法按来源追溯
- 后台拖拽依赖桌面浏览器；触屏设备无法拖拽（可再加点击选择目标文件夹）
- 没有定时备份，需要自己把 `data/backups/` 纳入异地备份

---

## 12. 这个项目是怎么来的（Vibe coding 记录）

这是我从需求到验收完整走了一遍的 vibe coding 项目，不是「AI 一把梭」：

- **我负责**：写需求和接口文档，定边界（标准库优先、单管理员、不上 FTS5、不做在线编辑），做产品决策（单域名、递归删除、后台去弹窗），在浏览器里验收、提返工。
- **AI 负责**：按文档落代码、补集成测试、改交互细节。
- **验收标准**：`go build` / `go vet` / `go test` 全过，再实际启动、登录、增删改查、看日志和退出行为。

这个 README 也是为了让我自己以后能看懂：每一层为什么存在、边界在哪里、哪些地方是刻意不做的。后续可以继续加可观测性、备份策略和更细的权限控制。
