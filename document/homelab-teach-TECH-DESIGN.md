# homelab-teach · 学习回收模块技术设计

| 项 | 值 |
|---|---|
| 版本 | v0.1（草案） |
| 日期 | 2026-11-24 |
| 对应需求 | `REQUIREMENTS-v2.md` v0.1 |
| 状态 | 待评审 |

---

## 0. 与需求文档的对应

| 需求 | 本文档章节 |
|---|---|
| FR-1 ~ FR-5、FR-10 | §3、§4、§5 |
| FR-6 ~ FR-9 | §2、§3、§4 |
| FR-11 ~ FR-14 | §3、§4、§6 |
| SR-1 ~ SR-3（现状缺陷） | §8 · M1 操作手册 |
| SR-4 ~ SR-10 | §5 |

本文档不重新论证“为什么做”，只回答“怎么做、契约是什么、怎么回滚”。

---

## 1. 架构总览

### 1.1 现有结构（不改动）

```
main.go
 └─ internal/config      凭证常量、启动校验
 └─ internal/db          Store + migrations + 各表访问
 └─ internal/auth        session / token / 限流
 └─ internal/content     HTML 校验、标题与正文提取
 └─ internal/server      HTTP 路由 + MCP 工具
 └─ web/                 embed 前端
```

### 1.2 新增文件

M2 已落地（名字以仓库实际文件为准）：

```
internal/db/quiz.go              答题记录写入与错题聚合
internal/db/views.go             打开记录（原计划名 pageviews.go）
internal/db/audit.go             MCP 读正文审计
internal/server/quiz.go          答题上报 + 页面上下文
internal/server/quiz_limit.go    上报限流（原计划名 ratelimit_quiz.go）
internal/server/courseware_runtime.go  答题运行时注入（原计划名 inject.go）
```

M3 / M4 已落地：

```
internal/db/course.go            课程元数据与学习记录
internal/server/course.go        课程状态接口
internal/db/revisions.go         课件版本（快照 / 列表 / 修剪）
internal/server/revisions.go     版本接口（列表 / 回滚）
internal/db/export.go            导出数据（一次读完四类数据）
internal/db/trash.go             删除前的归档（data/trash/，30 天）
internal/server/export.go        GET /admin/api/export
internal/db/backup.go            每日自动备份 + 7 天保留 + 0600（VACUUM INTO 未重写）
internal/server/guide.go         写作规范四层加载（brief / resource / prompt / tool / /guide 共用一份内容）
main.go                          go:embed document/homelab-teach-LESSON-FORMAT.md，并启动每天一次的备份 goroutine
document/homelab-teach-LESSON-FORMAT.md  课件写作规范正文（唯一来源）
```

### 1.3 数据流

```
课件 iframe（/f/...）
   │ 答完一题
   ↓ fetch POST /admin/api/quiz        [目标态 cookie Path=/admin；现状 Path=/，见 §5.2]
服务端
   │ 校验 session → 反查 page_id → 校验字段 → INSERT
   ↓
quiz_attempts

父页面（app.js）
   │ 打开课件时 POST /admin/api/page-context
   ↓
page_id 反查 + 记 page_views（按天去重）+ 聚合错题
   ↓
{ mistakes: 3, items: [...] }  →  工具栏显示

MCP 客户端（RikkaHub）
   │ list_quiz_mistakes / get_lesson / append_learning_record
   ↓
同一份 SQLite
```

**关键约束（目标态）：课件上下文不携带会话。** `/f/...` 请求路径不匹配 cookie 的 `Path=/admin`，所以课件脚本拿不到 `sid`。上报只能打到 `/admin/api/quiz`，而那条路径必然带 cookie，服务端据此判断身份。

⚠️ **现状不是这样**：`internal/auth/auth.go` 的 `setCookie`/`clearCookie` 都写 `Path: "/"`，SR-7 未落地。因此课件页面与后台同源、且请求 `/admin/api/*` 时浏览器会自动带上 cookie。M1 不改这里（见 §5.2）。

---

## 2. 数据模型

### 2.1 迁移 v5 / v6 / v7

按里程碑拆成三次迁移，每个里程碑结束时 `user_version` 递增，便于分段验收和回滚。

```go
// M2 · 需求 A
{version: 5, stmts: []string{
    `CREATE TABLE quiz_attempts (
        id           INTEGER PRIMARY KEY,
        page_id      TEXT    NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
        qid          TEXT    NOT NULL,
        correct      INTEGER NOT NULL CHECK(correct IN (0,1)),
        answer       TEXT    NOT NULL DEFAULT '',
        question     TEXT    NOT NULL DEFAULT '',
        options      TEXT    NOT NULL DEFAULT '',
        answer_index INTEGER NOT NULL DEFAULT -1,
        ip           TEXT    NOT NULL DEFAULT '',
        created_at   INTEGER NOT NULL
    )`,
    `CREATE INDEX idx_quiz_page_qid ON quiz_attempts(page_id, qid, created_at DESC)`,
    `CREATE INDEX idx_quiz_created ON quiz_attempts(created_at)`,

    `CREATE TABLE page_views (
        id        INTEGER PRIMARY KEY,
        page_id   TEXT    NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
        day       TEXT    NOT NULL,
        viewed_at INTEGER NOT NULL,
        UNIQUE(page_id, day)
    )`,

    // 原计划排在 v7（M4），但 get_lesson 属于 M2、SR-6 要求每次读正文都写审计，
    // 所以提前到 v5 建表。v7 之后只补 page_revisions。
    `CREATE TABLE mcp_audit (
        id         INTEGER PRIMARY KEY,
        token_id   TEXT    NOT NULL,
        tool       TEXT    NOT NULL,
        page_id    TEXT    NOT NULL DEFAULT '',
        created_at INTEGER NOT NULL
    )`,
    `CREATE INDEX idx_audit_created ON mcp_audit(created_at)`,
}},

// M3 · 需求 B
{version: 6, stmts: []string{
    -- notes_by：说明最后由谁写（human / ai）。原设计只有 updated_at，
    -- 但 FR-7 验收 2 要求后台能标出「来源是 AI」，没有这列就做不到。
    `CREATE TABLE course_meta (
        folder_id  INTEGER PRIMARY KEY REFERENCES folders(id) ON DELETE CASCADE,
        mission    TEXT    NOT NULL DEFAULT '',
        notes      TEXT    NOT NULL DEFAULT '',
        notes_by   TEXT    NOT NULL DEFAULT '',
        updated_at INTEGER NOT NULL
    )`,
    `CREATE TABLE learning_records (
        id         INTEGER PRIMARY KEY,
        folder_id  INTEGER NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
        author     TEXT    NOT NULL CHECK(author IN ('human','ai')),
        body       TEXT    NOT NULL,
        created_at INTEGER NOT NULL
    )`,
    `CREATE INDEX idx_lr_folder ON learning_records(folder_id, id DESC)`,
}},

// M4 · 工程配套
{version: 7, stmts: []string{
    // 覆盖上传前存一版，每份课件只留最近 3 版。
    // 不存 body_text：回滚时按同一套规则重新提取，省一半体积。
    `CREATE TABLE page_revisions (
        id         INTEGER PRIMARY KEY,
        page_id    TEXT    NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
        title      TEXT    NOT NULL,
        html       BLOB    NOT NULL,
        size       INTEGER NOT NULL,
        sha256     TEXT    NOT NULL,
        created_at INTEGER NOT NULL
    )`,
    `CREATE INDEX idx_rev_page ON page_revisions(page_id, id DESC)`,
}},
```

