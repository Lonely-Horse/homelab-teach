'use strict';

const $ = (id) => document.getElementById(id);

const TREE_KEY = 'tree_expanded';

function loadExpandedSet() {
  try {
    const raw = localStorage.getItem(TREE_KEY);
    if (!raw) return null;
    const ids = JSON.parse(raw);
    if (!Array.isArray(ids)) return null;
    return new Set(ids.map(Number).filter((n) => Number.isFinite(n)));
  } catch (e) {
    return null;
  }
}

function saveExpandedSet() {
  try {
    localStorage.setItem(TREE_KEY, JSON.stringify([...state.expanded]));
  } catch (e) { /* 隐私模式禁用 storage：忽略 */ }
}

const savedExpanded = loadExpandedSet();

const state = {
  folders: [],
  byId: new Map(),
  pages: new Map(),
  expanded: savedExpanded || new Set(),
  expandInit: false,
  expandFromSaved: savedExpanded !== null,
  current: null,
  currentPages: [],
  searchTimer: 0,
  searchSeq: 0,
  treeLoaded: false,
  mistakes: [],
  quizSeq: 0,
  mistakeSeq: 0,       // 错题请求的序号：后发的响应优先，避免慢响应把数字刷回去
  currentPage: null,   // 正在看的课件；答题上报后据此刷新本课错题
  mistakeTimer: 0,     // 连续答题合并刷新用
  admin: null,   // null=未探测；true=管理员会话（外壳也能看私有课件）；false=匿名
};

/* ---------------- 基础工具 ---------------- */

async function api(path, options) {
  const res = await fetch(path, Object.assign({
    headers: { 'Accept': 'application/json' },
    credentials: 'same-origin',
  }, options || {}));
  let data = null;
  if (res.status !== 204) {
    try { data = await res.json(); } catch (e) { /* ignore */ }
  }
  if (!res.ok) {
    const msg = data && data.message ? data.message : ('HTTP ' + res.status);
    const err = new Error(msg);
    err.status = res.status;
    err.code = data && data.code;
    throw err;
  }
  return data;
}

function formatSize(n) {
  if (n < 1024) return n + ' B';
  if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KB';
  return (n / 1024 / 1024).toFixed(1) + ' MB';
}

function pageHash(folderID, filename) {
  return '#/f/' + folderID + '/' + encodeURIComponent(filename);
}

/* ---------------- 主题 ---------------- */

function themeMode() {
  try { return localStorage.getItem('theme') || 'system'; } catch (e) { return 'system'; }
}

function applyTheme(mode) {
  const dark = mode === 'dark' ||
    (mode === 'system' && window.matchMedia('(prefers-color-scheme: dark)').matches);
  document.documentElement.dataset.theme = dark ? 'dark' : 'light';
  document.documentElement.dataset.themeMode = mode;
  try { localStorage.setItem('theme', mode); } catch (e) { /* ignore */ }
  const btn = $('themeBtn');
  if (btn) {
    const next = dark ? '亮色' : '暗色';
    btn.title = '切换到' + next;
    btn.setAttribute('aria-label', '切换到' + next);
  }
}

// 按「当前看到的颜色」翻转，而不是按存储的模式轮换：
// 原来的 light → dark → system 在系统本身是暗色时，「切到 system」看起来毫无变化，
// 于是切回亮色要点两次。
function toggleTheme() {
  const isDark = document.documentElement.dataset.theme === 'dark';
  applyTheme(isDark ? 'light' : 'dark');
}

/* ---------------- 路由 ---------------- */

function parseHash() {
  let h = location.hash ? location.hash.slice(1) : '/';
  if (!h) h = '/';
  if (h === '/' || h === '/home') return { view: 'home' };
  if (h === '/about') return { view: 'about' };
  if (h === '/course') return { view: 'course' };
  const m = h.match(/^\/f\/(\d+)\/(.+)$/);
  if (m) {
    let filename = m[2];
    try { filename = decodeURIComponent(filename); } catch (e) { /* keep */ }
    return { view: 'page', folderID: Number(m[1]), filename: filename };
  }
  return { view: 'home' };
}

function setActiveNav(view) {
  const target = (view === 'page' || view === 'course') ? 'course' : view;
  document.querySelectorAll('.topbar nav a[data-nav]').forEach((a) => {
    a.classList.toggle('active', a.dataset.nav === target);
  });
}

