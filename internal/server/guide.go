package server

import (
	"context"
	"html"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// lessonGuideURI 是规范全文在 MCP 里的地址（L2）。
const lessonGuideURI = "teach://guide/lesson-format"

// lessonGuideBrief 是 L1：客户端 initialize 时默认下发的精简版。
// 必须短（客户端可能截断），且必须明确要求先读完整版 —— 否则 AI 会凭记忆写。
const lessonGuideBrief = `本站的课件必须遵循《课件写作规范》。写课件之前，先调用 get_lesson_guide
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
交付前跑自检清单。`

// registerGuideResource 注册 L2（resource）与 L3（prompt）。
// L1 在 newMCPEndpoint 里通过 ServerOptions.Instructions 下发，
// L4 是 get_lesson_guide 工具（在 mcp_tools.go 注册）。
func registerGuideResource(server *mcp.Server, s *Server) {
	server.AddResource(&mcp.Resource{
		URI:         lessonGuideURI,
		Name:        "lesson-format",
		Title:       "课件写作规范",
		Description: "写任何课件之前必须先读完的完整规范：文件形态、题目结构、上报钩子、动画与自检清单。",
		MIMEType:    "text/markdown",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{
				URI:      lessonGuideURI,
				MIMEType: "text/markdown",
				Text:     s.lessonGuide,
			}},
		}, nil
	})

	server.AddPrompt(&mcp.Prompt{
		Name:        "write_lesson",
		Title:       "写一份课件",
		Description: "按《课件写作规范》写一份单文件 HTML 课件，附带本次任务的课号、主题与目标目录。",
		Arguments: []*mcp.PromptArgument{
			{Name: "topic", Title: "主题", Description: "这一课讲什么", Required: true},
			{Name: "lesson_number", Title: "课号", Description: "第几课，两位数字，例如 07", Required: true},
			{Name: "folder_path", Title: "目标目录", Description: "相对 token 根的目录路径，例如 数据结构/第3章", Required: true},
		},
	}, func(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		args := req.Params.Arguments
		text := "请为「" + strings.TrimSpace(args["topic"]) + "」写一份课件，这是第 " +
			strings.TrimSpace(args["lesson_number"]) + " 课，放进 " + strings.TrimSpace(args["folder_path"]) + "。\n\n" +
			"严格遵守《课件写作规范》，特别是：\n" +
			"- 单文件 HTML，CSS/JS 全内联，零外部引用\n" +
			"- 带执行过程的部分做成单步调试器\n" +
			"- 每处动画之前先写清楚“怎么看”\n" +
			"- 题目用 QS 数组，带解析，答完调 window.__teach.report\n\n" +
			"写完先跑一遍自检清单，再上传。\n\n" +
			"完整规范（必须读完再写，不要凭记忆）：\n\n" + s.lessonGuide

		return &mcp.GetPromptResult{
			Description: "写课件：规范全文 + 本次任务参数",
			Messages: []*mcp.PromptMessage{{
				Role:    mcp.Role("user"),
				Content: &mcp.TextContent{Text: text},
			}},
		}, nil
	})
}

// handleGuidePage 让规范不依赖 MCP 也能在浏览器里看（FR-11 验收 4）。
// 不做 Markdown 渲染：多一个解析器不值得，包在 <pre> 里照样能读、能复制。
func (s *Server) handleGuidePage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write([]byte(`<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>课件写作规范</title>
<style>
body{margin:0;padding:24px;background:#fbfbfa;color:#1c1c1c;
  font:15px/1.7 -apple-system,"Segoe UI","Noto Sans CJK SC",system-ui,sans-serif}
main{max-width:900px;margin:0 auto}
pre{white-space:pre-wrap;word-break:break-word;background:#fff;border:1px solid #e3e3e0;
  border-radius:10px;padding:18px 20px;font:13px/1.75 ui-monospace,SFMono-Regular,Menlo,monospace}
@media (prefers-color-scheme: dark){
  body{background:#161615;color:#e8e8e6}
  pre{background:#1f1f1e;border-color:#33332f}
}
</style></head>
<body><main><pre>` + html.EscapeString(s.lessonGuide) + `</pre></main></body></html>`))
}