**AI 的两条轨道（M4 之后调整）**：`root_folder_id == 1` 的 token 视为「第二管理员」，`ingestPage` 的覆盖保护、`requireManageableLesson`、版本工具都放行 `source=admin` 的课件；子目录 token 仍然只能管 `source=mcp`。目录的增删改与可见性（公开发布）仍只属于人。

**`schemaVersion` 的改法（容易做错，必须按表来）**：

每个里程碑只把它改成该阶段最后一个迁移的版本号：

| 里程碑 | `migrations` 数组到 | `schemaVersion` |
|---|---|---|
| M2 | v5 | 5 |
| M3 | v6 | 6 |
| M4 | v7 | 7 |

**不能提前写 7。** 看 `Migrate` 的实现：执行完迁移后会执行 `PRAGMA user_version = schemaVersion`。如果 M2 的代码写 7，数据库会被标成 v7；等到 M3 部署时 `version == schemaVersion` 直接 return，v6、v7 永远不会执行，表永远建不出来。

### 2.2 设计说明

**课程根**：`course_meta.mission` 非空的文件夹才算课程根。只填了 notes、mission 为空的记录不算。这样“课程根”是一个可判定的状态，不依赖表里有没有行。

**课程根不嵌套（v1）**：祖先已经是课程根时，再给子目录写 MISSION 返回 `409 nested_course_root`（REQUIREMENTS §12）。清空 MISSION（PUT 传空串）会取消课程根，子目录随之退出这门课。

**说明只有一份**：notes 属于课程根。从子目录改说明时，服务端写到祖先课程根上（`PUT` 里 `mission` 为空就走这条），避免出现「后台显示父级说明、改的却是另一行」的孤儿记录。

**说明来源**：`notes_by` 记 `human` / `ai`，后台据此显示「说明最后由 AI 写入」。MISSION 没有这一列——它只能人写。

**qid**：由客户端生成，取题干文本的 FNV-1a 32 位哈希（8 位十六进制）。服务端只校验长度 ≤ 64、字符集 `[0-9a-f]`。题干不变，qid 不变；题干改了，qid 变了，历史记录自然分离。

参考实现：

```js
function qid(s) {
  let h = 0x811c9dc5;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = (h * 0x01000193) >>> 0;
  }
  return h.toString(16).padStart(8, '0');
}
```

**options**：JSON 数组字符串，例如 `["0 1 2 3","0 1 1 2"]`。只用于展示和未来拼卷，不参与判分。

**answer_index**：正确选项在 options 里的下标，`-1` 表示未知。用于错题列表高亮。

**page_views.day**：`time.Now().Format("2006-01-02")`。容器里 `TZ=Asia/Shanghai` 已在 compose 设置，取的是本地日期。`UNIQUE(page_id, day)` 保证同一天同一课件只记一次。

**learning_records 的外键**：`ON DELETE CASCADE`。删除文件夹会连同学习记录一起删，所以后台删除文件夹的二次确认里必须显示「将同时删除 N 条学习记录」。

**mcp_audit**：只记 `get_lesson`。保留 90 天，**只在启动时清理一次**（项目不引入常驻定时器，理由见 §5.4）。

### 2.3 关键查询

**错题聚合（最近一次为准）**：

```sql
WITH ranked AS (
  SELECT page_id, qid, correct, created_at,
         ROW_NUMBER() OVER (
           PARTITION BY page_id, qid
           ORDER BY created_at DESC, id DESC
         ) AS rn
  FROM quiz_attempts
  WHERE page_id IN (SELECT id FROM pages WHERE folder_id IN (/* 子树 */))
),
agg AS (
  SELECT page_id, qid,
         COUNT(*)                    AS attempts,
         SUM(1 - correct)            AS wrongs,
         MAX(created_at)             AS last_at
  FROM quiz_attempts
  WHERE page_id IN (SELECT id FROM pages WHERE folder_id IN (/* 子树 */))
  GROUP BY page_id, qid
)
SELECT a.page_id, a.qid, a.attempts, a.wrongs, a.last_at,
       p.filename, p.title
FROM agg a
JOIN ranked r ON r.page_id = a.page_id AND r.qid = a.qid AND r.rn = 1
JOIN pages p  ON p.id = a.page_id
WHERE r.correct = 0
ORDER BY a.wrongs DESC, a.last_at ASC
LIMIT ?;
```

题干和选项取该 qid 最近一条记录的 `question / options / answer_index`。

**版本修剪**：

```sql
DELETE FROM page_revisions
WHERE page_id = ? AND id NOT IN (
  SELECT id FROM page_revisions WHERE page_id = ? ORDER BY id DESC LIMIT 3
);
```

---

## 3. 接口契约

### 3.1 HTTP（全部在 `/admin/api/` 下，均要求有效会话 + `originOK`）

**路由风格**：现有 `adminAPI` 是手动 switch，入口是 `path := strings.TrimPrefix(r.URL.Path, "/admin/api/")`。新接口必须按这个风格加 case，有两个坑：

1. **不要用 `pages/context`**：`pages/` 分支会把 `context` 当成 page id，走到 `handleGetPage` 返回 404。用独立的 `page-context` 前缀。
2. **`pages/{id}/revisions` 和 `pages/{id}/restore/{rev}`** 要在 `pages/` 分支里加子路径判断，照现有 `/preview` 的写法（`strings.HasSuffix(rest, "/revisions")` 之类）。

#### POST `/admin/api/page-context`

打开课件时调用。记录打开（按天去重），返回本课错题摘要。

请求：
```json
{ "folder_id": 2, "filename": "08-quiz.html" }
```

响应 200：
```json
{
  "mistakes": 2,
  "items": [
    {
      "qid": "a1b2c3d4",
      "question": "串 abab 的 next 数组是？",
      "options": ["0 1 2 3", "0 1 1 2", "0 1 0 1", "0 0 1 2"],
      "answer_index": 1,
      "wrongs": 3,
      "last_at": 1795400000
    }
  ]
}
```

错误：401 `unauthorized`；404 `not_found`（课件不存在或不可见）。

#### POST `/admin/api/quiz`