async function route() {
  const r = parseHash();
  setActiveNav(r.view);
  closeSearch();
  closeDrawer();

  if (r.view === 'home' || r.view === 'about') {
    await showSite(r.view);
    return;
  }
  if (r.view === 'course') {
    await openCourseIndex();
    return;
  }
  await openPage(r.folderID, r.filename);
}

async function showSite(slug) {
  document.body.classList.remove('course-mode');
  $('homeView').hidden = false;
  $('courseView').hidden = true;
  $('siteTitle').textContent = '';
  $('siteBody').textContent = '加载中…';
  try {
    const data = await api('/api/site/' + encodeURIComponent(slug));
    $('siteTitle').textContent = data.title;
    $('siteBody').textContent = data.body;
    document.title = data.title;
  } catch (err) {
    $('siteTitle').textContent = '加载失败';
    $('siteBody').textContent = err.message;
    document.title = '加载失败';
    return;
  }
}

async function openCourseIndex() {
  await ensureTree();
  const last = readLastPage();
  if (last && last.folderID) {
    try {
      const pages = await ensurePages(last.folderID);
      if (pages.some((p) => p.filename === last.filename)) {
        location.replace(pageHash(last.folderID, last.filename));
        return;
      }
    } catch (e) { /* fall through */ }
  }
  const first = await firstVisiblePage();
  if (first) {
    location.replace(pageHash(first.folder_id, first.filename));
    return;
  }
  showCourseShell();
  resetQuizUI();
  state.currentPage = null;
  state.current = null;
  state.currentPages = [];
  $('view').hidden = true;
  $('view').removeAttribute('src');
  $('stageEmpty').hidden = false;
  $('stageEmpty').textContent = '还没有可见的课件';
  $('courseTitle').textContent = '课件';
  $('prevBtn').disabled = true;
  $('nextBtn').disabled = true;
  renderTree();
}

function readLastPage() {
  try {
    const raw = localStorage.getItem('last_page') || '';
    const m = raw.match(/^#\/f\/(\d+)\/(.+)$/);
    if (!m) return null;
    return { folderID: Number(m[1]), filename: decodeURIComponent(m[2]) };
  } catch (e) {
    return null;
  }
}

async function firstVisiblePage() {
  const folders = state.folders.slice().sort((a, b) => a.sort - b.sort || a.id - b.id);
  for (const f of folders) {
    const pages = await ensurePages(f.id).catch(() => []);
    if (pages.length) return pages[0];
  }
  return null;
}

async function openPage(folderID, filename) {
  showCourseShell();
  await ensureTree();
  let pages = [];
  try {
    pages = await ensurePages(folderID);
  } catch (err) {
    showStageMessage(err.message);
    return;
  }
  const idx = pages.findIndex((p) => p.filename === filename);
  if (idx < 0) {
    state.current = null;
    state.currentPages = pages;
    showStageMessage('课件不存在或不可见');
    renderTree();
    return;
  }
  state.current = pages[idx];
  state.currentPages = pages;
  state.expanded.add(folderID);
  expandAncestors(folderID);
  saveExpandedSet();
  renderTree();

  const page = pages[idx];
  const label = /^第\s*\d+\s*课/.test(page.title)
    ? page.title
    : '第 ' + (idx + 1) + ' 课 · ' + page.title;
  $('courseTitle').textContent = label;
  $('prevBtn').disabled = idx <= 0;
  $('nextBtn').disabled = idx >= pages.length - 1;
  $('stageEmpty').hidden = true;
  $('view').hidden = false;
  $('view').src = '/f/' + page.folder_id + '/' + encodeURIComponent(page.filename);
  loadPageContext(page);
  document.title = page.title + ' · 课件';
  try { localStorage.setItem('last_page', pageHash(page.folder_id, page.filename)); } catch (e) { /* ignore */ }
}

/* ---------------- 答题：错题提示与未登录提示 ---------------- */

function resetQuizUI() {
  state.mistakes = [];
  state.quizSeq++;
  const btn = $('mistakeBtn');
  btn.hidden = true;
  btn.setAttribute('aria-expanded', 'false');
  btn.textContent = '本课 0 道错题';
  $('mistakePanel').hidden = true;
  $('mistakeList').textContent = '';
  $('unauthHint').hidden = true;
  $('courseChip').hidden = true;
  $('courseChip').setAttribute('aria-expanded', 'false');

  $('lastViewed').hidden = true;
}

// loadPageContext 记一次打开并取本课错题。未登录时接口 401，静默不显示任何东西。
function loadPageContext(page) {
  state.currentPage = { folder_id: page.folder_id, filename: page.filename };
  resetQuizUI();
  const seq = state.quizSeq;
  const mseq = state.mistakeSeq;
  fetch('/admin/api/page-context', {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ folder_id: page.folder_id, filename: page.filename }),
  }).then(function (res) {
    return res.ok ? res.json() : null;
  }).then(function (data) {
    if (!data || seq !== state.quizSeq) return;   // 期间已切到别的课件
    if (mseq === state.mistakeSeq) setMistakes(data.items || []);   // 更晚的刷新请求优先
    setCourseInfo(data.course || null);
    setLastViewed(data.last_viewed || null);
  }).catch(function () { /* 网络问题不打扰阅读 */ });
}

