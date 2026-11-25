package main

import (
	"strings"
	"testing"
)

// 规范只有一份：main 用 go:embed 读进二进制，再交给 server 做四层下发。
// 这个测试保证「编译进去的真的是那份规范」，而不是空串或旧内容。
func TestLessonGuideEmbedded(t *testing.T) {
	if len(lessonGuideDoc) < 2000 {
		t.Fatalf("规范只有 %d 字节，疑似嵌入失败", len(lessonGuideDoc))
	}
	for _, want := range []string{
		"课件写作规范",
		`<meta name="lesson"`,
		"window.__teach.report",
		"单文件 HTML",
	} {
		if !strings.Contains(lessonGuideDoc, want) {
			t.Fatalf("规范里缺少 %q", want)
		}
	}
}