请求：
```json
{
  "folder_id": 2,
  "filename": "08-quiz.html",
  "qid": "a1b2c3d4",
  "correct": false,
  "answer": "C",
  "question": "串 abab 的 next 数组是？",
  "options": ["0 1 2 3", "0 1 1 2", "0 1 0 1", "0 0 1 2"],
  "answer_index": 1
}
```

响应 204，无 body。

错误：
- 400 `bad_request`：字段缺失、类型错误、超长
- 401 `unauthorized`：未登录
- 404 `not_found`：课件不存在
- 413 `too_large`：body > 32KB
- 429 `rate_limited`：超过限流

**服务端不信客户端传的 page_id**：只接受 `folder_id + filename`，服务端反查。防止往任意课件刷记录。

#### GET `/admin/api/courses`

一次列出所有课程根（`mission != ''` 的目录），每项带 `last_viewed` 与最近一条学习记录。界面当前只调 `/courses/{id}`，这个列表留给脚本/以后的总览页；要求管理员会话（MISSION 按需求 §7 只给管理员和 AI 看）。

```json
{ "courses": [
  { "folder_id": 3, "name": "数据结构", "mission": "...", "notes": "...", "notes_by": "ai",
    "updated_at": 1795504300, "record_count": 7,
    "last_viewed": { "page_id": "...", "folder_id": 3, "filename": "03.html", "title": "...", "viewed_at": 1795504200 },
    "last_record": { "id": 12, "author": "ai", "body": "...", "created_at": 1795504000 } }
] }
```

#### GET `/admin/api/search?q=`

外壳的管理员模式用它替换 `/api/search`：不过滤可见性，所以私有课件也能搜到。匿名调 `/api/search` 的行为不变（只搜公开内容）。

#### GET `/admin/api/courses/{id}`

`id` 是文件夹 id，可以是课程根下的任意目录；服务端会往上找课程根，`course_folder_id=0` 表示这个目录还不属于任何课程。响应：
```json
{
  "folder_id": 2,
  "name": "数构",
  "course_folder_id": 2,
  "course_name": "数构",
  "mission": "把数据结构补到能闭卷写出来的程度",
  "notes": "教材：严蔚敏",
  "notes_by": "human",
  "last_viewed": {
    "page_id": "abc123",
    "filename": "07-how-to-use.html",
    "title": "07 怎么用 next：j = next[j] 到底做了什么",
    "viewed_at": 1795400000
  },
  "records": [
    { "id": 12, "author": "ai", "body": "今天学完 KMP 的 next 表…", "created_at": 1795400000 }
  ]
}
```

`last_viewed` 取课程根子树内最近一条打开记录；没有则为 `null`。**打开记录只给后台 UI**，MCP 不暴露（需求 §7：只有管理员可读）。

#### PUT `/admin/api/courses/{id}`

```json
{ "mission": "...", "notes": "..." }
```

只允许人调用（MCP 侧走 `set_course_meta`，且只能写 notes）。MISSION 长度 ≤ 2000，notes ≤ 8000；body 上限 64KB。

- `mission` 为空 → 这个目录不再是课程根（行保留，notes 还在）。
- `mission` 非空且祖先是课程根 → 409 `nested_course_root`。
- `mission` 为空且祖先是课程根 → 只改祖先课程根的 notes，MISSION 原样保留。

#### POST `/admin/api/courses/{id}/records`

```json
{ "body": "今天学完 2.3，窗口那块没懂" }
```

追加一条 `author=human` 的记录。body ≤ 8000。

#### GET `/admin/api/pages/{id}/revisions`

返回版本列表（不含 HTML）：
```json
{ "items": [ { "id": 7, "title": "...", "size": 20338, "created_at": 1795400000 } ] }
```

#### POST `/admin/api/pages/{id}/restore/{rev_id}`

先把当前内容存入版本，再写入目标版本。响应 200。

#### GET `/admin/api/export`

返回 JSON：
```json
{
  "version": 1,
  "exported_at": 1795400000,
  "folders": [...],
  "course_meta": [...],
  "learning_records": [...],
  "quiz_attempts": [...],
  "pages": [ { "id": "...", "folder_id": 2, "filename": "...", "title": "..." } ]
}
```

不含 `pages.html`。

### 3.2 MCP 工具

新增 9 个（M2 两个：`get_lesson`、`list_quiz_mistakes`；M3 四个：`get_course_meta`、`set_course_meta`、`append_learning_record`、`list_learning_records`；M4 三个：`get_lesson_guide`、`list_lesson_revisions`、`restore_lesson_revision`），均受 token 的 `root_folder_id` 子树限制。加上原有 10 个，`tools/list` 共 19 个。

| 工具 | 参数 | 返回 | scope |
|---|---|---|---|
| `get_lesson` | `folder_path`, `filename` | 正文纯文本（≤ 200KB） | `lessons:content` |
| `list_quiz_mistakes` | `folder_path?`, `limit?` | 错题列表（含题干、选项、错误次数） | `lessons:read` |
| `get_course_meta` | `folder_path` | mission / notes / 最近记录 | `folders:read` |
| `set_course_meta` | `folder_path`, `notes` | 成功/失败 | `folders:write` |
| `append_learning_record` | `folder_path`, `body` | 新记录 id | `lessons:write` |
| `list_learning_records` | `folder_path`, `limit?` | 记录列表 | `folders:read` |
| `get_lesson_guide` | 无 | 写作规范全文 | `lessons:read` |
| `list_lesson_revisions` | `folder_path`, `filename` | 版本列表（不含 HTML） | `lessons:read` |
| `restore_lesson_revision` | `folder_path`, `filename`, `rev_id` | 成功/失败 | `lessons:write` |

**边界**：

- `set_course_meta` **只能写 notes，不能写 mission**。传 mission 字段直接拒绝，返回 `mission is human-only`。
- `append_learning_record` 只能追加，无修改/删除工具。
- `get_lesson` 返回 `body_text`，不是 `html`。不返回脚本和样式。

### 3.3 写作规范的四层加载

目标：**AI 写课件之前，必须已经看到规范。** 不能依赖它“想起来去读”。

| 层 | 机制 | 何时生效 | 内容 |
|---|---|---|---|
| **L1 默认下发** | `mcp.ServerOptions.Instructions` | 客户端连接时 | 精简版（三条硬约束 + 强制读完整版） |
| L2 资源 | `teach://guide/lesson-format` | 客户端列出/读取 | 完整规范 |
| L3 提示 | `write_lesson` | 用户主动选择 | 规范摘要 + 本次任务参数 |
| L4 工具 | `get_lesson_guide` | AI 主动调用 | 完整规范 |

**L1 是“默认调用”的关键。** MCP 客户端在 `initialize` 时会收到 `instructions`，多数客户端会把它注入系统提示或首轮上下文。这样 AI 一连接就知道规则，不需要谁提醒。

```go
srv := mcp.NewServer(
    &mcp.Implementation{Name: "homelab-teach", Version: "2.0"},
    &mcp.ServerOptions{Instructions: lessonGuideBrief},
)
```