// 每答一题，课件的 report 会 postMessage 通知外层；连续点几题合并成一次刷新。
function scheduleMistakeRefresh() {
  if (!state.currentPage) return;
  clearTimeout(state.mistakeTimer);
  state.mistakeTimer = setTimeout(refreshMistakes, 800);
}

// refreshMistakes 只更新错题，不动课程信息与「上次学到哪」。
// page-context 本身是幂等的（打开记录按天去重），直接复用它，不再开一条新接口。
async function refreshMistakes() {
  state.mistakeTimer = 0;
  const page = state.currentPage;
  if (!page) return;
  const seq = state.quizSeq;
  const mseq = ++state.mistakeSeq;
  try {
    const res = await fetch('/admin/api/page-context', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(page),
    });
    if (!res.ok) return;
    const data = await res.json();
    if (seq !== state.quizSeq || mseq !== state.mistakeSeq) return;   // 期间已切课件或又发了新请求
    setMistakes(data.items || []);
  } catch (e) { /* 错题数字不是阅读的前置条件 */ }
}

function setMistakes(items) {
  state.mistakes = items;
  const btn = $('mistakeBtn');
  if (!items.length) {
    btn.hidden = true;
    $('mistakePanel').hidden = true;
    return;
  }
  btn.hidden = false;
  btn.textContent = '本课 ' + items.length + ' 道错题';
  renderMistakeList();
}

function renderMistakeList() {
  const list = $('mistakeList');
  list.textContent = '';
  $('mistakeCount').textContent = String(state.mistakes.length);
  state.mistakes.forEach(function (it) {
    const li = document.createElement('li');
    const q = document.createElement('div');
    q.className = 'mistake-q';
    q.textContent = it.question || '（题干缺失）';   // 纯文本：题干里的 HTML 按字面显示
    const meta = document.createElement('div');
    meta.className = 'mistake-meta';
    meta.textContent = '错 ' + it.wrongs + ' 次';
    if (it.last_answer) {
      // 课件侧约定 answer 是 A/B/C…；万一有人塞了整段文本，也不让面板被撑开。
      meta.appendChild(document.createTextNode(' · 上次选 ' + String(it.last_answer).slice(0, 12)));
    }
    const idx = it.answer_index;
    if (typeof idx === 'number' && idx >= 0 && Array.isArray(it.options) && it.options[idx]) {
      const right = document.createElement('span');
      right.className = 'mistake-answer';
      right.textContent = '正确答案：' + it.options[idx];
      meta.appendChild(document.createTextNode(' · '));
      meta.appendChild(right);
    }
    li.appendChild(q);
    li.appendChild(meta);
    list.appendChild(li);
  });
}

/* 所属课程：只有课程根有 MISSION 时后端才返回 course（FR-6）。 */
/* ---------------- 课程状态：工具栏下拉面板，点字即编辑 ---------------- */

let coursePanelState = { course: null, loaded: false, dirty: false };

function setCourseInfo(course) {
  coursePanelState = { course: course || null, loaded: false, dirty: false };
  updateCourseChip();
  closeCoursePanel();
}

// 只刷新工具栏入口，不动面板状态（保存后课程改名时用）。
function updateCourseChip() {
  const chip = $('courseChip');
  const course = coursePanelState.course;
  if (!course || !course.name) {
    chip.hidden = true;
    chip.textContent = '';
    return;
  }
  chip.hidden = false;
  chip.textContent = course.name;
}

function closeCoursePanel() {
  $('coursePanel').classList.remove('open');
  coursePanelNotice('');
  const chip = $('courseChip');
  if (chip && !chip.hidden) chip.setAttribute('aria-expanded', 'false');
}

function coursePanelNotice(msg, kind) {
  const el = $('coursePanelNotice');
  el.textContent = msg || '';
  el.hidden = !msg;
  el.className = 'course-sheet-notice' + (kind ? ' ' + kind : '');
}

