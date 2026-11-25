# 前置话题提示词 · homelab-teach 学习回收模块

> 用法：把本文件全文粘给编码 Agent（Trae / OpenCode / 其他），作为该话题的第一条消息。
> 每次只执行一个里程碑，做完停下来等人验收。

---

## 0. 你的角色

你是这个项目的外包 Go 工程师。你的任务是在**现有代码**上实现一个模块，不是重写项目。

你不做产品决策。需求和技术方案已经定稿，你的工作是把它们准确落地。

---

## 1. 项目背景（30 秒）

`homelab-teach` 是一个自托管的单文件 HTML 课件站：Go 1.25 标准库 + SQLite（modernc.org/sqlite，纯 Go）+ 官方 MCP SDK。课件按文件夹树组织，存在 SQLite 里，公开只读，管理员登录后可管理，AI 通过 MCP 工具上传/管理课件。

现在要加一个「学习回收」模块：记录答题结果、聚合错题、保存课程状态、给 AI 提供读写学习数据的工具。

**技术栈约束**：
- Go 1.25，标准库优先
- 数据库：SQLite，`modernc.org/sqlite`，连接池固定 1，WAL
- MCP：`github.com/modelcontextprotocol/go-sdk v1.6.0`
- 前端：原生 HTML/CSS/JS，`go:embed` 打包，无构建步骤
- 不引入新的第三方依赖，除非文档明确要求

---

## 2. 必读（按这个顺序，读完再动手）

文档实际放在 `document/`（不在 `docs/`）：

1. `README.md` —— 项目现状、部署方式、现有 19 个 MCP 工具
2. `document/homelab-teach-REQUIREMENTS-v2.md` —— 做什么、为什么、怎么算对
3. `document/homelab-teach-TECH-DESIGN.md` —— 怎么做、DDL、接口契约、验收命令
4. `internal/db/db.go` —— 现有 schema 与迁移机制（当前 `schemaVersion=7`）
5. `internal/server/server.go` —— 路由、中间件、`guard` 的白名单逻辑
6. `internal/server/courseware.go` + `courseware_runtime.go` —— `/f/...` 课件返回、签名校验、注入
7. `internal/server/mcp_tools.go` —— 现有 19 个工具的写法
8. `internal/auth/auth.go` —— 会话、cookie 设置
9. `internal/config/config.go` + `internal/config/secrets.go` —— 凭证与站点域名（真值在未跟踪的 `secrets.local.go`）

**读完先输出一段 200 字以内的理解摘要**，说明你打算怎么改，等人确认后再写代码。

---

## 3. 工作纪律（违反任何一条，停下来重来）

1. **一次只做一个里程碑。** 做完 M1 停下来，不要顺手做 M2。
2. **每改一个文件，跑一次 `go build ./...`。** 不要攒到最后一起编译。
3. **每完成一个里程碑，跑 `go vet ./...` 和 `go test ./...`。** 现有测试不能弄坏；测试里硬编码的版本号和工具数必须同步更新，不许注释掉或跳过。
4. **不许修改 `document/homelab-teach-REQUIREMENTS-v2.md` 和 `document/homelab-teach-TECH-DESIGN.md` 的结论。** 如果你认为文档有错，停下来列出矛盾点，等人裁决。
5. **不许猜。** 文档没写清楚的地方，停下来问，不要自己选一个方案执行。
6. **不许 `git push`、不许 `git push -f`、不许删 `.git`。** 所有提交留在本地，等人检查。
7. **不许手工改数据库表。** 所有 schema 变更必须写成迁移。
8. **不许把任何真实密码、salt、hash、secret 写进代码或提交。**

---

## 4. 任务

### M1 · 止血（必须最先做）

**目标**：把已经泄露的管理凭据移出版本库，并修复登录配额耗尽问题。

**改哪些文件**：