`lessonGuideBrief` 的内容（精简到 1000 字以内，防止客户端截断）：

```
本站的课件必须遵循《课件写作规范》。写课件之前，先调用 get_lesson_guide
（或读取 resource teach://guide/lesson-format）获取完整规范，不要凭记忆写。

三条硬约束：
1. 单文件 HTML：CSS 全部写在 <style>，JS 全部写在 <script>，
   禁止任何外部引用（外部 css / js / 图片 / 字体 / CDN）。
2. 必须有 <meta name="lesson" content="N">，文件名 NN-英文短名.html，
   <title> 以两位课号开头。
3. 题目用统一的 QS 数组，字段固定为 s/q/o/a/w/ref；答完一题必须调用
   window.__teach.report；离线时该调用自动跳过。

完整规范还包括：动画做成单步调试器（代码与动画同屏、上一步/下一步/重置）、
每处动画前先讲“怎么看”、图形优先于文字、题干用原文不归纳、边界必须演示、
交付前跑自检清单。
```

**L2 / L3 / L4 共用 `document/homelab-teach-LESSON-FORMAT.md` 一份内容**（编译时 `go:embed`），避免版本漂移。

**L3 的提示模板**：

```
请为「{topic}」写一份课件，这是第 {lesson_number} 课，放进 {folder_path}。

严格遵守《课件写作规范》，特别是：
- 单文件 HTML，CSS/JS 全内联，零外部引用
- 带执行过程的部分做成单步调试器
- 每处动画之前先写清楚“怎么看”
- 题目用 QS 数组，带解析，答完调 window.__teach.report

写完先跑一遍自检清单，再上传。
```

### 3.4 错误码

沿用现有 `writeErr` 的 `{code, message}` 结构。新增：

| code | HTTP | 含义 |
|---|---|---|
| `rate_limited` | 429 | 上报或登录超限 |
| `too_large` | 413 | body 超限 |
| `mission_human_only` | 403 | 试图通过 MCP 写 MISSION（MCP 工具以 `mission is human-only` 文本报错，不走 HTTP 状态码） |
| `nested_course_root` | 409 | 祖先已经是课程根，v1 禁止课程根嵌套 |
| `not_a_course_root` | 400 | 该目录不属于任何课程，记录无处可挂 |

---

## 4. 关键流程

### 4.1 答题上报

```
课件 quiz 运行时
  → 计算 qid = fnv1a(题干)
  → fetch('/admin/api/quiz', {method:'POST', credentials:'same-origin', body})
  → 204：静默
  → 401：parent.postMessage({type:'teach:unauth'})
  → 其他：静默（不打断答题）
```

服务端（实际实现：身份由 `/admin/api/*` 的 `requireAdmin` 中间件放进 context，handler 不再自己 `Authenticate`，避免两处口径不一致）：

```go
func (s *Server) handleQuizReport(w http.ResponseWriter, r *http.Request) {
    sess := SessionFrom(r.Context())          // requireAdmin 已校验并续期
    if sess == nil { writeErr(w, 401, "unauthorized", "请先登录"); return }
    if ok, retry := s.quizLimiter.allow(sess.ID); !ok {
        w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
        writeErr(w, 429, "rate_limited", "太频繁了"); return
    }

    var in quizReport                          // decodeSmallJSON：MaxBytesReader(32KB) + 单对象
    if err := decodeSmallJSON(w, r, &in); err != nil { ... 413 / 400 ... }

    page, err := s.store.PageByFolderFilename(ctx, s.store.DB, in.FolderID, in.Filename)
    if errors.Is(err, db.ErrNotFound) { writeErr(w, 404, ...); return }

    // validateQuizReport：qid 1–64 位小写十六进制；question ≤2000 字；
    // options ≤8 项、每项 ≤500 字；answer ≤200 字；
    // answer_index：-1 表示未知；没有 options 的稀疏上报也放行，
    // 只有给了选项却越界才 400（否则零值 0 会把合规的稀疏上报挡掉）
    ...
    s.store.InsertQuizAttempt(ctx, s.store.DB, &db.QuizAttempt{...})
    w.WriteHeader(http.StatusNoContent)
}
```

限流：per-session 120 次/分钟，全局 600 次/分钟（固定窗口，见 §5.5）。

### 4.2 打开记录与工具栏提示

`app.js` 的 `openPage()` 里，在设置 `iframe.src` 之后：

```js
fetch('/admin/api/page-context', {
  method: 'POST',
  credentials: 'same-origin',
  headers: {'Content-Type': 'application/json'},
  body: JSON.stringify({folder_id: page.folder_id, filename: page.filename})
}).then(r => r.ok ? r.json() : null).then(data => {
  if (!data) return;
  setMistakes(data.items || []);          // 本课错题（FR-4）
  setCourseInfo(data.course || null);     // 所属课程 + MISSION（FR-6）
  setLastViewed(data.last_viewed || null);// 上次学到，一键跳回（FR-9）
});
```

401 时静默，不显示任何东西。

**`last_viewed` 必须在写 `page_views` 之前取**：先记打开再查，拿到的永远是当前这一页。取到之后如果就是当前页，响应里省略它，前端不提示「上次学到的就是这页」。

### 4.2b 前端结构（M4 之后调整）

| 位置 | 放什么 | 不做什么 |
|---|---|---|
| 后台 `/admin/` | 树、上传/导入、改名/移动、可见性、删除、版本回滚、备份、导出、会话 | 不放课程状态 |
| 阅读视图 `#/f/...` 工具栏 | 「本课 N 道错题」按钮 + 「课程：xxx」按钮 | 不跳页 |
| 阅读视图右侧抽屉 | 点「课程 · xxx」滑出：默认**只读**展示 MISSION、说明（含来源）、上次学到（可跳回）、学习记录；点「编辑」才出现输入框，追加记录常驻在底部 | 不用满宽面板挤压课件，不新开页 |
| 后台目录菜单 | 只做目录/课件管理 | 不再有「设为课程」这一步（见下） |
| 站点「个人」页 `#/about` | 只放站点自己的介绍文字 | 不放学习状态 |

**为什么这么分**：学习状态是「读这份课件时最想知道的东西」，所以它和错题提示一样，挂在课件页顶部、一个按钮展开；后台只维护内容，个人页保持纯介绍。

**隐式课程**：`courseFor()` 先按 MISSION 找课程根；找不到就退回「课件所属的最上层普通目录」。所以每份课件都有课程面板可写，不必先去后台把某个目录「设为课程」。写 MISSION 之后它才是 AI 可读的课程根（MCP 侧规则不变：`mission != ''` 才算根）。直接躺在站点根下的课件没有课程面板。

**加载方式**：`page-context` 只带 `course`（id/name/mission）与 `last_viewed`，够渲染按钮和「上次学到」；MISSION 全文、说明、记录列表等**点开面板时才拉** `/admin/api/courses/{id}`，不拖慢每次翻页。

