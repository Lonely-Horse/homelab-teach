package server

import (
	"bytes"
	"strings"
	"testing"
)

func TestInjectPageMetaIntoHead(t *testing.T) {
	html := []byte(`<!doctype html><html><head lang="zh"><title>第 1 课</title></head><body>正文</body></html>`)
	out := injectPageMeta(html, "pid123", 7, "01.html")

	if !bytes.Contains(out, []byte("window.__teach")) {
		t.Fatal("runtime not injected")
	}
	if !bytes.Contains(out, []byte(`"folder":7`)) || !bytes.Contains(out, []byte(`"file":"01.html"`)) {
		t.Fatalf("metadata wrong: %s", out)
	}
	if !bytes.Contains(out, []byte("function report")) {
		t.Fatal("report function missing: lessons would silently record nothing")
	}
	// 超长题干/选项必须在客户端先截断，否则服务端会 400/413 静默丢记录。
	for _, want := range []string{"function clamp(", "clamp(p.question || '', 2000)", "clamp(o, 500)", "Array.from"} {
		if !bytes.Contains(out, []byte(want)) {
			t.Fatalf("runtime missing %q: long questions/options would be dropped silently", want)
		}
	}
	// 上报成功要回消息给外层，否则工具栏的「本课 N 道错题」永远停在打开那一刻。
	for _, want := range []string{"teach:quiz-reported", "else if (r.ok)", "window.location.origin"} {
		if !bytes.Contains(out, []byte(want)) {
			t.Fatalf("runtime missing %q: mistake count would not refresh after answering", want)
		}
	}
	headEnd := bytes.Index(out, []byte("</head>"))
	if headEnd < 0 || bytes.Index(out, []byte("window.__teach")) > headEnd {
		t.Fatal("runtime must be injected before </head>")
	}
	// 原文必须原样保留在注入点之后。
	if !bytes.Contains(out, []byte("<title>第 1 课</title></head><body>正文</body>")) {
		t.Fatalf("original document damaged: %s", out)
	}
}

func TestInjectPageMetaWithoutHead(t *testing.T) {
	out := injectPageMeta([]byte(`<p>裸片段</p>`), "pid", 1, "x.html")
	if !bytes.HasPrefix(out, []byte("<script>")) {
		t.Fatalf("expected script first, got %s", out[:20])
	}
	if !bytes.HasSuffix(out, []byte(`<p>裸片段</p>`)) {
		t.Fatal("original fragment lost")
	}
}

func TestInjectPageMetaEscapesClosingTags(t *testing.T) {
	// 文件名里带 </script> 时不能提前闭合脚本块。
	out := injectPageMeta([]byte(`<html><head></head><body></body></html>`), "pid", 1, `x</script><b>.html`)
	if bytes.Contains(out, []byte("</script><b>")) {
		t.Fatal("filename must be JSON-escaped inside the injected script")
	}
	if !bytes.Contains(out, []byte(`x\u003c/script\u003e\u003cb\u003e.html`)) {
		t.Fatalf("expected escaped filename, got %s", out)
	}
	if bytes.Count(out, []byte("</script>")) != 1 {
		t.Fatalf("script should close exactly once, got %d", bytes.Count(out, []byte("</script>")))
	}
}

func TestSafeNext(t *testing.T) {
	ok := []string{"/admin/", "/#/f/2/01.html", "/admin/api/tree"}
	for _, in := range ok {
		if got := safeNext(in); got != in {
			t.Fatalf("safeNext(%q) = %q, want unchanged", in, got)
		}
	}
	bad := []string{"", "//evil.example", "https://evil.example", "/a\\b", "/a\r\nSet-Cookie:x", strings.Repeat("/a", 300)}
	for _, in := range bad {
		if got := safeNext(in); got != "" {
			t.Fatalf("safeNext(%q) = %q, want empty", in, got)
		}
	}
}