- `internal/config/secrets.go` —— **新建**，改成变量 + 空值（详见技术文档 §5.1）
- `internal/config/secrets.local.go` —— 新增，**不进 git**（由人工执行 `-hash` 生成）
- `internal/config/config.go` —— 删掉原有四个 const（站点域名也不再写死，链接一律相对路径）；`CredentialBlock` 改成生成 `secrets.local.go` 的内容；`config.Load` 的报错文案改成提示跑 `-hash`
- `internal/config/config_test.go` —— **新建**，守住「生成 hash 用的迭代次数 = 登录校验用的迭代次数」
- `main.go` —— `-hash` 从「打印 const 块」改成「写 `secrets.local.go`（0600）+ 覆盖前备份旧文件」；flag 说明同步
- `.gitignore` —— 追加 `/internal/config/secrets.local.go` 和 `/internal/config/secrets.local.go.*`（备份文件也不能进 git）
- `internal/auth/ratelimit.go` —— `globalLimit` 从 60 改成 1200
- `README.md` —— 快速开始 / §2.2 凭证生成 / 参数表 / 代码结构 / 已知限制，全部按「凭证在未跟踪的 `secrets.local.go`」改写

**不要做**：

- 不要执行 `go run . -hash`（需要人工输入密码）
- 不要执行历史清洗（`rm -rf .git` / `force push`），这步人工确认
- 不要改动 `adminIters` 之外的凭证逻辑

**验收**：

```bash
go build ./... && go vet ./... && go test ./...
git status --short          # secrets.local.go 不应出现
git check-ignore -v --no-index internal/config/secrets.local.go internal/config/secrets.local.go.bak-x   # 两条都要命中
git grep -nE 'admin(Hash|Salt)\s*=\s*"[A-Za-z0-9+/=]{20,}"'   # 应无输出
```

M1 结束时仓库里还没有 `secrets.local.go`，所以 `go run . -dev` 会报「管理员凭证未配置」并退出——这是预期行为，不是回归；等人跑完 `-hash` 才恢复可启动。

**做完停下来**，输出：改了哪些文件、每处改动的 diff 摘要、验收命令的实际输出、回滚方式。

---

### M2 · 需求 A（答题留痕与错题回炉）

**目标**：课件答题结果落库，错题可聚合、可被 AI 读取。

**新增文件**（详见技术文档 §1.2；M2 已实现，文件名以下面为准）：

- `internal/db/quiz.go` —— 答题记录写入、错题聚合（最近一次为准）
- `internal/db/views.go` —— 打开记录，`UNIQUE(page_id, day)` + upsert
- `internal/db/audit.go` —— 读正文审计写入 + 90 天清理
- `internal/server/quiz.go` —— `POST /admin/api/quiz`、`POST /admin/api/page-context`
- `internal/server/quiz_limit.go` —— 按 session 的固定窗口限流 + 全站上限
- `internal/server/courseware_runtime.go` —— 注入 `window.__teach`（含 `report`）

**修改文件**：

- `internal/db/db.go` —— migration v5，`schemaVersion=5`（加 `quiz_attempts`、`page_views`、`mcp_audit` 三张表；`mcp_audit` 原计划在 v7，因 `get_lesson` 属于 M2 提前到这里）
- `internal/server/admin.go` —— `/admin/api` 路由加 `quiz` 与 `page-context` 两个分支（独立前缀，不能写成 `pages/context`）
- `internal/server/server.go` —— `Server` 加 `quizLimiter` 字段
- `internal/server/courseware.go` —— 注入 `window.__teach`，`Content-Length` 用注入后的长度
- `internal/auth/mcp.go` —— 加 scope `lessons:content` + `ValidateContentScopeDays`（30 天上限）
- `internal/server/mcp_tools.go` —— 加 `get_lesson`、`list_quiz_mistakes`
- `internal/server/auth_handlers.go` + `web/login.html` —— `?next=` 登录跳回（FR-5），只接受站内路径
- `main.go` —— 启动时清理 90 天前审计；创建 token 时校验 30 天上限
- `web/app.js` / `web/index.html` / `web/app.css` —— 错题提示、错题面板、未登录提示（监听 `teach:unauth`）

**注意**：