**私有课件的读法**：`serveCourseware` 在没有签名时，先看目录是否公开，再**看有没有管理员会话**；有会话就直接返回。这样登录后可在外壳里内联阅读私有课件，和 `/admin/preview` 是同一条信任边界（会话 = 管理员）。匿名依旧是 404，共享仍然只能靠签名 URL。

### 4.3 课程状态（FR-6 / FR-7 / FR-8）

```
后台 / 课件页
  → GET /admin/api/courses/{id}        → 往上找课程根 → mission / notes / notes_by / records / last_viewed
  → PUT /admin/api/courses/{id}        → 只有人；mission 决定「是不是课程根」
  → POST /admin/api/courses/{id}/records → 追加 author=human
MCP
  → get_course_meta / set_course_meta（只能 notes）/ append_learning_record（author=ai）/ list_learning_records
```

三条硬约束：

1. **找不到课程根就不写**：`set_course_meta`、`append_learning_record`、`list_learning_records` 都返回 `folder is not part of a course`，而不是静默建一条孤儿数据。
2. **MISSION 只人写**：`set_course_meta` 收到 `mission` 字段就整次失败，返回 `mission is human-only`。
3. **记录只追加**：没有修改/删除接口；删文件夹时靠外键 `ON DELETE CASCADE` 一起删，删除确认里显示条数。

### 4.3 课件版本

`ingestPage` 的 UPDATE 分支改为：

```go
if err := s.store.SnapshotPage(ctx, q, existing); err != nil { return "", nil, err }
if err := s.store.UpdatePageContent(...); err != nil { return "", nil, err }
if err := s.store.TrimRevisions(ctx, q, existing.ID, 3); err != nil { ... }
```

`SnapshotPage` 把 `existing` 的 `title/html/size/sha256` 写进 `page_revisions`。

回滚：

```go
func (s *Server) handleRestoreRevision(w http.ResponseWriter, r *http.Request) {
    // 1. 取当前 page
    // 2. SnapshotPage(当前)
    // 3. 取 rev
    // 4. UpdatePageContent(rev)
    // 5. TrimRevisions
}
```

MCP 侧：`list_lesson_revisions` 与 `restore_lesson_revision` **都要求 `page.source == mcp`**（FR-12「AI 只能查看和回滚自己上传的课件」）。人上传的课件，MCP 连版本列表都拿不到，直接返回带 `source=mcp` 的错误。

⚠️ 这一节原来写的是「admin 的课件 MCP 只能看不能回滚」，与 FR-12 冲突，按需求收紧为「列表也拿不到」。

### 4.4 正文读取

```go
func (s *Server) mcpGetLesson(ctx, req, in) (*mcp.CallToolResult, getLessonOutput, error) {
    ti, _ := tokenInfo(req)
    if err := requireScope(ti, "lessons:content"); err != nil { return nil, out, err }
    rootID, _ := tokenRootID(ti)
    folder, err := s.resolveFolder(ctx, s.store.DB, rootID, in.FolderPath, false, nil)
    if err != nil { return nil, out, err }          // 子树外 / 路径不存在都报错
    page, err := s.store.PageContent(ctx, s.store.DB, folder.ID, filename)
    if errors.Is(err, db.ErrNotFound) { return nil, out, errors.New("lesson not found") }

    // 审计失败不阻断读取（正文已在手，挡回去只会让 AI 重试），但要留日志
    if err := s.store.InsertAudit(ctx, s.store.DB, ti.UserID, "get_lesson", page.ID, time.Now().Unix()); err != nil {
        s.log.Error("写入读正文审计失败", "err", err, "page_id", page.ID, "token_id", ti.UserID)
    }
    return nil, getLessonOutput{PageID: page.ID, FolderID: page.FolderID, Filename: page.Filename,
        Title: page.Title, BodyText: page.BodyText}, nil
}
```

`body_text` 已经剥掉 script/style，最多 200KB。不再二次处理，也不返回 `html`。

### 4.5 注入

注入的脚本必须**同时**提供元数据和 `report` 函数。只注入元数据、不提供 `report`，课件里的调用会被 `if (window.__teach && window.__teach.report)` 静默跳过，结果是一条记录都不产生。

```go
const teachRuntimeTemplate = `<script>
window.__teach = (function(){
  var meta = %s;
  // 服务端按「题干 2000 字、选项 8 项 ×500 字」校验；这里先按 rune 截断，
  // 否则一道选项很长的题会被 400 丢掉，课件侧毫无提示。
  function clamp(s, n){
    var r = Array.from(String(s));
    return r.length > n ? r.slice(0, n).join('') : r.join('');
  }
  function report(p){
    if (!p || !p.qid) return;
    var body = {
      folder_id: meta.folder,
      filename:  meta.file,
      qid:       String(p.qid).slice(0, 64),
      correct:   !!p.correct,
      answer:    clamp(p.answer || '', 200),
      question:  clamp(p.question || '', 2000),
      options:   Array.isArray(p.options)
                   ? p.options.slice(0, 8).map(function(o){ return clamp(o, 500); })
                   : [],
      answer_index: (typeof p.answer_index === 'number') ? p.answer_index : -1
    };
    if (body.answer_index < -1 || body.answer_index >= body.options.length) {
      body.answer_index = -1;   // 选项被截到 8 项后下标可能越界
    }
    fetch('/admin/api/quiz', {
      method: 'POST',
      credentials: 'same-origin',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify(body)
    }).then(function(r){
      if (r.status === 401 && window.parent !== window) {
        window.parent.postMessage({type: 'teach:unauth'}, '*');
      }
    }).catch(function(){});
  }
  meta.report = report;
  return meta;
})();
</script>`

func injectPageMeta(html []byte, pageID string, folderID int64, filename string) []byte {
    meta, _ := json.Marshal(map[string]any{
        "page": pageID, "folder": folderID, "file": filename,
    })
    tag := []byte(fmt.Sprintf(teachRuntimeTemplate, meta))
    lower := bytes.ToLower(html)
    if i := bytes.Index(lower, []byte("<head")); i >= 0 {
        if j := bytes.IndexByte(html[i:], '>'); j >= 0 {
            pos := i + j + 1
            out := make([]byte, 0, len(html)+len(tag))
            out = append(out, html[:pos]...)
            out = append(out, tag...)
            out = append(out, html[pos:]...)
            return out
        }
    }
    return append(tag, html...)
}
```

`serveCourseware` 里先注入、再用注入后的长度设置 `Content-Length`：

```go
out := injectPageMeta(p.HTML, p.ID, p.FolderID, p.Filename)
w.Header().Set("Content-Length", strconv.Itoa(len(out)))
w.WriteHeader(http.StatusOK)
_, _ = w.Write(out)
```

`json.Marshal` 会把 `<`、`>`、`&` 转成 `\u003c` 这类转义，文件名里即使有特殊字符也不会破坏脚本块。