async function toggleCoursePanel(force) {
  const panel = $('coursePanel');
  const open = typeof force === 'boolean' ? force : !panel.classList.contains('open');
  if (!open) {
    closeCoursePanel();
    return;
  }
  const course = coursePanelState.course;
  if (!course) return;
  panel.classList.add('open');
  $('courseChip').setAttribute('aria-expanded', 'true');
  if (coursePanelState.loaded) {
    autoGrowAll();   // 关着的时候量不准，重开时补一次
    return;
  }

  coursePanelNotice('加载中…');
  try {
    const data = await api('/admin/api/courses/' + encodeURIComponent(course.folder_id));
    coursePanelState.loaded = true;
    renderCoursePanel(data);
    coursePanelNotice('');
  } catch (err) {
    coursePanelNotice(err.message, 'err');
  }
}

function renderCoursePanel(data) {
  coursePanelState.data = data;

  const name = data.course_name || data.name || '课程';
  $('coursePanelName').textContent = name;
  $('coursePanelSub').textContent = data.mission ? '' : '还没有 MISSION';
  $('coursePanelSub').hidden = !!data.mission;

  // 有未保存的改动就不回填，免得把正在打的字冲掉。
  if (!coursePanelState.dirty) {
    $('courseMission').value = data.mission || '';
    $('courseNotes').value = data.notes || '';
  }

  $('courseNotesBy').textContent = data.notes_by === 'ai'
    ? '说明最后由 AI 写入'
    : (data.notes_by === 'human' ? '说明最后由你写入' : '');
  $('courseNotesBy').hidden = !data.notes_by;

  const last = $('courseLastViewed');
  last.textContent = '';
  if (data.last_viewed) {
    last.appendChild(document.createTextNode('上次学到 '));
    const link = document.createElement('button');
    link.type = 'button';
    link.className = 'linklike';
    link.textContent = data.last_viewed.title || data.last_viewed.filename;
    link.addEventListener('click', () => {
      closeCoursePanel();
      location.hash = pageHash(data.last_viewed.folder_id, data.last_viewed.filename);
    });
    last.appendChild(link);
    if (data.last_viewed.viewed_at) {
      last.appendChild(document.createTextNode(' · ' + studyStamp(data.last_viewed.viewed_at)));
    }
  } else {
    last.textContent = '还没有打开记录';
  }

  renderCourseRecords(data.records || [], data.record_count || 0);
  setRecordFormEnabled(!!data.mission);
  setCourseDirty(coursePanelState.dirty);
  autoGrowAll();
}

// 改过才亮：保存/撤销按钮和「有未保存的改动」一起跟着走。
function setCourseDirty(dirty) {
  coursePanelState.dirty = !!dirty;
  $('courseDirtyHint').hidden = !coursePanelState.dirty;
  $('courseSaveBtn').disabled = !coursePanelState.dirty;
  $('courseCancelBtn').disabled = !coursePanelState.dirty;
}

// 跟着内容长高：阅读状态下看起来就是一段正文，而不是一个小方框。
// 必须先把高度压到 0 再量：textarea 的 height:auto 会退回到 rows 的行数，量出来永远偏高。
function autoGrow(el) {
  const MAX = 240;
  el.style.height = '0px';
  const chrome = el.offsetHeight - el.clientHeight;   // 上下边框，别漏算
  const full = el.scrollHeight + chrome;
  el.style.height = Math.min(full, MAX) + 'px';
  el.style.overflowY = full > MAX ? 'auto' : 'hidden';
}

// 面板刚打开 / 刚回填时高度还没结算，等一帧再量。
function autoGrowAll() {
  requestAnimationFrame(() => {
    autoGrow($('courseMission'));
    autoGrow($('courseNotes'));
  });
}

// 学习记录挂在课程根上，课程根由 MISSION 定义：没有 MISSION 就没有地方挂，
// 提交必然 400。与其让人打完一段字才看到报错，不如直接关掉输入框并说清原因。
function setRecordFormEnabled(enabled) {
  $('courseRecordBody').disabled = !enabled;
  $('courseRecordBtn').disabled = !enabled;
  $('courseRecordBody').placeholder = enabled
    ? '今天学了什么、卡在哪（Ctrl+Enter 追加）'
    : '先在上面写一句 MISSION：这个目录才会变成课程，学习记录才有地方挂';
}