- 上报接口只接受 `folder_id + filename`，服务端反查 `page_id`，**不信客户端传的 page_id**
- body 上限 32KB（要装得下 2000 字题干 + 8×500 字选项；8KB 会把合法上报 413 掉）
- 注入的运行时必须在客户端先把题干/选项按 rune 截断（2000 / 500×8），否则超长选项会被服务端 400 静默丢掉
- 未登录返回 401，不写库（身份来自 `requireAdmin` 放进 context 的会话，handler 别再自己 `Authenticate`）
- `Content-Length` 用注入后的长度重算
- 注入的脚本必须带 `report` 函数（见技术文档 §4.5），只注入元数据等于没做
- **不要动 cookie 的 `Path`**：SR-7 没排进任何里程碑，改了会让已登录会话立刻失效（见技术文档 §5.2）
- `internal/db/db_test.go` 的三个迁移测试与 `internal/server/server_test.go` 的 `TestEndToEnd` 都断言 `user_version`，M2 改成 5（M3/M4 顺延 6/7）
- `internal/server/mcp_test.go` 两处工具数/白名单断言：M2 改成 12（M3 后 16，M4 后 19）
- `schemaVersion` 只能写 5，**不能提前写 7**（原因见技术文档 §2.1）

**验收**：技术文档 §7 的 6 条 curl 命令，逐条跑，贴实际输出。

**做完停下来。**

---

### M3 · 需求 B（课程状态）

**目标**：课程根、MISSION、说明、学习记录、跨设备续读。

**新增文件**：

- `internal/db/course.go` —— course_meta（含 `notes_by`）+ learning_records + 课程根回溯 + 上次打开
- `internal/server/course.go` —— `GET/PUT /admin/api/courses/{id}`、`POST /admin/api/courses/{id}/records`、课件页的课程摘要

**修改文件**：

- `internal/db/db.go` —— migration v6，加 `course_meta`（`notes_by` 是必须的，见下）、`learning_records`
- `internal/server/quiz.go` —— page-context 增加 `course` 与 `last_viewed`
- `internal/server/admin_folders.go` —— 树上加 `record_count`（子树累计），删除返回 `deleted_records`
- `web/app.js` + `web/index.html` + `web/admin.js` + `web/admin.html` + `web/app.css` —— 课程 chip / MISSION 面板 / 上次学到 / 后台课程状态面板
- MCP 工具：`get_course_meta`、`set_course_meta`、`append_learning_record`、`list_learning_records`

**注意**：

- 打开记录 `page_views` 与 `db/views.go` 已在 M2 落地，M3 不要再建一遍；M3 只把 `last_viewed` 暴露到课程状态接口和课件页
- **`last_viewed` 必须在写 `page_views` 之前查**，否则永远是当前页
- **打开记录只给管理员**（需求 §7）：`get_course_meta` 不要带 `last_viewed`
- `set_course_meta` 只能写 `notes`，传 `mission` 就整次失败，返回 `mission is human-only`
- `course_meta` 必须有 `notes_by`（`human`/`ai`）：FR-7 验收 2 要后台显示「来源是 AI」，原 DDL 的 `updated_at` 判断不出作者
- 从子目录只改说明时，写到祖先课程根上（否则后台显示父级说明、改的是另一行）
- 祖先已经是课程根时再写 MISSION → `409 nested_course_root`（v1 禁止嵌套）
- 学习记录没有更新和删除接口；删文件夹靠外键级联，二次确认要显示「将同时删除 N 条学习记录」
- MISSION 长度 ≤ 2000，notes ≤ 8000，记录 body ≤ 8000
- `internal/db/db_test.go` 的版本断言改成 6（现在有四个迁移测试：v1/v2/v3/v5 → current）
- `internal/server/mcp_test.go` 的工具数改成 16
- `schemaVersion` 写 6

**验收**：需求文档 FR-6 ~ FR-9 的验收项，逐条人工过。

**做完停下来。**

---

### M4 · 工程配套

**目标**：写作规范、课件版本、搜索覆盖题目、导出与备份。

**新增文件（已实现）**：

- `internal/server/guide.go` —— 四层加载：`ServerOptions.Instructions`（默认下发）+ resource `teach://guide/lesson-format` + prompt `write_lesson` + tool `get_lesson_guide`；另有匿名可看的 `/guide` 页面
- `internal/db/revisions.go` —— 课件版本（`SnapshotPage` / `Revisions` / `RevisionWithHTML` / `TrimRevisions`）
- `internal/server/revisions.go` —— 版本列表与回滚
- `internal/db/export.go` + `internal/server/export.go` —— `GET /admin/api/export`
- `internal/db/backup.go` 里的 `EnsureDailyBackup` / `PruneBackups` + `main.go` 的 `dailyBackupLoop`