### 4.6 删除前的归档

删除是唯一不可逆的操作（覆盖有 `page_revisions`，删目录/删课件没有）。所以：

```
MCP delete_lesson / 后台删课件 / 后台递归删目录
  → 逐个 ArchivePage：把 title/html/size/sha/source/操作者 写进 data/trash/
  → 归档成功才执行 DELETE；归档失败直接报错，删除取消
```

- 文件名：`trash/<UTC 时间>__<folder_id>__<原文件名>.html`，旁边同名 `.json` 存元数据（含 `actor`：`admin` 或 `mcp:<token_id>`）。
- 权限 `0600`：私有课件正文不该被同机其他用户读到。
- 保留 30 天，启动时 `PruneTrash` 清理；手动备份目录（`backups/`）不受影响。
- 递归删目录时对子树每个课件归档；返回里带 `archived_pages`。

**为什么覆盖不归档**：覆盖前的旧内容已经进 `page_revisions`，再存一份是重复。

### 4.7 导出与每日备份（FR-14）

```
GET /admin/api/export
  → 一次读出 folders / course_meta / learning_records / quiz_attempts / pages(元数据)
  → Content-Disposition: attachment; filename="homelab-teach-export-YYYY-MM-DD.json"
  → 不含 pages.html（课件能重跑生成），不含答题 IP（不是学习数据）
```

自动备份（全项目唯一常驻 goroutine，`main.go` 的 `dailyBackupLoop`）：

```
启动时先跑一次，之后每小时检查
  → backups/ 里最新的 auto-*.db 还不到 24 小时：什么都不做（只顺手清理）
  → 超过 24 小时（或没有）：VACUUM INTO backups/auto-YYYY-MM-DD-HHMMSS.db，chmod 0600
  → 删掉 auto-*.db 里超过 7 天的
```

三条约束：

1. **只清理 `auto-` 前缀**：手动备份（`app-`）永远不动，别人的文件也不碰。
2. **权限 0600**：`VACUUM INTO` 建出来的文件按 umask 走（常见 0644），必须显式 `Chmod`。快照里有密码哈希和全部学习数据。
3. **不引入 cron/systemd timer**：一个 goroutine + `context` 取消，退出时干净收尾；这是本项目唯一的后台任务，README 的设计取舍里已写明。

---

## 5. 安全实现

### 5.1 secrets 拆分（SR-1 / SR-2）

**目标**：`git grep` 永远搜不到真值。

**改法**（关键：仓库必须始终能编译，否则 `-hash` 自己跑不起来）：

1. `internal/config/secrets.go`（**进 git**，新建）改成变量 + 空值：

```go
package config

// 真值不写在这里。由 secrets.local.go 的 init() 覆盖。
// 生成方式见 README：go run . -hash
var (
    adminSalt  = ""
    adminHash  = ""
    adminIters = 600000
    pwdSecret  = ""
)
```

`adminIters` 只在这里定义一次：`-hash` 生成 hash 时用它，登录校验也用它。
**不要在 `secrets.local.go` 里再写一份迭代次数**——两份数字一旦分叉，生成的和校验的就对不上，登录会永远失败。

2. `internal/config/secrets.local.go`（**不进 git**）：

```go
// 由 `go run . -hash` 生成，勿提交（已被 .gitignore 忽略）。
package config

func init() {
    adminSalt  = "真实值"
    adminHash  = "真实值"
    pwdSecret  = "真实值"
}
```

包级变量（无论声明在哪个文件）都在 `init()` 之前完成初始化，所以 `init()` 的覆盖一定生效；这个顺序不依赖文件名字典序。

3. `internal/config/config.go` 删掉原有的四个 `const`（站点域名也不再写死）；`CredentialBlock` 换成生成 `secrets.local.go` 内容的函数。

4. `.gitignore` 追加两条（备份文件同样是凭证，不能漏）：

```
/internal/config/secrets.local.go
/internal/config/secrets.local.go.*
```

5. `-hash` 命令从"打印常量块"改成"写 `secrets.local.go`"：

```go
func runHash() {
    // 从 stdin 读密码（会回显，先打一行醒目警告）。
    // 不回显要操作终端 termios，标准库没有；不为了这一行提示引入新依赖。
    // 生成 salt/hash/secret，迭代次数用 config 包里的 adminIters
    // 旧文件存在时先复制成 secrets.local.go.bak-<时间>（0600），密码打错能切回；
    // 时间戳只到秒，同一秒连跑会撞名，撞上就加 -1、-2 后缀，绝不覆盖已有备份
    // os.WriteFile("internal/config/secrets.local.go", content, 0600)，再 Chmod(0600)
    // 打印：已写入的绝对路径 + 不要提交
}
```

6. README 要改的不止一句：快速开始 A 段（仓库里没有凭证了）、§2.2（改成写文件而不是粘贴 const 块）、参数表 `-hash` 的说明、代码结构里的 `internal/config/`、已知限制里的凭据条目。改完的标准是：照 README 从零 clone 能跑起来，且全程不需要手工编辑 `config.go`。

**轮换步骤见 §8。**

### 5.2 cookie 路径（SR-7，未排期）

**现状**：`internal/auth/auth.go` 的 `setCookie`/`clearCookie` 都是 `Path: "/"`，所以 SR-7 没做。下面是若要做时的目标态，动手前先确认排期（需求 §9 的 M1 只含 SR-1/2/3，SR-7 没排进任何里程碑）。

```go
// SetCookie / ClearCookie
Path: "/admin",
```

部署后浏览器里会残留 `Path=/` 的旧 cookie。处理方式：`ServeHTTP` 入口检查一次——如果请求同时带 `Path=/` 的旧 cookie 和 `Path=/admin` 的新 cookie，清掉旧路径的。或者更简单：部署说明里写“退出登录一次”。

**推论**：`/f/...` 不带 cookie，所以 `serveCourseware` 无法判断登录状态。所有“是否登录”的判断都放在父页面的 API 请求里。

### 5.3 新 scope（SR-5）

`auth.ValidMCPScopes` 增加：

```go
"lessons:content": true,
```

创建 token 时校验（实现在 `internal/auth/mcp.go`，`main.go` 的 `createMCPToken` 调用）：

```go
const MaxContentScopeDays = 30

func ValidateContentScopeDays(scopes []string, days int) error {
    for _, s := range scopes {
        if s == "lessons:content" && days > MaxContentScopeDays {
            return fmt.Errorf("含 lessons:content 的 token 有效期不能超过 %d 天", MaxContentScopeDays)
        }
    }
    return nil
}
```

校验放在 `days < 1` 检查之后、写库之前：失败直接返回错误，不落库，也不打印明文。已有 token 不含这个 scope，不受影响；已发出的 token 也不会被追溯缩短。

**一键管理员**：`-mcp-token-admin <名称>` = `root=/` + 全部 scope + `expires_at=0`，客户端输出直接可抄。