function renderCourseRecords(records, total) {
  const list = $('courseRecordList');
  list.textContent = '';
  // 后端只给最近 20 条，总数是单独统计的：拿 len(records) 当总数会一直显示 20 条。
  const n = typeof total === 'number' && total > 0 ? total : records.length;
  $('courseRecordCount').textContent = n
    ? (n > records.length ? '共 ' + n + ' 条 · 显示最近 ' + records.length + ' 条' : n + ' 条')
    : '';
  if (!records.length) {
    const li = document.createElement('li');
    li.className = 'course-empty';
    li.textContent = '还没有记录。学完一段在这里记一句，或者让 AI 通过 MCP 追加。';
    list.appendChild(li);
    return;
  }
  records.forEach((r) => {
    const li = document.createElement('li');
    if (r.author === 'ai') li.className = 'record-ai';
    const meta = document.createElement('span');
    meta.className = 'record-meta';
    meta.textContent = (r.author === 'ai' ? 'AI' : '人') + ' · ' + studyStamp(r.created_at);
    const body = document.createElement('span');
    body.textContent = r.body;
    li.appendChild(meta);
    li.appendChild(body);
    list.appendChild(li);
  });
}

function studyStamp(unix) {
  if (!unix) return '';
  const d = new Date(unix * 1000);
  const pad = (n) => String(n).padStart(2, '0');
  return d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate()) +
    ' ' + pad(d.getHours()) + ':' + pad(d.getMinutes());
}

function cancelCourseEdits() {
  const data = coursePanelState.data || {};
  $('courseMission').value = data.mission || '';
  $('courseNotes').value = data.notes || '';
  setCourseDirty(false);
  autoGrowAll();
  coursePanelNotice('');
}

async function saveCoursePanel() {
  const course = coursePanelState.course;
  if (!course || !coursePanelState.dirty) return;
  // 没读到服务端状态就保存，会用空 MISSION 覆盖掉真的那一条。
  if (!coursePanelState.loaded) {
    coursePanelNotice('课程状态还没读出来，先别保存', 'err');
    return;
  }
  const btn = $('courseSaveBtn');
  btn.disabled = true;
  btn.textContent = '保存中…';
  try {
    // PUT 直接返回完整的课程状态，不用再 GET 一次；
    // 也不再走 setCourseInfo（那会把面板关掉、状态清空）。
    const data = await api('/admin/api/courses/' + encodeURIComponent(course.folder_id), {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ mission: $('courseMission').value, notes: $('courseNotes').value }),
    });
    coursePanelState.course = {
      folder_id: data.course_folder_id || course.folder_id,
      name: data.course_name || data.name || course.name,
      mission: data.mission,
    };
    updateCourseChip();
    setCourseDirty(false);
    renderCoursePanel(data);   // 回填服务端结果，并刷新记录区的可用状态
    coursePanelNotice('已保存', 'ok');
  } catch (err) {
    coursePanelNotice(err.message, 'err');
  } finally {
    btn.textContent = '保存';
    btn.disabled = !coursePanelState.dirty;
  }
}

async function addCourseRecord() {
  const course = coursePanelState.course;
  if (!course) return;
  const box = $('courseRecordBody');
  const text = box.value.trim();
  if (!text) {
    coursePanelNotice('写一句再追加', 'err');
    box.focus();
    return;
  }
  const btn = $('courseRecordBtn');
  btn.disabled = true;
  btn.textContent = '追加中…';
  try {
    // 直接用 POST 返回的那条记录就地插到最前面：不再多打一次 GET。
    // 之前是「写完再整页重取」，一旦重取失败，记录明明已经存了却提示失败。
    const rec = await api('/admin/api/courses/' + encodeURIComponent(course.folder_id) + '/records', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ body: text }),
    });
    const data = coursePanelState.data || {};
    data.records = [rec].concat(data.records || []);
    data.record_count = (data.record_count || 0) + 1;
    renderCourseRecords(data.records, data.record_count);
    box.value = '';
    coursePanelNotice('已追加', 'ok');
    const first = $('courseRecordList').firstElementChild;
    if (first) {
      first.classList.add('record-new');
      first.scrollIntoView({ block: 'nearest' });
    }
  } catch (err) {
    coursePanelNotice(err.message, 'err');   // 失败时不清空：输入还在
  } finally {
    btn.textContent = '追加';
    btn.disabled = $('courseRecordBody').disabled;   // 没有 MISSION 时保持禁用
  }
}