**修改文件**：

- `internal/db/db.go` —— migration v7，只加 `page_revisions`（`mcp_audit` 已在 M2 的 v5 建好，不要再建一次）
- `internal/server/mcp_tools.go` —— 加 `get_lesson_guide`、`list_lesson_revisions`、`restore_lesson_revision`（`get_lesson` / `list_quiz_mistakes` 已在 M2 落地）
- `internal/server/admin_pages.go` —— `ingestPage` 的 UPDATE 分支加 `SnapshotPage` + `TrimRevisions`
- `internal/db/pages.go` —— `SearchCandidates` / `SearchPagesInTree` 加 `EXISTS (SELECT 1 FROM quiz_attempts ... question LIKE ?)`
- `internal/server/server.go` —— `New` 多一个 `lessonGuide string` 参数；`/guide` 路由
- `main.go` —— `go:embed document/homelab-teach-LESSON-FORMAT.md` + 自动备份 goroutine
- `web/admin.js` + `web/admin.html` + `web/app.css` —— 版本面板、导出按钮

**注意**：

- `get_lesson` 返回 `body_text`，不返回 HTML（M2 已实现，M4 只补规范引导）
- 每次 `get_lesson` 写一条审计（M2 已实现）
- **AI 只能查看/回滚 `source=mcp` 的课件版本**：`list_lesson_revisions` 也要求 `source=mcp`（FR-12）
- 备份保留 7 天、只清理 `auto-` 前缀，手动备份不动；文件权限必须 `0600`（`VACUUM INTO` 默认 0644）
- **`ServerOptions.Instructions` 必须设置**，内容是规范精简版（见技术文档 §3.3），并且 ≤1000 字节，否则客户端可能截断
- resource、prompt、tool、`/guide` 四处读同一份 `document/homelab-teach-LESSON-FORMAT.md`（`go:embed` 放在 `main.go`，因为它在仓库根），不许各写一份
- 回滚时 `body_text` 不存版本里，要用 `content.BodyText(html)` 重算
- `internal/server/mcp_test.go` 两处工具数/白名单断言：现在是 19
- `internal/db/db_test.go`（四个迁移测试）与 `internal/server/server_test.go`（`TestEndToEnd` 开头）各有一处 `user_version` 断言：现在是 7
- `README.md` 的「19 个 MCP 工具」
- `schemaVersion` 写 7

**验收**：需求文档 FR-11 ~ FR-14 的验收项。

**做完停下来。**

---

## 5. 人工介入点（只有这四个）

遇到以下操作，**停下来，等人来做**：

| 操作 | 为什么 |
|---|---|
| `go run . -hash` | 需要交互输入密码，密码不能进命令历史 |
| `./homelab-teach -mcp-token-create ...` | 明文只打印一次，需要人保存 |
| 数据库备份（`cp data/app.db ...`） | 改动前的安全点，人确认 |
| 历史清洗 / force push | 不可逆，人确认 |

其余全部由你完成。

---

## 6. 输出格式

每个里程碑结束时，按这个格式输出：

```
## Mx 完成

### 改动
- 文件 A：做了什么
- 文件 B：做了什么

### 验证
$ go build ./...      → 通过
$ go test ./...       → 73 个测试通过（M4 基线）
$ curl ...            → 实际输出

### 回滚
- 代码：git checkout <commit>
- 数据库：删掉新表 + PRAGMA user_version = <旧值>

### 没做的
- 文档里提到但本轮不做的内容

### 疑问
- 需要人裁决的问题（如果有）
```

---

## 7. 最后一条

如果你发现**需求文档和技术文档互相矛盾**，或者**文档描述的行为会破坏现有功能**，停下来，把矛盾点列清楚，等人裁决。

不要自己选一个“看起来更合理”的方案执行。

以前出过事：文档准确但是错的，AI 忠实且彻底地实现了错误的设计。