**永不过期**：`-mcp-token-days 0` 建的是 `expires_at = 0` 的 token（列表显示 `never`）。站点根 token 允许带 `lessons:content` 且永不过期（SR-5 例外）；子目录 token 仍然 ≤30 天。校验逻辑是「0 或未来时间都放行」，撤销仍然立即生效。带 `lessons:content` 的 token 不允许 0 天——读正文必须有止损期限。注意 SDK 的 Bearer 中间件要求 `TokenInfo.Expiration` 非零，所以实现里给永不过期的 token 填了一个远未来时间，真正的判定仍在数据库字段上。

`-mcp-token-days` 是全局参数，所以带读正文权限的 token 要单独创建一次：

```bash
# 普通写 token，90 天
./homelab-teach -mcp-token-create writer \
  -mcp-token-scopes 'folders:read,folders:create,folders:write,lessons:read,lessons:write,lessons:manage'

# 读正文 token，30 天
./homelab-teach -mcp-token-create reader \
  -mcp-token-scopes 'folders:read,lessons:read,lessons:content' \
  -mcp-token-days 30
```

这里没有"升级已有 token"的命令，加 scope 只能重建。重建后旧 token 要手动撤销。

### 5.4 审计（SR-6）

只记 `get_lesson`。一次 INSERT，异步可接受（但同步更简单，单用户无所谓）。

清理：启动时 `DELETE FROM mcp_audit WHERE created_at < now-90d`。**只做启动时一次**，不加定时器 —— 单用户站点长期不重启时最多多留几十天记录，代价远小于引入后台 goroutine 带来的退出、迁移和测试复杂度。清理失败只打 warn 日志，不影响启动。

### 5.5 限流（SR-3 / SR-4）

**登录**：`globalLimit` 从 60 提到 1200；`maxFailures=5`、`lockDuration=15min` 不变。

**上报**：按 session id 的固定窗口计数，120/分钟/会话 + 600/分钟全站，超限 429 并带 `Retry-After`。不复用 `mcpRateLimiter` 的令牌桶：上报是「要么连发几题、要么长时间不动」的脉冲式流量，固定窗口比令牌桶更容易解释和测试（假时钟可直接推进窗口）。

---

## 6. 部署

### 6.1 构建

```dockerfile
# 不变，但 secrets.go / secrets.local.go 都要在构建上下文里
COPY . .
```

`.dockerignore` 的现有内容是 `data/`、`*.db`、`.git`、`homelab-teach`，不排除 `internal/`，所以两个 secrets 文件都会进镜像。
注意 `secrets.local.go` **必须**进构建上下文：镜像里的二进制要在编译期带上凭证，否则容器启动即报「管理员凭证未配置」。也意味着镜像里含凭证哈希，别把私有镜像推到公共仓库。

### 6.2 迁移

启动时自动跑。`schemaVersion=7`。老库逐级升级，只加表，不动现有数据。

备份先行：部署前 `cp data/app.db data/app.db.pre-v5`。

### 6.3 回滚

- 代码回滚：`docker compose` 用上一个镜像 tag。
- 数据库回滚：新增迁移只加表，旧代码不读新表，可以不动数据库直接回退代码。
- 如果新表写坏了：删掉对应里程碑建的表，把 `user_version` 退回上一级，再回退代码。

---

## 7. 验收命令

```bash
# 1. 迁移
sqlite3 data/app.db 'PRAGMA user_version;'   # M2 后 5，M3 后 6，M4 后 7
sqlite3 data/app.db "SELECT name FROM sqlite_master WHERE type='table' AND name IN ('quiz_attempts','page_views','mcp_audit') ORDER BY name;"
# 期望：三张表都在

# 2. 注入（注入的是一段 IIFE，不是纯 JSON，别按 JSON 匹配）
curl -s http://127.0.0.1:4399/f/2/08-quiz.html | grep -c 'window.__teach'
# 期望：>= 1；再确认元数据与 report 都在
curl -s http://127.0.0.1:4399/f/2/08-quiz.html | grep -o '"file":"[^"]*"'      # 期望："file":"08-quiz.html"
curl -s http://127.0.0.1:4399/f/2/08-quiz.html | grep -c 'function report'      # 期望：1（少了这个就一条记录都不产生）

# 3. 未登录上报
curl -s -o /dev/null -w '%{http_code}\n' -X POST \
  -H 'Content-Type: application/json' \
  -d '{"folder_id":2,"filename":"08-quiz.html","qid":"a1b2c3d4","correct":true}' \
  http://127.0.0.1:4399/admin/api/quiz
# 期望：401

# 4. 登录后上报（先取 cookie）
curl -s -c /tmp/c.txt -X POST -d 'password=...' http://127.0.0.1:4399/admin/login
curl -s -b /tmp/c.txt -o /dev/null -w '%{http_code}\n' -X POST \
  -H 'Content-Type: application/json' \
  -d '{"folder_id":2,"filename":"08-quiz.html","qid":"a1b2c3d4","correct":false,"answer":"C","question":"test","options":["a","b"],"answer_index":0}' \
  http://127.0.0.1:4399/admin/api/quiz
# 期望：204

# 5. 错题聚合
curl -s -b /tmp/c.txt -X POST -H 'Content-Type: application/json' \
  -d '{"folder_id":2,"filename":"08-quiz.html"}' \
  http://127.0.0.1:4399/admin/api/page-context
# 期望：mistakes >= 1，items[].question / options / answer_index 都在

# 6. 读正文审计（需要一个带 lessons:content 的 token）
sqlite3 data/app.db "SELECT tool, page_id, created_at FROM mcp_audit ORDER BY id DESC LIMIT 3;"
# 期望：每次 MCP get_lesson 都有一条 tool='get_lesson'

# 7. 工具数
# 期望：tools/list 返回 16 个（M3；M2 是 12）

# 7b. 课程状态（M3）
curl -s -b /tmp/c.txt -X PUT -H 'Content-Type: application/json' \
  -d '{"mission":"把数据结构补到能闭卷写出来的程度","notes":"教材：严蔚敏"}' \
  http://127.0.0.1:4399/admin/api/courses/2
# 期望：course_folder_id=2、notes_by=human

curl -s -b /tmp/c.txt http://127.0.0.1:4399/admin/api/courses/2
# 期望：mission / notes / notes_by / records / last_viewed 都在

curl -s -b /tmp/c.txt -X POST -H 'Content-Type: application/json' \
  -d '{"body":"今天学完 2.3，窗口那块没懂"}' \
  http://127.0.0.1:4399/admin/api/courses/2/records
# 期望：201 + author=human

# 只追加：改和删都必须 404
curl -s -o /dev/null -w '%{http_code}\n' -b /tmp/c.txt -X DELETE \
  http://127.0.0.1:4399/admin/api/courses/2/records/1
# 期望：404

# 课程根不能嵌套
curl -s -o /dev/null -w '%{http_code}\n' -b /tmp/c.txt -X PUT \
  -H 'Content-Type: application/json' -d '{"mission":"子目录也当课程根"}' \
  http://127.0.0.1:4399/admin/api/courses/3
# 期望：409

# 7c. 课件版本（M4）—— 同一文件名连续覆盖 4 次
curl -s -b /tmp/c.txt http://127.0.0.1:4399/admin/api/pages/<page_id>/revisions
# 期望：3 个 items，最新在前

curl -s -b /tmp/c.txt -X POST http://127.0.0.1:4399/admin/api/pages/<page_id>/restore/<rev_id>
# 期望：200，且课件正文回到那一版；再列版本会多出「回滚前」那一版

# 7d. 导出
curl -s -b /tmp/c.txt -D - http://127.0.0.1:4399/admin/api/export | head -5
# 期望：Content-Disposition: attachment；body 里 folders / course_meta / learning_records / quiz_attempts / pages
#       没有 pages.html，没有 ip

# 7e. 自动备份
ls -l data/backups/auto-*.db
# 期望：今天一份、权限 -rw-------；超过 7 天的会被删

# 7f. 规范页
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:4399/guide
# 期望：200（匿名可看）

# 8. cookie 路径隔离（未排期：现状 Path=/，这一条不满足；见 §5.2）
curl -s http://127.0.0.1:4399/f/2/08-quiz.html -H 'Cookie: sid=...' -o /dev/null -w '%{http_code}\n'
# 课件本身仍 200（公开），但课件里的脚本拿不到 cookie；用浏览器 DevTools 验证
```

