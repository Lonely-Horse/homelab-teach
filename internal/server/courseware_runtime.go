package server

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// teachRuntimeTemplate 注入到每份课件的 <head> 里。
//
// 它同时提供元数据和 report：只注入元数据、不给 report，
// 课件里的 `if (window.__teach && window.__teach.report)` 会把上报静默跳过，
// 结果是一条记录都不产生，而且没有任何报错。
//
// 上报失败一律静默（catch、非 401 不处理）：答题体验不能被网络问题打断。
// 401 会 postMessage 给外层页面，用来显示「未登录，本次不记录」；
// 成功后也回一条，外层据此刷新「本课 N 道错题」——数字不能停在打开课件那一刻。
const teachRuntimeTemplate = `<script>
window.__teach = (function(){
  var meta = %s;
  // 服务端按「题干 2000 字、选项 8 项 ×500 字」校验。这里先按 rune 截断，
  // 否则一道选项很长（比如整段代码）的题会被 400 丢掉，而且课件侧毫无提示。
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
    // 选项被截到 8 项后，原来的下标可能越界；越界就退化成「未知」，
    // 不能让整条记录因为一个下标丢掉。
    if (body.answer_index < -1 || body.answer_index >= body.options.length) {
      body.answer_index = -1;
    }
    fetch('/admin/api/quiz', {
      method: 'POST',
      credentials: 'same-origin',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify(body)
    }).then(function(r){
      if (window.parent === window) return;
      if (r.status === 401) {
        window.parent.postMessage({type: 'teach:unauth'}, window.location.origin);
      } else if (r.ok) {
        window.parent.postMessage({type: 'teach:quiz-reported'}, window.location.origin);
      }
    }).catch(function(){});
  }
  meta.report = report;
  return meta;
})();
</script>`

// injectPageMeta 把运行时脚本插到 <head ...> 之后；没有 head 就放到最前面。
// json.Marshal 会把 <、>、& 转成 \u003c 之类的转义，
// 文件名里即使有特殊字符也不会提前闭合 script 块。
func injectPageMeta(html []byte, pageID string, folderID int64, filename string) []byte {
	meta, err := json.Marshal(map[string]any{
		"page":   pageID,
		"folder": folderID,
		"file":   filename,
	})
	if err != nil {
		// 三个字段都是简单类型，编码失败意味着程序有问题；宁可不注入也不能写坏页面。
		return html
	}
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