function setLastViewed(last) {
  const box = $('lastViewed');
  const link = $('lastViewedLink');
  if (!last || !last.filename) {
    box.hidden = true;
    return;
  }
  link.textContent = last.title || last.filename;
  link.onclick = function () {
    location.hash = pageHash(last.folder_id, last.filename);
  };
  box.hidden = false;
}

function toggleMistakePanel(force) {
  if (!state.mistakes.length) return;
  const panel = $('mistakePanel');
  const open = typeof force === 'boolean' ? force : panel.hidden;
  panel.hidden = !open;
  $('mistakeBtn').setAttribute('aria-expanded', open ? 'true' : 'false');
}

// showUnauthHint 只在本次课件里提示一次（FR-5：再答不重复提示）。
function showUnauthHint() {
  const hint = $('unauthHint');
  if (!hint.hidden) return;
  const here = location.pathname + location.hash;
  $('unauthLink').href = '/admin/login?next=' + encodeURIComponent(here);
  hint.hidden = false;
}

function showCourseShell() {
  document.body.classList.add('course-mode');
  $('homeView').hidden = true;
  $('courseView').hidden = false;
}

function showStageMessage(msg) {
  state.currentPage = null;
  resetQuizUI();
  $('view').hidden = true;
  $('view').removeAttribute('src');
  $('stageEmpty').hidden = false;
  $('stageEmpty').textContent = msg;
  $('courseTitle').textContent = '课件';
  $('prevBtn').disabled = true;
  $('nextBtn').disabled = true;
  document.title = '课件';
}

/* ---------------- 课程树 ---------------- */

async function detectAdmin() {
  if (state.admin !== null) return state.admin;
  try {
    await api('/admin/api/tree');
    state.admin = true;
  } catch (e) {
    state.admin = false;
  }
  return state.admin;
}

async function ensureTree(force) {
  if (state.treeLoaded && !force) return;
  await detectAdmin();
  const data = await api(state.admin ? '/admin/api/tree' : '/api/tree');
  state.folders = data.folders || [];
  state.byId = new Map(state.folders.map((f) => [f.id, f]));
  state.treeLoaded = true;

  // 第一次进站：把「有课件的目录」默认展开，否则树上看不到课件，只有文件夹。
  if (!state.expandInit) {
    state.expandInit = true;
    if (!state.expandFromSaved) {
      state.folders.forEach((f) => {
        if ((f.page_count || 0) > 0) state.expanded.add(f.id);
      });
      saveExpandedSet();
    }
    const opened = state.folders.filter((f) => state.expanded.has(f.id));
    await Promise.all(opened.map((f) => ensurePages(f.id).catch(() => [])));
  }
}

async function ensurePages(folderID) {
  if (state.pages.has(folderID)) return state.pages.get(folderID);
  await detectAdmin();
  const data = await api((state.admin ? '/admin/api/pages' : '/api/pages') + '?folder_id=' + encodeURIComponent(folderID));
  const pages = data.items || [];
  state.pages.set(folderID, pages);
  return pages;
}

function childrenOf(parentID) {
  return state.folders
    .filter((f) => {
      if (parentID === 1) {
        return f.parent_id === 1 || !state.byId.has(f.parent_id);
      }
      return f.parent_id === parentID;
    })
    .sort((a, b) => a.sort - b.sort || a.id - b.id);
}

function expandAncestors(folderID) {
  let cur = state.byId.get(folderID);
  let guard = 0;
  while (cur && cur.parent_id !== 1 && guard++ < 64) {
    state.expanded.add(cur.parent_id);
    cur = state.byId.get(cur.parent_id);
  }
}

function renderTree() {
  const root = $('tree');
  root.textContent = '';
  if (!state.folders.length) {
    const empty = document.createElement('div');
    empty.className = 'tree-empty';
    empty.textContent = '还没有公开课程';
    root.appendChild(empty);
    return;
  }
  const list = document.createElement('ul');
  list.className = 'tree';
  renderFolderChildren(1, list);
  root.appendChild(list);
}