### 7.5 测试更新清单（容易漏）

现有测试里有五处硬编码，里程碑推进时必须同步改。不改就是红的：

| 文件 | 位置 | M4（当前） |
|---|---|---|
| `internal/db/db_test.go` | `TestMigrateFromV1` / `V2ToCurrent` / `V3ToCurrent` / `V5ToCurrent` | `version != 7` |
| `internal/server/server_test.go` | `TestEndToEnd` 开头 | `version != 7` |
| `internal/server/mcp_test.go` | `TestMCPLegacySSETransport` | `len(tools.Tools) != 19` |
| `internal/server/mcp_test.go` | `TestMCPInitializeAndListTools` 的工具名白名单 | `len(names) != 19` |
| `README.md` | §1 当前状态、§2 验收第 4 条、§2.7「可用工具」 | 「19 个 MCP 工具」 |

**测试挂了必须修，不许注释掉、不许跳过、不许改断言绕过去。**

每个里程碑结束跑：

```bash
GOPROXY=https://goproxy.cn,direct go test -count=1 ./...
```

当前基线（2026-11-24 M4 实测，73 个测试全过）：

```
ok  	homelab-teach	0.003s
ok  	homelab-teach/internal/auth	0.003s
ok  	homelab-teach/internal/config	0.002s
ok  	homelab-teach/internal/db	0.034s
ok  	homelab-teach/internal/server	0.557s
```

---

## 8. M1 操作手册（止血）

**顺序不能颠倒。**

### 8.1 备份

```bash
cd ~/go_learn/homelab-teach
cp data/app.db data/app.db.pre-m1-$(date +%Y%m%d)
```

### 8.2 拆 secrets

```bash
# 1. secrets.go 新建：变量 + 空值（进 git）
cat > internal/config/secrets.go <<'EOF'
package config

// 真值由 secrets.local.go 的 init() 覆盖，见 README。
var (
    adminSalt  = ""
    adminHash  = ""
    adminIters = 600000
    pwdSecret  = ""
)
EOF

# 2. 从 config.go 删除原有四个 const（站点域名也不写死）

# 3. 加 .gitignore（备份文件同样是凭证）
printf '%s\n' '/internal/config/secrets.local.go' '/internal/config/secrets.local.go.*' >> .gitignore
```

改完先编译一次，确认没有“重复定义”或“未使用”的错误：

```bash
go build ./...
```

### 8.3 轮换

```bash
# 生成新密码（24 位）
openssl rand -base64 18

# 运行 -hash，输入新密码
# 程序会把结果写进 internal/config/secrets.local.go
go run . -hash

# 检查
cat internal/config/secrets.local.go
git status --short
# 期望：不出现 secrets.local.go
```

`-hash` 在 `config.Load` 之前就返回，所以凭证为空时也能运行。

### 8.4 提交流程

```bash
git add .gitignore main.go internal/config/secrets.go internal/config/config.go internal/config/config_test.go internal/auth/ratelimit.go README.md
git status --short
# 确认 secrets.local.go 及其 .bak 都不在列表里
git commit -m "security: move credentials out of tracked source"
```

### 8.5 历史清洗（可选但建议）

仓库只有 2 个 commit，重建比 `filter-repo` 更干净：

```bash
# 确认 secrets.local.go 已被 ignore
git status --short

rm -rf .git
git init
git add .
git commit -m "init: re-import with rotated credentials"
git branch -M main
git remote add origin git@github.com:Lonely-Horse/homelab-teach.git
git push -f origin main
```

如果不想丢历史，用 `git filter-repo --replace-text <(echo '旧值==>REDACTED')` 逐条替换。

**注意**：清洗不能替代轮换。已经公开过的值必须视为泄露。

### 8.6 验证

```bash
# 1. 旧密钥算出的签名应失效
# （用旧 pwdSecret 生成签名，访问私有课件，期望 404）

# 2. 新密码能登录
curl -s -c /tmp/c.txt -X POST -d 'password=新密码' http://127.0.0.1:4399/admin/login
curl -s -b /tmp/c.txt -o /dev/null -w '%{http_code}\n' http://127.0.0.1:4399/admin/
# 期望：200

# 3. 版本库无真值（secrets.local.go 未被跟踪，git grep 不会搜到它）
git grep -nE 'admin(Hash|Salt)\s*=\s*"[A-Za-z0-9+/=]{20,}"'
# 期望：无输出
```

### 8.7 登录配额

`internal/auth/ratelimit.go`：

```go
globalLimit  = 1200   // 原 60
```

同时把 `Allow` 的全局计数改成只在“这是登录尝试”时增加——当前实现就是这样，不用改逻辑，只改常量。

---

## 9. 未决

| 事项 | 说明 |
|---|---|
| 旧 cookie 清理 | 部署后是否自动清 `Path=/` 的残留，还是靠“退出再登录一次” |
| 错题列表分页 | v1 不分页，超过 100 条截断 |
| 审计日志的查询界面 | v1 只存不展示，需要时用 SQL 看 |
| 备份目录权限 | 容器内 UID 1000，`data/backups` 需要同样属主 |
| `page_views` 的增长 | 单用户每天最多几十条，一年几千条，暂不清理 |

---

*本文档与 `REQUIREMENTS-v2.md` 配套。需求变更时，先改需求文档，再改本文档。*
