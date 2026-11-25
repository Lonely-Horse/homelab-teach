package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homelab-teach/internal/config"
)

// L1 的精简版必须短（客户端可能截断），且必须点明「先读完整规范」。
func TestLessonGuideBriefIsSmallAndPointsToFullGuide(t *testing.T) {
	if n := len(lessonGuideBrief); n > 1000 {
		t.Fatalf("instructions 精简版 %d 字节，太长（目标 <1000）", n)
	}
	for _, want := range []string{"get_lesson_guide", "teach://guide/lesson-format", "三条硬约束", "window.__teach.report"} {
		if !strings.Contains(lessonGuideBrief, want) {
			t.Fatalf("精简版缺少 %q", want)
		}
	}
}

// 绝对链接由请求头推导：没有 Host 就返回空串，调用方退回相对路径。
func TestMCPBaseURL(t *testing.T) {
	cases := []struct {
		name string
		hdr  http.Header
		want string
	}{
		{"正常反代", http.Header{"X-Forwarded-Host": {"teach.example.com"}, "X-Forwarded-Proto": {"https"}}, "https://teach.example.com"},
		{"多值取第一个", http.Header{"X-Forwarded-Host": {"a.test, b.test"}, "X-Forwarded-Proto": {"https"}}, "https://a.test"},
		{"协议缺失按 http", http.Header{"X-Forwarded-Host": {"100.64.0.5:4399"}}, "http://100.64.0.5:4399"},
		{"异常协议按 http", http.Header{"X-Forwarded-Host": {"x.test"}, "X-Forwarded-Proto": {"gopher"}}, "http://x.test"},
		{"没有 Host", http.Header{}, ""},
	}
	srv := &Server{}
	for _, c := range cases {
		req := &mcp.CallToolRequest{Extra: &mcp.RequestExtra{Header: c.hdr}}
		if got := srv.mcpBaseURL(req); got != c.want {
			t.Fatalf("%s: mcpBaseURL = %q, want %q", c.name, got, c.want)
		}
	}
	if got := srv.mcpBaseURL(nil); got != "" {
		t.Fatalf("nil request = %q, want empty", got)
	}

	// 配置了站点地址就以它为准（生产唯一真相），不再看请求头。
	configured := &Server{cfg: &config.Config{Origin: "https://teach.example.com"}}
	req := &mcp.CallToolRequest{Extra: &mcp.RequestExtra{Header: http.Header{
		"X-Forwarded-Host": {"internal.local"}, "X-Forwarded-Proto": {"http"},
	}}}
	if got := configured.mcpBaseURL(req); got != "https://teach.example.com" {
		t.Fatalf("configured origin = %q", got)
	}
}