function renderFolderChildren(parentID, ul) {
  for (const folder of childrenOf(parentID)) {
    const li = document.createElement('li');
    const row = document.createElement('div');
    row.className = 'tree-row';

    const twist = document.createElement('button');
    twist.type = 'button';
    twist.className = 'twist';
    twist.setAttribute('aria-label', state.expanded.has(folder.id) ? '收起' : '展开');
    twist.textContent = state.expanded.has(folder.id) ? '▾' : '▸';
    twist.addEventListener('click', (ev) => {
      ev.stopPropagation();
      toggleFolder(folder.id);
    });
    row.appendChild(twist);

    const name = document.createElement('button');
    name.type = 'button';
    name.className = 'folder' + (state.current && state.current.folder_id === folder.id ? ' active' : '');
    name.textContent = folder.name;
    name.addEventListener('click', () => toggleFolder(folder.id, true));
    row.appendChild(name);

    if (folder.page_count > 0) {
      const count = document.createElement('span');
      count.className = 'count';
      count.textContent = String(folder.page_count);
      row.appendChild(count);
    }
    li.appendChild(row);

    if (state.expanded.has(folder.id)) {
      const sub = document.createElement('ul');
      renderFolderChildren(folder.id, sub);
      const pages = state.pages.get(folder.id);
      if (pages === undefined) {
        const loading = document.createElement('li');
        loading.className = 'tree-empty';
        loading.textContent = '加载中…';
        sub.appendChild(loading);
        ensurePages(folder.id).then(renderTree).catch(() => {});
      } else {
        for (const page of pages) {
          const pli = document.createElement('li');
          const prow = document.createElement('div');
          prow.className = 'tree-row';
          const spacer = document.createElement('span');
          spacer.className = 'twist';
          prow.appendChild(spacer);
          const link = document.createElement('button');
          link.type = 'button';
          link.className = 'page-link' +
            (state.current && state.current.folder_id === page.folder_id &&
             state.current.filename === page.filename ? ' active' : '');
          link.textContent = page.title;
          link.title = page.filename;
          link.addEventListener('click', () => {
            location.hash = pageHash(page.folder_id, page.filename);
          });
          prow.appendChild(link);
          pli.appendChild(prow);
          sub.appendChild(pli);
        }
      }
      li.appendChild(sub);
    }
    ul.appendChild(li);
  }
}

function toggleFolder(folderID, forceOpen) {
  if (state.expanded.has(folderID) && !forceOpen) {
    state.expanded.delete(folderID);
  } else {
    state.expanded.add(folderID);
    ensurePages(folderID).then(renderTree).catch((err) => {
      console.error(err);
    });
  }
  saveExpandedSet();
  renderTree();
}

/* ---------------- 搜索 ---------------- */

function closeSearch() {
  $('searchResults').hidden = true;
}

async function runSearch(q) {
  const seq = ++state.searchSeq;
  try {
    await detectAdmin();
    const data = await api((state.admin ? '/admin/api/search' : '/api/search') + '?q=' + encodeURIComponent(q));
    if (seq !== state.searchSeq) return;
    renderSearchResults(data);
  } catch (err) {
    if (seq !== state.searchSeq) return;
    const box = $('searchResults');
    box.textContent = '';
    const div = document.createElement('div');
    div.className = 'search-empty';
    div.textContent = err.message;
    box.appendChild(div);
    box.hidden = false;
  }
}

function renderSearchResults(data) {
  const box = $('searchResults');
  box.textContent = '';
  if (!data.items.length) {
    const div = document.createElement('div');
    div.className = 'search-empty';
    div.textContent = '没有找到「' + data.query + '」';
    box.appendChild(div);
    box.hidden = false;
    return;
  }
  for (const item of data.items) {
    const a = document.createElement('a');
    a.className = 'search-result';
    a.href = pageHash(item.folder_id, item.filename);
    const strong = document.createElement('strong');
    strong.textContent = item.title;
    const span = document.createElement('span');
    span.textContent = item.snippet || item.filename;
    a.appendChild(strong);
    a.appendChild(span);
    a.addEventListener('click', () => {
      $('searchInput').value = '';
      closeSearch();
    });
    box.appendChild(a);
  }
  box.hidden = false;
}

/* ---------------- 抽屉 / 全屏 ---------------- */

function openDrawer() {
  document.body.classList.add('drawer-open');
}
function closeDrawer() {
  document.body.classList.remove('drawer-open');
}

/* ---------------- 初始化 ---------------- */

function init() {
  applyTheme(themeMode());
  $('themeBtn').addEventListener('click', toggleTheme);
  $('drawerBtn').addEventListener('click', openDrawer);
  $('backdrop').addEventListener('click', closeDrawer);
  $('backBtn').addEventListener('click', () => { location.hash = '#/'; });
  $('fsBtn').addEventListener('click', () => {
    const stage = $('stage');
    if (document.fullscreenElement) {
      document.exitFullscreen().catch(() => {});
    } else if (stage.requestFullscreen) {
      stage.requestFullscreen().catch(() => {});
    }
  });
  $('courseChip').addEventListener('click', () => {
    toggleCoursePanel().catch(() => {});
  });
  $('coursePanelClose').addEventListener('click', () => closeCoursePanel());
  $('courseCancelBtn').addEventListener('click', () => cancelCourseEdits());
  $('courseSaveBtn').addEventListener('click', () => {
    saveCoursePanel().catch((err) => coursePanelNotice(err.message, 'err'));
  });

  // 点字即编辑：光标进去就能写；动过内容才亮起保存。
  ['courseMission', 'courseNotes'].forEach((id) => {
    const el = $(id);
    el.addEventListener('input', () => {
      autoGrow(el);
      setCourseDirty(true);
    });
    el.addEventListener('keydown', (ev) => {
      if (ev.key === 'Enter' && (ev.ctrlKey || ev.metaKey) && coursePanelState.dirty) {
        ev.preventDefault();
        saveCoursePanel().catch((err) => coursePanelNotice(err.message, 'err'));
      }
    });
  });

  // 点面板外面收起（课件在 iframe 里，那边点击收不到，不算）。
  document.addEventListener('pointerdown', (ev) => {
    const panel = $('coursePanel');
    if (!panel.classList.contains('open')) return;
    const t = ev.target;
    if (t && t.closest && t.closest('#coursePanel, #courseChip')) return;
    closeCoursePanel();
  });

  // 窗口宽度变了换行会变，行高得重新量。
  let growTimer = 0;
  window.addEventListener('resize', () => {
    clearTimeout(growTimer);
    growTimer = setTimeout(() => {
      if ($('coursePanel').classList.contains('open')) autoGrowAll();
    }, 150);
  });
  $('courseRecordBtn').addEventListener('click', () => {
    addCourseRecord().catch((err) => coursePanelNotice(err.message, 'err'));
  });
  $('courseRecordBody').addEventListener('keydown', (ev) => {
    if (ev.key === 'Enter' && (ev.ctrlKey || ev.metaKey)) {
      ev.preventDefault();
      addCourseRecord().catch((err) => coursePanelNotice(err.message, 'err'));
    }
  });
  document.addEventListener('keydown', (ev) => {
    if (ev.key === 'Escape') closeCoursePanel();
  });
  $('mistakeBtn').addEventListener('click', () => toggleMistakePanel());
  $('mistakeClose').addEventListener('click', () => toggleMistakePanel(false));
  window.addEventListener('message', (ev) => {
    if (ev.origin !== location.origin) return;
    if (!ev.data) return;
    if (ev.data.type === 'teach:unauth') showUnauthHint();
    if (ev.data.type === 'teach:quiz-reported') scheduleMistakeRefresh();
  });
  $('prevBtn').addEventListener('click', () => {
    const idx = state.currentPages.findIndex((p) => state.current && p.filename === state.current.filename && p.folder_id === state.current.folder_id);
    if (idx > 0) {
      const p = state.currentPages[idx - 1];
      location.hash = pageHash(p.folder_id, p.filename);
    }
  });
  $('nextBtn').addEventListener('click', () => {
    const idx = state.currentPages.findIndex((p) => state.current && p.filename === state.current.filename && p.folder_id === state.current.folder_id);
    if (idx >= 0 && idx < state.currentPages.length - 1) {
      const p = state.currentPages[idx + 1];
      location.hash = pageHash(p.folder_id, p.filename);
    }
  });

  const search = $('searchInput');
  search.addEventListener('input', () => {
    clearTimeout(state.searchTimer);
    const q = search.value.trim();
    if (!q) {
      closeSearch();
      return;
    }
    state.searchTimer = setTimeout(() => runSearch(q), 250);
  });
  search.addEventListener('keydown', (ev) => {
    if (ev.key === 'Escape') {
      search.value = '';
      closeSearch();
      search.blur();
    }
  });
  document.addEventListener('click', (ev) => {
    const wrap = document.querySelector('.search-wrap');
    if (wrap && !wrap.contains(ev.target)) closeSearch();
  });

  const media = window.matchMedia('(prefers-color-scheme: dark)');
  const onMedia = () => { if (themeMode() === 'system') applyTheme('system'); };
  if (media.addEventListener) media.addEventListener('change', onMedia);
  else if (media.addListener) media.addListener(onMedia);

  window.addEventListener('hashchange', () => { route().catch((err) => console.error(err)); });
  route().catch((err) => {
    console.error(err);
    showStageMessage(err.message);
  });
}

document.addEventListener('DOMContentLoaded', init);
