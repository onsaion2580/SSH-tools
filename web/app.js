'use strict';

const $ = (sel) => document.querySelector(sel);
const bridge = window.api;

/* ------------------------------- 状态容器 ------------------------------- */
// 全局（与具体服务器无关）的状态
const state = {
  hosts: [],
  activeId: null, // 左栏/下拉框里选中的主机
  activeSid: null, // 当前正在看的会话（多设备时靠它切标签）
  sessions: {}, // sid -> 会话对象
  panel: null, // 'cpu' | 'mem' | 'net' | 'route' | 'info'
  sort: { proc: null, conn: 'down' },
  filter: 'all',
  lastErrTs: 0,
};

// 一条会话自己的状态：CPU / 内存 / 终端缓冲全部按 sid 分开存，
// 这样同时连多台服务器时互不干扰，切标签只是换一份数据来画。
function emptySession(sid) {
  return {
    sid,
    id: '',
    name: '',
    host: '',
    state: 'idle', // idle | connecting | ready | closed | error
    connected: false,
    message: '',
    stats: null,
    info: null,
    procs: [],
    conns: [],
    hasBytes: true,
    hist: { cpu: [], down: [], up: [] },
    vols: [],
    ping: [],
    pingLast: null,
    detail: null,
    route: { running: false, hops: [], target: '', tool: '', err: '', ms: 0, count: 0, geoBusy: false, local: '' },
    buf: '', // 终端输出回放缓冲（切回这台设备时重放）
  };
}

const EMPTY_SESSION = emptySession(null);

// S() 永远返回「当前正在看的会话」，没连上时返回一个空壳
function S() {
  const s = state.activeSid && state.sessions[state.activeSid];
  return s || EMPTY_SESSION;
}

function sessionOf(sid) {
  if (!sid) return null;
  if (!state.sessions[sid]) state.sessions[sid] = emptySession(sid);
  return state.sessions[sid];
}

// 独立窗口模式：index.html?panel=cpu&sid=xxx
const QS = new URLSearchParams(location.search);
const PANEL_KIND = QS.get('panel');
const PANEL_SID = QS.get('sid') || '';
const PANEL_SORT = QS.get('sort') || '';
const PANEL_MODE = !!PANEL_KIND;

// 图表统一窗口：15 个采样点 = 近 15 秒（后端每秒采集一次）
const WIN = 15;
const HIST_MAX = WIN;

/* ------------------------------- 工具函数 ------------------------------- */
function fmtBytes(n, digits = 1) {
  if (n == null || !isFinite(n)) return '--';
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
  let i = 0;
  let v = Math.abs(n);
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(v >= 100 || i === 0 ? 0 : digits)} ${units[i]}`;
}
function fmtSpeed(n) {
  if (n == null || !isFinite(n)) return '--';
  return `${fmtBytes(n)}/s`;
}
function fmtPct(n) {
  return n == null || !isFinite(n) ? '--' : n.toFixed(n >= 100 ? 0 : 1);
}
function esc(s) {
  return String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}
function kbToBytes(kb) {
  return (Number(kb) || 0) * 1024;
}
function toast(msg, type = '') {
  const el = $('#toast');
  el.textContent = msg;
  el.className = `toast show ${type}`;
  clearTimeout(toast._t);
  toast._t = setTimeout(() => {
    el.className = 'toast';
  }, 3200);
}

/* ------------------------------- 自绘确认框 ------------------------------- */
let modalResolve = null;

function askConfirm({ title, html, okText = '确定', danger = false }) {
  $('#modalTitle').textContent = title;
  $('#modalText').innerHTML = html;
  const ok = $('#modalOk');
  ok.textContent = okText;
  ok.className = `btn ${danger ? 'danger' : 'primary'}`;
  $('#modalScrim').classList.add('show');
  ok.focus();
  return new Promise((resolve) => {
    modalResolve = resolve;
  });
}

function closeModal(v) {
  $('#modalScrim').classList.remove('show');
  const r = modalResolve;
  modalResolve = null;
  if (r) r(v);
}

$('#modalOk').addEventListener('click', () => closeModal(true));
$('#modalCancel').addEventListener('click', () => closeModal(false));
$('#modalScrim').addEventListener('click', (e) => {
  if (e.target.id === 'modalScrim') closeModal(false);
});

/* ------------------------------- 终端 ------------------------------- */
const term = new Terminal({
  fontFamily: '"Cascadia Mono", "JetBrains Mono", Consolas, "Microsoft YaHei UI", "Microsoft YaHei", monospace',
  fontSize: 13,
  lineHeight: 1.25,
  cursorBlink: true,
  scrollback: 8000,
  allowProposedApi: true,
  theme: {
    background: '#070a0e',
    foreground: '#cddcec',
    cursor: '#4c9aff',
    selectionBackground: 'rgba(76,154,255,0.28)',
    black: '#1b2431',
    red: '#f8636b',
    green: '#34d399',
    yellow: '#f5b544',
    blue: '#4c9aff',
    magenta: '#c084fc',
    cyan: '#38bdf8',
    white: '#dbe6f3',
    brightBlack: '#5b6b7d',
    brightRed: '#ff8a90',
    brightGreen: '#6ee7b7',
    brightYellow: '#ffd166',
    brightBlue: '#7ab8ff',
    brightMagenta: '#d8b4fe',
    brightCyan: '#7dd3fc',
    brightWhite: '#f4f8fc',
  },
});

const fitAddon = new FitAddon.FitAddon();
term.loadAddon(fitAddon);
term.open($('#terminal'));
setTimeout(() => {
  try {
    fitAddon.fit();
  } catch {}
}, 60);

term.onData((data) => {
  const sid = state.activeSid;
  if (sid && S().connected) bridge.ssh.send(sid, data);
});

let fitTimer = null;
const ro = new ResizeObserver(() => {
  clearTimeout(fitTimer);
  fitTimer = setTimeout(() => {
    try {
      fitAddon.fit();
      if (state.activeSid && S().connected) bridge.ssh.resize(state.activeSid, term.cols, term.rows);
    } catch {}
  }, 80);
});
ro.observe($('#terminal'));

// 终端输出：写入对应会话的缓冲；正好在看这台设备就顺手写进屏幕上
bridge.ssh.onData((data, sid) => {
  const s = sessionOf(sid);
  if (!s) return;
  const text = typeof data === 'string' ? data : new TextDecoder().decode(data);
  s.buf = (s.buf + text).slice(-400000);
  if (sid === state.activeSid && !PANEL_MODE) term.write(text);
});

// 点终端区域任何地方都把焦点交回终端（否则按键会落到按钮/页面上）
$('#terminal').addEventListener('mousedown', (e) => {
  if (e.button === 0) setTimeout(() => term.focus(), 0);
});
window.addEventListener('focus', () => {
  if (S().connected) term.focus();
});

/* ---------------------------- 复制 / 粘贴 ---------------------------- */
async function copySelection() {
  const sel = term.getSelection();
  if (!sel) return false;
  await bridge.clip.write(sel);
  toast(`已复制 ${sel.length} 个字符`, 'ok');
  return true;
}

async function pasteClipboard() {
  const text = await bridge.clip.read();
  if (!text) return;
  term.paste(text);
}

// Ctrl+Shift+C 复制 / Ctrl+V、Shift+Insert 粘贴；无选中时 Ctrl+C 仍然发送 ^C
term.attachCustomKeyEventHandler((e) => {
  if (e.type !== 'keydown') return true;
  const mod = e.ctrlKey || e.metaKey;
  const code = e.code || '';
  if (mod && e.shiftKey && code === 'KeyC') {
    e.preventDefault();
    copySelection();
    return false;
  }
  if (mod && !e.shiftKey && code === 'KeyC') {
    if (term.hasSelection()) {
      e.preventDefault();
      copySelection();
      return false;
    }
    return true;
  }
  if (mod && (code === 'KeyV' || (e.shiftKey && code === 'KeyV'))) {
    // 自己处理粘贴，并阻止 Chromium 再触发一次原生粘贴（否则会贴两遍）
    e.preventDefault();
    pasteClipboard();
    return false;
  }
  if (!mod && e.shiftKey && code === 'Insert') {
    e.preventDefault();
    pasteClipboard();
    return false;
  }
  if (mod && !e.shiftKey && code === 'Insert') {
    // Windows 习惯的复制键
    if (term.hasSelection()) {
      e.preventDefault();
      copySelection();
      return false;
    }
  }
  if (mod && (code === 'Equal' || code === 'NumpadAdd')) {
    e.preventDefault();
    setFontSize(term.options.fontSize + 1);
    return false;
  }
  if (mod && (code === 'Minus' || code === 'NumpadSubtract')) {
    e.preventDefault();
    setFontSize(term.options.fontSize - 1);
    return false;
  }
  if (mod && code === 'Digit0') {
    e.preventDefault();
    setFontSize(13);
    return false;
  }
  return true;
});

/* ------------------------- 字号缩放 Ctrl+滚轮 ------------------------- */
const FONT_KEY = 'sshconsole.fontSize';
function setFontSize(px) {
  const size = Math.max(9, Math.min(28, Math.round(px)));
  term.options.fontSize = size;
  try {
    localStorage.setItem(FONT_KEY, String(size));
  } catch {}
  try {
    fitAddon.fit();
    if (state.activeSid && S().connected) bridge.ssh.resize(state.activeSid, term.cols, term.rows);
  } catch {}
}
(() => {
  let saved = 0;
  try {
    saved = Number(localStorage.getItem(FONT_KEY)) || 0;
  } catch {}
  if (saved) setFontSize(saved);
})();

$('#terminal').addEventListener(
  'wheel',
  (e) => {
    if (!e.ctrlKey) return;
    e.preventDefault();
    setFontSize(term.options.fontSize + (e.deltaY < 0 ? 1 : -1));
  },
  { passive: false }
);

// 客户端里 Ctrl+R / F5 会刷新页面把会话刷没，直接拦掉
document.addEventListener(
  'keydown',
  (e) => {
    const mod = e.ctrlKey || e.metaKey;
    if ((mod && (e.key === 'r' || e.key === 'R')) || e.key === 'F5') {
      e.preventDefault();
      e.stopPropagation();
    }
  },
  true
);

/* ------------------------- 终端右键菜单 ------------------------- */
const termMenu = $('#termMenu');

function hideTermMenu() {
  termMenu.classList.remove('show');
}

function showTermMenu(x, y) {
  termMenu.querySelector('[data-act="copy"]').disabled = !term.hasSelection();
  termMenu.classList.add('show');
  const r = termMenu.getBoundingClientRect();
  termMenu.style.left = `${Math.max(8, Math.min(x, window.innerWidth - r.width - 8))}px`;
  termMenu.style.top = `${Math.max(8, Math.min(y, window.innerHeight - r.height - 8))}px`;
}

$('#terminal').addEventListener('contextmenu', (e) => {
  e.preventDefault();
  showTermMenu(e.clientX, e.clientY);
});

termMenu.addEventListener('click', async (e) => {
  const btn = e.target.closest('button[data-act]');
  if (!btn || btn.disabled) return;
  hideTermMenu();
  const act = btn.dataset.act;
  if (act === 'copy') await copySelection();
  else if (act === 'paste') {
    term.focus();
    await pasteClipboard();
  } else if (act === 'selectAll') term.selectAll();
  else if (act === 'clear') {
    term.clear();
    term.focus();
  }
});

document.addEventListener(
  'mousedown',
  (e) => {
    if (!termMenu.contains(e.target)) hideTermMenu();
  },
  true
);
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') {
    hideTermMenu();
    hidePageMenu();
    hideConnMenu();
  }
});
window.addEventListener('blur', () => {
  hideTermMenu();
  hideConnMenu();
});

/* ------------------- 全页面右键菜单（终端以外的任何位置） ------------------- */
const pageMenu = $('#pageMenu');
let pageMenuTarget = null; // 右键落点所在的可编辑元素（input / textarea）

function hidePageMenu() {
  pageMenu.classList.remove('show');
}

function editableFrom(el) {
  if (!el || !el.closest) return null;
  const hit = el.closest('input, textarea');
  if (!hit) return null;
  if (hit.tagName === 'INPUT' && /^(checkbox|radio|file|range|color|button|submit)$/i.test(hit.type)) return null;
  return hit;
}

function selectionTextOf(ed) {
  if (ed && typeof ed.selectionStart === 'number' && ed.selectionEnd > ed.selectionStart) {
    return ed.value.slice(ed.selectionStart, ed.selectionEnd);
  }
  const sel = window.getSelection();
  return sel ? String(sel) : '';
}

function placeMenu(menu, x, y) {
  menu.classList.add('show');
  const r = menu.getBoundingClientRect();
  menu.style.left = `${Math.max(8, Math.min(x, window.innerWidth - r.width - 8))}px`;
  menu.style.top = `${Math.max(8, Math.min(y, window.innerHeight - r.height - 8))}px`;
}

function showPageMenu(x, y) {
  const ed = pageMenuTarget;
  const hasSel = !!selectionTextOf(ed);
  pageMenu.querySelector('[data-act="copy"]').disabled = !hasSel;
  pageMenu.querySelector('[data-act="cut"]').disabled = !(ed && hasSel);
  pageMenu.querySelector('[data-act="paste"]').disabled = !ed;
  placeMenu(pageMenu, x, y);
}

// 替换输入框里的选中片段（粘贴 / 剪切共用）
function replaceSelection(ed, text) {
  if (!ed) return;
  ed.focus();
  const start = ed.selectionStart == null ? ed.value.length : ed.selectionStart;
  const end = ed.selectionEnd == null ? start : ed.selectionEnd;
  const v = ed.value;
  ed.value = v.slice(0, start) + text + v.slice(end);
  const pos = start + text.length;
  try {
    ed.setSelectionRange(pos, pos);
  } catch (_) {}
  ed.dispatchEvent(new Event('input', { bubbles: true }));
}

document.addEventListener('contextmenu', (e) => {
  if (e.target.closest('#settingsDialog')) return; // 原生 dialog 在顶层，放给浏览器原生菜单（输入框可复制）
  if (e.target.closest('#terminal')) return; // 终端自己处理
  if (e.target.closest('.term-menu') || e.target.closest('#connMenu')) {
    e.preventDefault();
    return;
  }
  if (e.target.closest('#fileList')) return; // 文件区由 files.js 出文件菜单，避免叠两层
  e.preventDefault();
  hideConnMenu();
  pageMenuTarget = editableFrom(e.target);
  if (pageMenuTarget && document.activeElement !== pageMenuTarget) {
    pageMenuTarget.focus({ preventScroll: true });
  }
  hideTermMenu();
  const fm = $('#fileMenu');
  if (fm) fm.hidden = true;
  showPageMenu(e.clientX, e.clientY);
});

pageMenu.addEventListener('click', async (e) => {
  const btn = e.target.closest('button[data-act]');
  if (!btn || btn.disabled) return;
  hidePageMenu();
  const ed = pageMenuTarget;
  const act = btn.dataset.act;
  if (act === 'copy') {
    const text = selectionTextOf(ed);
    if (text) {
      await bridge.clip.write(text);
      toast('已复制', 'ok');
    }
  } else if (act === 'paste') {
    const text = await bridge.clip.read();
    if (text && ed) replaceSelection(ed, text);
  } else if (act === 'cut') {
    const text = selectionTextOf(ed);
    if (text && ed) {
      await bridge.clip.write(text);
      replaceSelection(ed, '');
    }
  } else if (act === 'selectAll') {
    if (ed) {
      ed.focus();
      ed.select();
    } else {
      const sel = window.getSelection();
      const scope = PANEL_MODE
        ? ($('#infoPage') && !$('#infoPage').hidden ? $('#infoBody') : $('#drawerBody')) || document.body
        : document.querySelector('.main') || document.body;
      if (sel && scope) sel.selectAllChildren(scope);
    }
  }
});

document.addEventListener(
  'mousedown',
  (e) => {
    if (!pageMenu.contains(e.target)) hidePageMenu();
  },
  true
);
window.addEventListener('blur', hidePageMenu);

// 非输入框里有选中文字时，Ctrl+C 也能复制（独立窗口/弹窗都生效）
document.addEventListener('keydown', (e) => {
  if (e.defaultPrevented || e.shiftKey || !(e.ctrlKey || e.metaKey) || (e.key || '').toLowerCase() !== 'c') return;
  if (e.target && (e.target.closest('#terminal') || editableFrom(e.target))) return;
  const sel = window.getSelection();
  const text = sel ? String(sel) : '';
  if (!text) return;
  e.preventDefault();
  bridge.clip.write(text).then(() => toast('已复制', 'ok'));
});

/* ------------------------- 节点右键菜单（标签栏 / 主机列表） ------------------------- */
const connMenu = $('#connMenu');
let connMenuItems = [];
let connMenuCtx = null;

function hideConnMenu() {
  if (connMenu) connMenu.classList.remove('show');
  connMenuCtx = null;
}

function showConnMenu(x, y, ctx, items) {
  hidePageMenu();
  hideTermMenu();
  connMenuCtx = ctx;
  connMenuItems = items;
  connMenu.innerHTML = items
    .map((it, i) => `<button type="button" data-mi="${i}" ${it.disabled ? 'disabled' : ''}>${esc(it.label)}</button>`)
    .join('');
  placeMenu(connMenu, x, y);
}

document.addEventListener(
  'mousedown',
  (e) => {
    if (connMenu && !connMenu.contains(e.target)) hideConnMenu();
  },
  true
);

connMenu.addEventListener('click', (e) => {
  const btn = e.target.closest('button[data-mi]');
  if (!btn || btn.disabled) return;
  const it = connMenuItems[Number(btn.dataset.mi)];
  const ctx = connMenuCtx;
  hideConnMenu();
  if (!it || !ctx) return;
  if (it.act === 'disconnect') disconnect(ctx.sid || ctx.id);
  else if (it.act === 'connect') connect(ctx.id);
});

/* ------------------------------- 主机列表 ------------------------------- */
async function refreshHosts() {
  state.hosts = await bridge.hosts.list();
  renderHosts();
}

function renderHosts() {
  const ul = $('#hostList');
  if (!state.hosts.length) {
    ul.innerHTML = '<li class="empty" style="padding:26px 8px">还没有主机<br />点右上角「＋ 新增主机」</li>';
    return;
  }
  ul.innerHTML = state.hosts
    .map((h) => {
      // 这台主机当前是否已经登录着（绿色标识 + 左侧竖条）
      const sess = state.sessions[h.id];
      const on = !!(sess && sess.connected);
      const busy = !!(sess && sess.state === 'connecting');
      const flag = on ? '<i class="h-live" title="已登录"></i>' : busy ? '<i class="h-live busy" title="连接中"></i>' : '';
      return `
      <li class="host-item ${h.id === state.activeId ? 'active' : ''} ${on ? 'online' : ''}" data-id="${h.id}">
        <div class="h-name">${flag}${esc(h.name)}</div>
        <div class="h-addr">${esc(h.username)}@${esc(h.host)}:${h.port}</div>
        <div class="h-ops">
          <button data-act="edit" title="编辑">✎</button>
          <button data-act="del" title="删除">🗑</button>
        </div>
      </li>`;
    })
    .join('');
}

// 选中主机。单击只选中并切换会话；再点同一台就当作「双击」去连接
// （列表重绘会把 DOM 换掉，浏览器原生的 dblclick 事件根本等不到第二次点击，所以自己计时间）
let lastClickId = null;
let lastClickTs = 0;

$('#hostList').addEventListener('click', async (e) => {
  const li = e.target.closest('.host-item');
  if (!li) return;
  const id = li.dataset.id;
  const act = e.target.dataset.act;
  if (act === 'edit') return openHostDialog(state.hosts.find((h) => h.id === id));
  if (act === 'del') {
    const h = state.hosts.find((x) => x.id === id);
    const yes = await askConfirm({
      title: '删除主机',
      html: `确定删除主机 <b>${esc(h.name)}</b>（${esc(h.username)}@${esc(h.host)}:${h.port}）吗？<br /><span class="muted">仅删除本地保存的连接配置，不影响服务器。</span>`,
      okText: '删除',
      danger: true,
    });
    if (!yes) return;
    state.hosts = await bridge.hosts.remove(id);
    if (state.activeId === id) state.activeId = null;
    renderHosts();
    syncConnButtons();
    toast('已删除', 'ok');
    return;
  }
  const now = Date.now();
  const dbl = id === lastClickId && now - lastClickTs < 420;
  lastClickId = id;
  lastClickTs = now;

  state.activeId = id;
  renderHosts();
  // 点一台已经登录着的主机 = 切到它那套终端和指标，不用重连
  const s = state.sessions[id];
  if (s && s.connected && id !== state.activeSid) switchSession(id);
  syncConnButtons();
  // 双击（或连着点两下）直接连
  if (dbl) connect(id);
});

// 点击侧栏主机列表空白区域时，取消主机上的蓝色选中框（不影响已连接的终端会话）
document.querySelector('.sidebar').addEventListener('click', (e) => {
  if (e.target.closest('.host-item, button, .vol-panel, input')) return;
  if (state.activeId) {
    state.activeId = null;
    renderHosts();
    syncConnButtons();
  }
});

/* ------------------------------- 主机弹窗 ------------------------------- */
let editingId = null;
let editingHasKeyText = false;

function openHostDialog(host) {
  editingId = host ? host.id : null;
  editingHasKeyText = !!(host && host.hasKeyText);
  $('#hostDialogTitle').textContent = host ? '编辑主机' : '新增主机';
  $('#fName').value = host ? host.name : '';
  $('#fHost').value = host ? host.host : '';
  $('#fPort').value = host ? host.port : 22;
  $('#fUser').value = host ? host.username : 'root';
  $('#fPassword').value = '';
  // 密码只在新增/修改时输入一次，之后连接都从加密配置里取
  $('#fPassword').placeholder = host && host.hasSecret ? '已加密保存密码，留空即沿用' : '';
  $('#fKeyPath').value = host && host.keyPath ? host.keyPath : '';
  $('#fKeyText').value = '';
  $('#fKeyText').placeholder = editingHasKeyText
    ? '这台主机已加密备份过私钥，留空即沿用；要换密钥就整段粘贴新的'
    : '-----BEGIN OPENSSH PRIVATE KEY-----\n...\n-----END OPENSSH PRIVATE KEY-----';
  autoGrowKeyText();
  $('#keyTextHint').textContent = '二选一均可，确认后会加密保存，源文件可自行删除，请放心';
  $('#fPassphrase').value = '';
  $('#formHint').textContent = '';
  const auth = host && host.authType === 'key' ? 'key' : 'password';
  document.querySelectorAll('input[name="auth"]').forEach((r) => (r.checked = r.value === auth));
  syncAuthPane();
  $('#hostDialog').showModal();
}

function syncAuthPane() {
  const auth = document.querySelector('input[name="auth"]:checked').value;
  $('#panePassword').classList.toggle('hidden', auth !== 'password');
  $('#paneKey').classList.toggle('hidden', auth !== 'key');
}

document.querySelectorAll('input[name="auth"]').forEach((r) => r.addEventListener('change', syncAuthPane));
// 新增 / 编辑主机都用一个独立窗口，不再压在主页面上
function openHostWindow(host) {
  if (PANEL_MODE) {
    openHostDialog(host);
    return;
  }
  if (host) {
    editingId = host.id;
    openHostDialog(host);
    return;
  }
  bridge.panel.open('hostnew', '').then((r) => {
    if (!r || !r.ok) toast((r && r.message) || '无法打开新增主机窗口', 'err');
  });
}
$('#btnAddHost').addEventListener('click', () => openHostWindow(null));
$('#btnAddHost2').addEventListener('click', () => openHostWindow(null));
$('#btnCancelHost').addEventListener('click', () => {
  if (PANEL_KIND === 'hostnew') {
    $('#hostDialog').close();
    bridge.panel.close('hostnew');
    return;
  }
  $('#hostDialog').close();
});
$('#btnPickKey').addEventListener('click', async () => {
  // 对话框由后端异步打开，选完以 keyfile 事件回送路径（不用在这里等，否则会卡住界面）
  $('#btnPickKey').disabled = true;
  $('#formHint').textContent = '正在打开文件选择框…';
  try {
    await bridge.hosts.pickKey();
  } finally {
    setTimeout(() => { $('#btnPickKey').disabled = false; }, 400);
    $('#formHint').textContent = '';
  }
});

// 粘贴框随内容自动增高，永远不出现横向滚动条
function autoGrowKeyText() {
  const el = $('#fKeyText');
  if (!el) return;
  el.style.height = 'auto';
  const h = Math.min(Math.max(el.scrollHeight, 84), 300);
  el.style.height = h + 'px';
  el.style.overflowY = el.scrollHeight > 300 ? 'auto' : 'hidden';
}
$('#fKeyText').addEventListener('input', autoGrowKeyText);
$('#fKeyText').addEventListener('paste', () => setTimeout(autoGrowKeyText, 0));

$('#hostForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  const host = {
    id: editingId || undefined,
    name: $('#fName').value.trim() || $('#fHost').value.trim(),
    host: $('#fHost').value.trim(),
    port: Number($('#fPort').value) || 22,
    username: $('#fUser').value.trim() || 'root',
    authType: document.querySelector('input[name="auth"]:checked').value,
    password: $('#fPassword').value,
    keyPath: $('#fKeyPath').value.trim(),
    keyText: $('#fKeyText').value.trim(),
    passphrase: $('#fPassphrase').value,
  };
  if (!host.host) {
    $('#formHint').textContent = '请填写主机地址';
    return;
  }
  if (host.authType === 'key' && !host.keyPath && !host.keyText && !editingHasKeyText) {
    $('#formHint').textContent = '私钥登录需要选择私钥文件，或直接粘贴私钥内容';
    return;
  }
  // 先用后端同一套代码解析一遍：贴错/贴成公钥/漏了首尾行都当场报出来，
  // 并给出指纹，方便和服务器上的 authorized_keys 对照
  if (host.authType === 'key' && (host.keyPath || host.keyText || editingHasKeyText)) {
    $('#formHint').textContent = '正在校验私钥…';
    const chk = await bridge.hosts.checkKey({ id: editingId || '', keyPath: host.keyPath, keyText: host.keyText, passphrase: host.passphrase });
    if (!chk || !chk.ok) {
      $('#formHint').textContent = `私钥不可用：${(chk && chk.message) || '未知错误'}`;
      return;
    }
    $('#formHint').textContent = `私钥已识别：${chk.info}`;
  }
  const list = await bridge.hosts.save(host);
  state.hosts = Array.isArray(list) ? list : state.hosts;
  const saved = state.hosts.find((h) => h.host === host.host && h.username === host.username) || state.hosts[state.hosts.length - 1];
  state.activeId = editingId || (saved && saved.id);
  const tip = $('#formHint').textContent.startsWith('私钥已识别') ? `，${$('#formHint').textContent}` : '';
  if (PANEL_KIND === 'hostnew') {
    // 独立窗口：存完就关窗，主窗口靠 hosts 广播自己刷新列表
    $('#hostDialog').close();
    bridge.panel.close('hostnew');
    return;
  }
  $('#hostDialog').close();
  renderHosts();
  toast((editingId ? '主机已更新' : '主机已保存') + tip, 'ok');
});

/* ------------------------------- 连接管理 ------------------------------- */
function setStatus(text, cls) {
  $('#statusText').textContent = text;
  $('#statusDot').className = `dot ${cls || ''}`;
}

// 顶栏「连接 / 断开」统一按当前选中节点的状态刷新：
// 选中未连接节点 → 可点连接、禁用断开；选中已连接节点 → 禁用连接（变暗）、可点断开。
// 连接中的节点允许点「断开」取消拨号。
function syncConnButtons() {
  const targetId = state.activeId || state.activeSid;
  const sess = targetId ? state.sessions[targetId] : null;
  const connected = !!(sess && sess.connected);
  const connecting = !!(sess && !sess.connected && sess.state === 'connecting');
  const btnConn = $('#btnConnect');
  const btnDisc = $('#btnDisconnect');
  if (btnConn) btnConn.disabled = connected || connecting;
  if (btnDisc) btnDisc.disabled = !(connected || connecting);
}

async function connect(id) {
  const targetId = id || state.activeId;
  if (!targetId) return toast('请先选择一个主机', 'err');
  const sess = sessionOf(targetId);
  if (sess.connected || sess.state === 'connecting') {
    // 已经连着就只切过去，不重连（多设备时点已登录的主机应该只是切换）
    switchSession(targetId);
    return;
  }
  sess.state = 'connecting';
  sess.id = targetId;
  switchSession(targetId, true);
  term.reset();
  sess.buf = '';
  setStatus('正在连接…', 'busy');
  renderHosts();
  renderTabs();
  syncConnButtons();
  const res = await bridge.ssh.connect(targetId, term.cols, term.rows);
  if (!res || !res.ok) {
    sess.state = 'error';
    syncConnButtons();
    setStatus('连接失败', 'err');
    term.writeln(`\r\n\x1b[31m连接失败：${(res && res.message) || '未知错误'}\x1b[0m`);
    toast(`连接失败：${(res && res.message) || '未知错误'}`, 'err');
    renderHosts();
    renderTabs();
    return;
  }
  // 后端立刻返回，真正的结果通过 state 事件回送（避免连接期间界面假死）
  if (res.pending) return;
  onReady(Object.assign({ sid: targetId }, res));
}

// onReady 连接真正建立后由 state:ready 事件触发
function onReady(ev) {
  const sid = ev && ev.sid;
  const sess = sessionOf(sid) || S();
  const host = (ev && ev.host) || sess.host || '';
  const name = (ev && ev.name) || sess.name || '';
  sess.state = 'ready';
  sess.host = host;
  sess.name = name;
  if (sid) {
    if (!sess.id) sess.id = sid;
    state.activeSid = sid;
    state.activeId = sess.id || sid;
  }
  sess.connected = true;
  if (sess === S()) {
    document.body.classList.add('connected');
    setStatus(`已连接 ${host}`, 'ok');
    $('#termTitle').textContent = name ? `${name} · ${host}` : host;
    $('#btnInfo').disabled = false; // 连上就把「设备信息」放开
    $('#termPlaceholder').classList.add('hidden');
    paintAll();
    term.focus(); // 连上就把键盘焦点交给终端，Ctrl+C 等按键立刻可用
  }
  syncConnButtons();
  renderHosts();
  renderTabs();
  toast(`已连接 ${host}，正在采集指标…`, 'ok');
}

async function disconnect(sid) {
  const target = typeof sid === 'string' && sid ? sid : state.activeSid;
  if (!target) return;
  const sess = state.sessions[target];
  if (!sess) return;
  await bridge.ssh.disconnect(target);
  sess.connected = false;
  sess.state = 'closed';
  onClosed('已断开', sess);
  syncConnButtons();
}

// 没有还在线的会话时，把终端、标题、状态栏全部恢复到刚打开的干净状态
function resetIdleView() {
  state.activeSid = null;
  document.body.classList.remove('connected');
  try {
    term.reset();
    term.clear();
  } catch (_) {}
  $('#termTitle').textContent = '未连接';
  $('#termMeta').textContent = '';
  $('#termPlaceholder').classList.remove('hidden');
  setStatus('未连接', '');
  syncConnButtons();
  $('#btnInfo').disabled = true;
  paintAll();
}

function onClosed(msg, sess, opts = {}) {
  const s = sess || S();
  const wasActive = !!s.sid && s.sid === state.activeSid;
  s.connected = false;
  s.state = opts.keepTerminal ? 'error' : 'closed';
  s.stats = null;
  s.procs = [];
  s.conns = [];
  s.info = null;
  s.hist = { cpu: [], down: [], up: [] };
  s.ping = [];
  s.pingLast = null;
  s.vols = [];
  s.detail = null;
  s.route = { running: false, hops: [], target: '', tool: '', err: '', ms: 0, count: 0, geoBusy: false, local: '' };
  s.message = opts.keepTerminal ? msg || '连接失败' : '';
  // 断开后不再保留该会话的终端回放缓冲，防止切回或残留时带出上次的文字
  if (!opts.keepTerminal) s.buf = '';

  if (!wasActive) {
    renderHosts();
    renderTabs();
    syncConnButtons();
    return;
  }

  if (opts.keepTerminal) {
    // 连接失败：保留终端里的报错行供查看，只把卡片、状态、按钮复位
    document.body.classList.remove('connected');
    $('#termPlaceholder').classList.add('hidden');
    $('#termTitle').textContent = '未连接';
    $('#termMeta').textContent = '';
    setStatus(msg || '连接失败', 'err');
    syncConnButtons();
    $('#btnInfo').disabled = true;
    paintAll();
    renderHosts();
    renderTabs();
    return;
  }

  // 关掉当前查看的会话后，若还有别的在线节点就切过去；一个都不剩就彻底清空
  const others = Object.values(state.sessions).filter((x) => x && x.sid !== s.sid && (x.connected || x.state === 'connecting'));
  if (others.length) {
    switchSession(others[0].sid);
  } else {
    resetIdleView();
    renderTabs();
    renderHosts();
  }
}

$('#btnLogo').addEventListener('click', () => bridge.openExternal('https://github.com/onsaion2580/SSH-tools'));
$('#btnConnect').addEventListener('click', () => connect());
$('#btnDisconnect').addEventListener('click', () => disconnect());
$('#btnClear').addEventListener('click', () => {
  term.clear();
  S().buf = '';
  term.focus();
});

/* ------------------------------- 指标事件 ------------------------------- */
bridge.monitor.onEvent((ev) => {
  if (!ev || !ev.type) return;
  if (ev.type === 'keyfile') {
    // 文件选择框选完后端推回来的路径
    if ($('#fKeyPath') && ev.path) {
      $('#fKeyPath').value = ev.path;
      $('#formHint').textContent = '已选择私钥文件，保存时会把它加密存一份，之后连接只用这份备份';
    }
    return;
  }
  // 所有指标事件都带 sid：先落到那条会话上，只有正在看的会话才需要重绘
  const sid = ev.sid || state.activeSid;
  const sess = sessionOf(sid);
  if (!sess) return;
  const isCur = sid === state.activeSid && !PANEL_MODE;

  if (ev.type === 'state') {
    if (ev.state === 'ready') return onReady(ev);
    if (ev.state === 'closed') {
      onClosed('已断开', sess);
      return;
    }
    if (ev.state === 'error') {
      if (ev.message === '已取消') return; // 用户主动断开导致的作废，不当成错误
      sess.state = 'error';
      sess.connected = false;
      sockErr(sess, ev.message || '连接出错');
      onClosed(ev.message || '连接失败', sess, { keepTerminal: true });
      if (state.activeSid === sid) {
        toast(ev.message || '连接出错', 'err');
        term.writeln(`\r\n\x1b[31m${ev.message || '连接出错'}\x1b[0m`);
      }
      return;
    }
    return;
  }
  if (ev.type === 'error') {
    const now = Date.now();
    if (isCur && now - state.lastErrTs > 8000) {
      state.lastErrTs = now;
      toast(ev.message, 'err');
    }
    return;
  }
  if (ev.type === 'banner') {
    sess.buf = (sess.buf + (ev.text || '')).slice(-400000);
    if (isCur) term.write(ev.text || '');
    return;
  }
  if (ev.type === 'sysinfo') {
    sess.info = ev;
    if (isCur) {
      $('#termMeta').textContent = `${ev.kernel} · ${ev.ncpu} 核${ev.hostname ? ' · ' + ev.hostname : ''}`;
    }
    return;
  }
  if (ev.type === 'stats') {
    sess.stats = ev;
    pushHist(ev, sess);
    if (isCur) {
      paintCards();
      if (state.panel === 'net') renderPanelSub();
    }
    if (PANEL_MODE && state.panel === 'net') renderPanelSub();
    return;
  }
  if (ev.type === 'procs') {
    sess.procs = ev.list || [];
    if ((isCur || PANEL_MODE) && state.panel === 'proc') renderPanel();
    return;
  }
  if (ev.type === 'conns') {
    sess.conns = ev.list || [];
    sess.hasBytes = ev.hasBytes;
    if (isCur) paintNetFoot();
    if ((isCur || PANEL_MODE) && state.panel === 'net') renderPanel();
    return;
  }
  if (ev.type === 'vol') {
    sess.vols = ev.list || [];
    if (isCur) paintVols();
    return;
  }
  if (ev.type === 'route') {
    handleRouteEvent(ev, sess);
    return;
  }
  if (ev.type === 'ping') {
    pushPing(ev, sess);
    if (isCur) paintPing();
  }
});

// 记录非当前会话的报错，切过去时能看到原因
function sockErr(sess, msg) {
  sess.message = msg;
}

/* 延迟：每秒一个点，只留最近 15 个 */
function pushPing(ev, sess) {
  const s = sess || S();
  s.ping.push(ev.ok ? Math.round(ev.ms * 10) / 10 : null);
  while (s.ping.length > WIN) s.ping.shift();
  s.pingLast = ev.ok ? ev.ms : null;
}

function paintPing() {
  const arr = S().ping;
  const val = $('#pingVal');
  const last = arr.length ? arr[arr.length - 1] : null;
  if (!S().connected) {
    val.textContent = '--';
  } else if (last == null && arr.length) {
    val.textContent = '超时';
  } else {
    val.textContent = S().pingLast == null ? '--' : String(Math.round(S().pingLast * 10) / 10);
  }
  val.classList.toggle('warn', S().connected && arr.length > 0 && last == null);
  $('#pingUnit').style.visibility = last == null && arr.length ? 'hidden' : 'visible';

  const nums = arr.filter((v) => v != null);
  const ok = nums.length;
  const loss = arr.length - ok;
  const max = Math.max(5, ...nums) * 1.15;
  const n = arr.length;
  // 固定 15 秒窗口，点数不足时靠右对齐，随时间向左生长
  const pts = arr
    .map((v, i) => {
      const x = ((i + WIN - n) / (WIN - 1)) * 120;
      const y = v == null ? 25 : 26 - Math.min(1, v / max) * 20 - 3;
      return `${x.toFixed(1)},${y.toFixed(1)}`;
    })
    .join(' ');
  $('#pingSpark').setAttribute('points', pts);
  let foot = arr.length ? `近 ${arr.length} 秒` : `近 ${WIN} 秒`;
  if (!S().connected) {
    foot = '未连接';
  } else if (!arr.length) {
    foot = '探测中…';
  } else if (ok) {
    const avg = nums.reduce((a, b) => a + b, 0) / ok;
    foot = `均 ${Math.round(avg)} ms${loss ? ` · 丢 ${loss}` : ''}`;
  } else {
    foot = '全部超时';
  }
  $('#pingFoot').textContent = foot;
}

function pushHist(ev, sess) {
  const s = sess || S();
  push(s.hist.cpu, ev.cpu ? ev.cpu.total : 0);
  push(s.hist.down, ev.net && ev.net.rxSpeed ? ev.net.rxSpeed : 0);
  push(s.hist.up, ev.net && ev.net.txSpeed ? ev.net.txSpeed : 0);
}
function push(arr, v) {
  arr.push(Number(v) || 0);
  while (arr.length > HIST_MAX) arr.shift();
}

/* ------------------------------- 卡片渲染 ------------------------------- */
/* 迷你折线：固定 15 秒窗口，点数不足时靠右对齐（与延迟卡一致） */
function sparkPoints(arr, maxFixed) {
  if (!arr.length) return '';
  const max = Math.max(maxFixed || 0, ...arr, 1);
  const n = arr.length;
  return arr
    .map((v, i) => {
      const x = n === 1 ? 120 : ((i + WIN - n) / (WIN - 1)) * 120;
      const y = 26 - Math.min(1, v / max) * 22 - 2;
      return `${x.toFixed(1)},${y.toFixed(1)}`;
    })
    .join(' ');
}

/* 网速图表：以 1024 进制取整到易读的刻度上限 */
function niceCeil(v) {
  if (!(v > 0)) return 1024;
  const base = 1024;
  const exp = Math.pow(base, Math.floor(Math.log(v) / Math.log(base)));
  const f = v / exp;
  const steps = [1, 1.2, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10, 12, 16, 20, 24, 32, 40, 48, 64, 80, 96, 128, 160, 192, 256, 320, 384, 512, 640, 768, 1024];
  const n = steps.find((s) => s >= f) || 1024;
  return n * exp;
}

/* 刻度文字：1536 → "1.5K" */
function fmtAxis(v) {
  if (!(v > 0)) return '0';
  const units = ['B', 'K', 'M', 'G', 'T'];
  let i = 0;
  let x = v;
  while (x >= 1024 && i < units.length - 1) {
    x /= 1024;
    i++;
  }
  const s = x >= 10 ? String(Math.round(x)) : String(Math.round(x * 10) / 10);
  return s + units[i];
}

/* 网速图表：下载/上传双序列 + 纵轴刻度和网格，峰值一眼可见 */
function paintNetChart() {
  const down = S().hist.down;
  const up = S().hist.up;
  const peakDown = down.length ? Math.max(...down) : 0;
  const peakUp = up.length ? Math.max(...up) : 0;
  const top = niceCeil(Math.max(peakDown, peakUp));

  $('#axTop').textContent = fmtAxis(top);
  $('#axMid').textContent = fmtAxis(top / 2);
  $('#netPeak').innerHTML = `峰值 <b class="pk down">↓${fmtAxis(peakDown)}</b> <b class="pk up">↑${fmtAxis(peakUp)}</b>`;

  const X1 = 240;
  const Y0 = 6;
  const Y1 = 58;
  const toPts = (arr) => {
    const n = arr.length;
    // 固定 15 秒窗口，右侧为最新点
    return arr.map((v, i) => [n <= 1 ? X1 : ((i + WIN - n) / (WIN - 1)) * X1, Y1 - Math.min(1, v / top) * (Y1 - Y0)]);
  };
  const toLine = (p) => p.map(([x, y]) => `${x.toFixed(1)},${y.toFixed(1)}`).join(' ');
  const toArea = (p) => {
    if (!p.length) return '';
    let d = `M${p[0][0].toFixed(1)},${Y1}`;
    for (const [x, y] of p) d += ` L${x.toFixed(1)},${y.toFixed(1)}`;
    return `${d} L${p[p.length - 1][0].toFixed(1)},${Y1} Z`;
  };

  const dPts = toPts(down);
  const uPts = toPts(up);
  $('#netDownLine').setAttribute('points', toLine(dPts));
  $('#netUpLine').setAttribute('points', toLine(uPts));
  $('#netDownArea').setAttribute('d', toArea(dPts));
  $('#netUpArea').setAttribute('d', toArea(uPts));
}

function paintCards() {
  const s = S().stats;
  const info = S().info;

  const cpu = s && s.cpu ? s.cpu.total : null;
  $('#cpuVal').textContent = s ? fmtPct(cpu) : '--';
  $('#cpuMeter').style.width = `${cpu == null ? 0 : Math.min(100, cpu)}%`;
  $('#cpuSpark').setAttribute('points', sparkPoints(S().hist.cpu, 100));
  $('#cpuFoot').textContent = s ? `${s.ncpu || (info && info.ncpu) || '--'} 核` : '等待数据';

  if (s && s.mem) {
    const total = s.mem.totalKb;
    const used = s.mem.usedKb;
    $('#memVal').textContent = fmtPct(s.mem.usedPercent);
    $('#memMeter').style.width = `${Math.min(100, s.mem.usedPercent)}%`;
    $('#memKv').textContent = `已用 ${fmtBytes(kbToBytes(used))} / ${fmtBytes(kbToBytes(total))}`;
    $('#memFoot').textContent = s.mem.swapTotalKb
      ? `Swap ${fmtBytes(kbToBytes(s.mem.swapUsedKb))} / ${fmtBytes(kbToBytes(s.mem.swapTotalKb))}`
      : '无 Swap';
  } else {
    $('#memVal').textContent = '--';
    $('#memMeter').style.width = '0%';
    $('#memKv').textContent = '已用 -- / --';
    $('#memFoot').textContent = 'Swap --';
  }

  if (s && s.net) {
    $('#netDown').textContent = fmtSpeed(s.net.rxSpeed);
    $('#netUp').textContent = fmtSpeed(s.net.txSpeed);
  } else {
    $('#netDown').textContent = '--';
    $('#netUp').textContent = '--';
  }
  paintNetFoot();
  paintNetChart();
  paintDisk();
  paintPing();
}

/* 侧栏磁盘容量：可用 / 总量 + 占用条 */
function paintVols() {
  const list = $('#volList');
  if (!list) return;
  if (!S().connected) {
    list.innerHTML = '<li class="vol-empty">连接后显示各分区可用容量</li>';
    return;
  }
  if (!S().vols.length) {
    list.innerHTML = '<li class="vol-empty">正在读取 df…</li>';
    return;
  }
  // 超过 5 条时靠滚轮看全部，提示放在 title 里，不在界面上占位置
  list.title = S().vols.length > 5 ? '滚轮查看全部分区' : '';
  list.innerHTML = S().vols
    .map((v) => {
      const pct = Math.max(0, Math.min(100, Number(v.usedPct) || 0));
      const cls = pct >= 90 ? 'crit' : pct >= 75 ? 'warn' : '';
      return (
        `<li class="vol-row">` +
        `<div class="v-top">` +
        `<span class="v-path" title="${esc(v.fs)} → ${esc(v.mount)}">${esc(v.mount)}</span>` +
        `<span class="v-pct ${cls}">${Math.round(pct)}%</span>` +
        `</div>` +
        `<div class="v-bar"><i class="${cls}" style="width:${pct}%"></i></div>` +
        `<div class="v-num"><span>可用 <b>${fmtBytes(v.avail)}</b></span><span>共 ${fmtBytes(v.total)}</span></div>` +
        `</li>`
      );
    })
    .join('');
}

/* 磁盘卡片：只显示文字（读写速度 / IO 延时 / IOPS） */
function paintDisk() {
  const d = S().stats ? S().stats.disk : null;
  $('#diskRead').textContent = d ? fmtSpeed(d.readSpeed) : '--';
  $('#diskWrite').textContent = d ? fmtSpeed(d.writeSpeed) : '--';
  $('#diskLat').textContent = d ? `IO 延时 ${d.latency >= 10 ? Math.round(d.latency) : d.latency.toFixed(2)} ms` : 'IO 延时 --';
  $('#diskIops').textContent = d ? `IOPS ${d.iops >= 10 ? Math.round(d.iops) : d.iops.toFixed(1)}` : 'IOPS --';
}

/* 网速卡片页脚：显示当前活动连接数 */
function paintNetFoot() {
  const el = $('#netFoot');
  if (!el) return;
  const n = S().stats ? S().conns.length : null;
  el.textContent = n == null ? '当前连接 --' : `当前连接 ${n} 个`;
}

/* ------------------------------- 明细窗口 ------------------------------- */
// 点带 data-panel 的卡片（CPU / 内存 / 网速 / 延迟）→ 另开一个独立窗口，
// 主页面不再被抽屉挡住。窗口内部是同一个 index.html，只是带上 ?panel=xxx&sid=yyy。
document.querySelectorAll('.card[data-panel]').forEach((card) => {
  card.addEventListener('click', () => openPanel(card.dataset.panel));
});

// 侧栏「文件管理」：和 CPU / 内存那些卡一样，单开一个窗口，不挤主界面
const btnFilesSide = $('#btnFiles');
if (btnFilesSide) btnFilesSide.addEventListener('click', () => openPanel('files'));

function openPanel(kind) {
  if (!kind) return;
  if (PANEL_MODE) {
    // 已经在独立窗口里（理论上不会发生），就地切内容
    state.panel = kind;
    renderPanel();
    return;
  }
  // CPU 卡和内存卡内容本来就一样（同一张进程表，只是默认排序不同），
  // 这里统一开同一个「进程排行」窗口，点哪张卡就用哪种排序。
  const merged = { cpu: { kind: 'proc', sort: 'cpu' }, mem: { kind: 'proc', sort: 'rssKb' } }[kind] || { kind, sort: '' };
  const sid = state.activeSid;
  if (!sid || !S().connected) return toast('请先连接服务器', 'err');
  window.api.panel.open(merged.kind, sid, merged.sort).then((res) => {
    if (!res || res.ok === false) toast((res && res.message) || '打开窗口失败', 'err');
  });
}

function closePanel() {
  state.panel = null;
  $('#drawer').classList.remove('show');
  $('#scrim').classList.remove('show');
}

document.addEventListener('keydown', (e) => {
  if (e.key !== 'Escape') return;
  if (modalResolve) {
    closeModal(false);
    return;
  }
  if (!$('#infoPage').hidden && !PANEL_MODE) {
    closeInfo();
    return;
  }
  if (state.panel && !PANEL_MODE) closePanel();
});

// 选区保护：用户正在窗口正文里用鼠标选字时，不整段替换 innerHTML（否则每秒刷新会把选区抹掉）
function hasSelectionIn(el) {
  if (!el) return false;
  const sel = window.getSelection();
  if (!sel || sel.isCollapsed || !sel.rangeCount || !String(sel)) return false;
  const r = sel.getRangeAt(0);
  return el.contains(r.commonAncestorContainer) || el.contains(sel.anchorNode);
}

let panelBodyDirty = false;
let infoDirty = false;

function setDrawerBody(html) {
  const el = $('#drawerBody');
  if (!el) return;
  if (hasSelectionIn(el)) {
    panelBodyDirty = true;
    return;
  }
  panelBodyDirty = false;
  el.innerHTML = html;
}

document.addEventListener('selectionchange', () => {
  if (!PANEL_MODE) return;
  clearTimeout(window.__selFlushT);
  window.__selFlushT = setTimeout(() => {
    if (panelBodyDirty && !hasSelectionIn($('#drawerBody'))) renderPanel();
    if (infoDirty && !hasSelectionIn($('#infoBody'))) renderInfo(S().detail || S().info);
  }, 200);
});

function renderPanelSub() {
  // 仅更新副标题，避免整表重绘
  const el = $('#drawerSub');
  if (el) el.textContent = panelSub();
}

function panelSub() {
  const s = S().stats;
  if (!S().connected) return '未连接';
  if (state.panel === 'proc') {
    const bits = [];
    if (s && s.cpu) bits.push(`总占用 ${fmtPct(s.cpu.total)}% · ${s.ncpu} 核`);
    if (s && s.mem) bits.push(`内存 ${fmtBytes(kbToBytes(s.mem.usedKb))} / ${fmtBytes(kbToBytes(s.mem.totalKb))}`);
    return bits.length ? bits.join(' · ') : '采集中…';
  }
  if (state.panel === 'net') {
    const active = S().conns.filter((c) => c.state !== 'LISTEN').length;
    return s && s.net ? `活动连接 ${active} · ↓${fmtSpeed(s.net.rxSpeed)} ↑${fmtSpeed(s.net.txSpeed)}` : '采集中…';
  }
  if (state.panel === 'route') {
    const r = S().route;
    const target = r.target || (S().info && S().info.hostname) || '';
    if (r.running) return `正在跟踪 ${target} · 最多 30 跳`;
    if (r.err) return `${target} · ${r.err}`;
    if (!r.hops.length) return S().connected ? `${target} · 尚未开始` : '未连接';
    return `共 ${r.hops.length} 跳（含本机） · 用时 ${(r.ms / 1000).toFixed(1)} 秒`;
  }
  return '';
}

function renderPanel() {
  const panel = state.panel;
  if (!panel) return;
  const titles = { proc: '进程排行', net: '连接信息', route: '路由跟踪' };
  $('#drawerTitle').textContent = titles[panel];
  $('#drawerSub').textContent = panelSub();

  if (panel === 'route') {
    $('#drawerTools').innerHTML = `
      <button class="chip on" data-route="trace" ${S().connected && !S().route.running ? '' : 'disabled'}>重新探测</button>
      ${S().route.geoBusy ? '<span class="hint" style="margin-left:10px"><i class="route-spin"></i>正在查归属地与 ASN…</span>' : ''}`;
    setDrawerBody(tableRoute());
    return;
  }

  if (panel === 'net') {
    $('#drawerTools').innerHTML = `
      <button class="chip ${state.filter === 'all' ? 'on' : ''}" data-filter="all">全部连接</button>
      <button class="chip ${state.filter === 'traffic' ? 'on' : ''}" data-filter="traffic">有流量</button>`;
    setDrawerBody(tableConns());
    return;
  }

  $('#drawerTools').innerHTML = `
    <button class="chip ${state.sort.proc === 'cpu' ? 'on' : ''}" data-sort="cpu">按 CPU</button>
    <button class="chip ${state.sort.proc === 'rssKb' ? 'on' : ''}" data-sort="rssKb">按内存</button>`;
  setDrawerBody(tableProcs());
}

function tableProcs() {
  if (!S().connected) return emptyBox('未连接服务器');
  if (!S().procs.length) return emptyBox('正在采集进程数据…');
  const sortKey = state.sort.proc || 'cpu';
  const rows = [...S().procs].sort((a, b) => b[sortKey] - a[sortKey] || b.rssKb - a.rssKb).slice(0, 80);
  const maxMem = Math.max(...rows.map((r) => r.memPercent), 1);
  const body = rows
    .map(
      (p) => `
    <tr class="${p.cpu > 50 ? 'hot' : ''}">
      <td><span class="pname">${esc(p.name)}</span><span class="ppid">${p.pid}</span></td>
      <td class="num">${fmtPct(p.cpu)}%</td>
      <td class="num"><div class="bar-cell"><span>${fmtPct(p.memPercent)}%</span><span class="track"><i style="width:${Math.min(100, (p.memPercent / maxMem) * 100)}%"></i></span></div></td>
      <td class="num">${fmtBytes(kbToBytes(p.rssKb))}</td>
      <td class="num">${p.threads}</td>
      <td class="num"><button class="kill" data-kill="${p.pid}" data-name="${esc(p.name)}">结束</button></td>
    </tr>`
    )
    .join('');
  return `
    <table class="grid">
      <thead><tr>
        <th>进程 / PID</th>
        <th class="num ${sortKey === 'cpu' ? 'sorted' : ''}" data-sort="cpu">CPU</th>
        <th class="num ${sortKey === 'rssKb' ? 'sorted' : ''}" data-sort="rssKb">内存占比</th>
        <th class="num">常驻内存</th>
        <th class="num">线程</th>
        <th class="num">操作</th>
      </tr></thead>
      <tbody>${body}</tbody>
    </table>`;
}

/* --------------------------- 连接信息：远端位置 --------------------------- */
// 归属地查询有缓存，这里只把没查过的 IP 批量问一次后端，
// 结果回来后就地重绘一次表格，不会每秒都去打接口。
const geoCache = Object.create(null);
const geoAsked = Object.create(null);
const GEO_RETRY_MS = 30000;

if (bridge.geo && bridge.geo.onChange) {
  bridge.geo.onChange((map) => {
    let got = 0;
    for (const ip in map || {}) {
      geoCache[ip] = map[ip] || '未知';
      got += 1;
    }
    if (got && PANEL_MODE && state.panel === 'net') renderPanel();
  });
}

function isLanIP(ip) {
  return (
    !ip ||
    /^(127\.|10\.|169\.254\.)/.test(ip) ||
    /^192\.168\./.test(ip) ||
    /^172\.(1[6-9]|2\d|3[01])\./.test(ip) ||
    /^::1$/.test(ip) ||
    /^fe80:/i.test(ip) ||
    /^f[cd]/i.test(ip)
  );
}

function ipOf(addr) {
  if (!addr) return '';
  let s = String(addr).trim();
  if (s.startsWith('[')) {
    const end = s.indexOf(']');
    if (end > 0) return s.slice(1, end);
  }
  if (/^\d{1,3}(\.\d{1,3}){3}(:\d+)?$/.test(s)) return s.replace(/:\d+$/, '');
  const i = s.lastIndexOf(':');
  if (i > 0 && /^[0-9a-f:.]+$/i.test(s) && s.indexOf(':') !== i) return s;
  return i > 0 ? s.slice(0, i) : s;
}

function geoText(ip) {
  if (!ip) return '—';
  if (isLanIP(ip)) return '内网';
  if (ip in geoCache) return esc(geoCache[ip] || '未知');
  return '<span class="hop-geo pending">查询中…</span>';
}

function ensureGeo(addrs) {
  const now = Date.now();
  const batch = [];
  for (const raw of addrs) {
    const ip = ipOf(raw);
    if (!ip || isLanIP(ip) || ip in geoCache) continue;
    if (geoAsked[ip] && now - geoAsked[ip] < GEO_RETRY_MS) continue;
    if (batch.includes(ip)) continue;
    geoAsked[ip] = now;
    batch.push(ip);
  }
  if (!batch.length) return;
  bridge.geo.batch(batch.slice(0, 32)).catch(() => {});
}

function tableConns() {
  if (!S().connected) return emptyBox('未连接服务器');
  if (!S().conns.length) return emptyBox('暂无活动连接');
  let list = S().conns.filter((c) => c.state !== 'LISTEN' && c.state !== 'UNCONN');
  if (state.filter === 'traffic') list = list.filter((c) => (c.down || 0) > 0 || (c.up || 0) > 0);
  list.sort((a, b) => (b.down || 0) + (b.up || 0) - ((a.down || 0) + (a.up || 0)) || (b.downTotal || 0) - (a.downTotal || 0));
  if (!list.length) return emptyBox(state.filter === 'traffic' ? '当前没有正在传输的连接' : '暂无活动连接');

  const shown = list.slice(0, 200);
  ensureGeo(shown.map((c) => c.peer || ''));

  const body = shown
    .map((c) => {
      const remote = c.peer ? c.peer.replace(/^\[|\]$/g, '') : '—';
      const ipOnly = ipOf(c.peer);
      return `
    <tr>
      <td><span class="pname">${esc(c.name)}</span><span class="ppid">${c.pid || ''}</span></td>
      <td><span class="pill">${esc(c.proto)}</span></td>
      <td class="num">${c.state === 'ESTAB' || c.state === 'ESTABLISHED' ? '已建立' : esc(c.state)}</td>
      <td>${esc(c.local)}</td>
      <td>${esc(remote)}</td>
      <td><span class="conn-geo">${geoText(ipOnly)}</span></td>
      <td class="num" style="color:var(--cyan)">${fmtSpeed(c.down)}</td>
      <td class="num" style="color:var(--amber)">${fmtSpeed(c.up)}</td>
      <td class="num">${c.downTotal == null ? '--' : fmtBytes(c.downTotal)}</td>
      <td class="num"><button class="kill" data-kill="${c.pid}" data-name="${esc(c.name)}">结束</button></td>
    </tr>`;
    })
    .join('');

  return `
    <table class="grid dense">
      <thead><tr>
        <th>进程 / PID</th>
        <th>协议</th>
        <th class="num">状态</th>
        <th>本地地址</th>
        <th>远程地址</th>
        <th>位置</th>
        <th class="num">下载</th>
        <th class="num">上传</th>
        <th class="num">累计下载</th>
        <th class="num">操作</th>
      </tr></thead>
      <tbody>${body}</tbody>
    </table>`;
}

function emptyBox(text) {
  return `<div class="empty">${esc(text)}</div>`;
}

/* ------------------------------- 路由跟踪 ------------------------------- */
function fmtMs(v) {
  const n = Number(v);
  if (!isFinite(n)) return '--';
  return n >= 100 ? String(Math.round(n)) : String(Math.round(n * 10) / 10);
}

async function startRoute() {
  const sid = S().sid || state.activeSid;
  if (!S().connected) {
    toast('请先连接服务器', 'err');
    return;
  }
  if (S().route.running) return;
  const target = S().route.target || S().host || '';
  S().route = { running: true, hops: [], target, tool: '', err: '', ms: 0, count: 0, geoBusy: false, local: S().route.local || '' };
  if (state.panel === 'route') renderPanel();
  const res = await window.api.route.trace(sid);
  if (res && res.ok === false) {
    S().route.running = false;
    S().route.err = res.message || '无法开始跟踪';
    if (state.panel === 'route') renderPanel();
  }
}

function handleRouteEvent(ev, sess) {
  const r = (sess || S()).route;
  if (ev.phase === 'start') {
    r.running = true;
    r.hops = [];
    r.target = ev.target || r.target || '';
    r.local = ev.local || r.local || '';
    r.tool = '';
    r.err = '';
    r.ms = 0;
    r.count = 0;
  } else if (ev.phase === 'hop') {
    r.hops.push(Object.assign({ geo: '', asn: 0, asnName: '' }, ev.hop || {}));
  } else if (ev.phase === 'geo') {
    for (const h of r.hops) if (h.ip === ev.ip && !h.geo) h.geo = ev.text || '';
  } else if (ev.phase === 'asn') {
    for (const h of r.hops) if (h.ip === ev.ip) { h.asn = ev.asn || 0; h.asnName = ev.asnName || ''; }
  } else if (ev.phase === 'geoStart') {
    r.geoBusy = true;
  } else if (ev.phase === 'geoDone') {
    r.geoBusy = false;
  } else if (ev.phase === 'done') {
    r.running = false;
    r.tool = ev.tool || r.tool;
    r.ms = ev.ms || 0;
    r.err = ev.err || '';
    r.count = ev.hops || r.hops.length;
  }
  if (state.panel === 'route') renderPanel();
}

function tableRoute() {
  if (!S().connected) return emptyBox('未连接服务器');
  const r = S().route;
  if (r.running && !r.hops.length) {
    return `<div class="route-state"><i class="route-spin"></i>正在从本机跟踪 ${esc(r.target || '目标')}，最多 30 跳…</div>`;
  }
  if (!r.hops.length) {
    if (r.err) return `<div class="route-state">跟踪失败：${esc(r.err)}</div>`;
    return emptyBox('暂无路由数据');
  }
  const rows = r.hops
    .map((h) => {
      const loss = Math.max(0, Math.min(100, Number(h.loss) || 0));
      const lossCls = loss >= 100 ? 'loss-bad' : loss > 0 ? 'loss-warn' : 'loss-ok';
      const rtts = Array.isArray(h.rtt) && h.rtt.length ? h.rtt.map(fmtMs).join(' / ') : h.avg ? fmtMs(h.avg) : '—';
      const ip = h.ip ? `<span class="hop-ip">${esc(h.ip)}</span>` : '<span class="hop-geo pending">* * *</span>';
      const isLocal = !h.n;
      let asn = '<span class="hop-geo pending">—</span>';
      if (isLocal) asn = '<span class="hop-geo local">本机</span>';
      else if (h.ip) {
        if (/^(127\.|10\.|192\.168\.|169\.254\.)/.test(h.ip) || /^172\.(1[6-9]|2\d|3[01])\./.test(h.ip)) {
          asn = '<span class="hop-geo pending">内网</span>';
        } else if (Number(h.asn) > 0) {
          asn = `<span class="hop-asn">AS${h.asn}</span>${h.asnName ? ` <span class="hop-asn-name">${esc(h.asnName)}</span>` : ''}`;
        } else if (r.geoBusy || r.running) asn = '<span class="hop-geo pending">查询中…</span>';
      }
      let geo = '—';
      if (isLocal) geo = '<span class="hop-geo local">本机</span>';
      else if (h.ip) {
        if (/^127\./.test(h.ip)) geo = '<span class="hop-geo local">本机回环</span>';
        else if (h.geo) geo = esc(h.geo);
        else if (r.geoBusy || r.running) geo = '<span class="hop-geo pending">查询中…</span>';
        else geo = '<span class="hop-geo pending">未知</span>';
      }
      return `<tr class="${isLocal ? 'local-hop' : ''}">
        <td class="num">${isLocal ? '本机' : h.n}</td>
        <td>${ip}</td>
        <td>${asn}</td>
        <td>${geo}</td>
        <td class="num">${h.ip ? rtts + ' ms' : '—'}</td>
        <td class="num ${lossCls}">${loss ? Math.round(loss) + '%' : '0%'}</td>
      </tr>`;
    })
    .join('');
  let tail = '';
  if (r.running) {
    tail = '<div class="route-state"><i class="route-spin"></i>继续探测中…</div>';
  } else if (r.err) {
    tail = `<div class="route-state">跟踪中止：${esc(r.err)}</div>`;
  }
  return `<table class="grid dense plain route-grid">
      <thead><tr>
        <th class="num" style="width:52px">跳</th>
        <th style="width:146px">IP</th>
        <th style="width:196px">ASN</th>
        <th>位置</th>
        <th class="num" style="width:132px">延迟</th>
        <th class="num" style="width:72px">丢包</th>
      </tr></thead>
      <tbody>${rows}</tbody>
    </table>${tail}`;
}

/* ------------------------------- 设备信息 ------------------------------- */
async function openInfo() {
  if (!S().connected) {
    toast('请先连接服务器', 'err');
    return;
  }
  if (PANEL_MODE) {
    $('#infoPage').hidden = false;
    await loadInfo();
    return;
  }
  // 主窗口里不再铺一整页，直接开一个「服务器信息」独立窗口
  const res = await window.api.panel.open('info', S().sid || state.activeSid);
  if (!res || res.ok === false) toast((res && res.message) || '打开窗口失败', 'err');
}

function closeInfo() {
  $('#infoPage').hidden = true;
}

let infoLoading = false;
async function loadInfo() {
  if (infoLoading) return; // 上一次还没回来就不要叠加请求
  infoLoading = true;
  const body = $('#infoBody');
  // 15 秒自动刷新时不要把已有内容清空（否则每次刷新都会闪一下「正在读取」）
  const hasContent = !!body.querySelector('.info-sec');
  if (!hasContent) body.innerHTML = '<div class="info-empty">正在读取服务器信息…</div>';
  try {
    const res = await window.api.sys.detail(PANEL_MODE ? PANEL_SID : S().sid || state.activeSid);
    if (!res || !res.ok) {
      if (!hasContent) {
        body.innerHTML = `<div class="info-empty">读取失败：${esc((res && res.message) || '未知错误')}</div>`;
      }
      return;
    }
    S().detail = res.data;
    renderInfo(res.data);
  } finally {
    infoLoading = false;
  }
}

function renderInfo(d) {
  if (!d) {
    $('#infoBody').innerHTML = '<div class="info-empty">没有拿到服务器信息</div>';
    return;
  }
  $('#infoSub').textContent = [d.hostname, d.os].filter(Boolean).join(' · ');

  const kv = (k, v) => `<dt>${k}</dt><dd>${esc(v || '—')}</dd>`;
  const basic = `<div class="info-sec"><dl class="info-kv">
      ${kv('操作系统', d.os)}
      ${kv('内核', d.sysname || 'Linux')}
      ${kv('内核版本', d.kernel)}
      ${kv('硬件架构', d.arch)}
      ${kv('主机名称', d.hostname)}
      ${kv('已开机时间', d.uptime)}
    </dl></div>`;

  const cpuRows = (d.cpus || [])
    .map(
      (c) => `<tr>
      <td>${esc(c.model)}</td>
      <td class="num">${c.cores}</td>
      <td class="num">${esc(c.mhz || '—')}</td>
      <td class="num">${esc(c.cache || '—')}</td>
      <td class="num">${esc(c.bogo || '—')}</td>
    </tr>`
    )
    .join('');
  const cpu = `<div class="info-sec"><h4>CPU</h4>
    <table class="grid plain"><thead><tr>
      <th>名称</th><th class="num">核心数</th><th class="num">频率</th><th class="num">缓存</th><th class="num">BogoMips</th>
    </tr></thead><tbody>${cpuRows || '<tr><td colspan="5">—</td></tr>'}</tbody></table></div>`;

  const modes = `<div class="info-sec"><h4>CPU 占用</h4><div class="info-modes">${(d.modes || [])
    .map((m) => `<div class="info-mode"><span>${esc(m.name)}</span><b>${fmtPct(m.value)}%</b></div>`)
    .join('')}</div></div>`;

  const mem = d.mem || {};
  const swapTotal = kbToBytes(mem.swapTotalKb);
  const swapUsed = kbToBytes(mem.swapUsedKb);
  const swapText = swapTotal ? `${fmtBytes(swapUsed)} / ${fmtBytes(swapTotal)}` : '未启用';
  const memHtml = `<div class="info-sec"><h4>内存</h4><div class="info-mem">
      <span><i>总计</i>${fmtBytes(kbToBytes(mem.totalKb))}</span>
      <span><i>已使用</i>${fmtBytes(kbToBytes(mem.usedKb))}</span>
      <span><i>占比</i>${fmtPct(mem.usedPercent)}%</span>
      <span><i>剩余</i>${fmtBytes(kbToBytes(mem.availKb))}</span>
      <span><i>交换</i>${swapText}</span>
    </div></div>`;

  const ifRows = (d.ifaces || [])
    .map(
      (f) => `<tr>
      <td>${esc(f.name)}</td>
      <td class="num">${fmtBytes(f.tx)}</td>
      <td class="num">${fmtBytes(f.rx)}</td>
      <td class="num">${fmtSpeed(f.txSpeed)}</td>
      <td class="num">${fmtSpeed(f.rxSpeed)}</td>
    </tr>`
    )
    .join('');
  const nets = `<div class="info-sec"><h4>网络接口</h4>
    <table class="grid plain"><thead><tr>
      <th>名称</th><th class="num">发送</th><th class="num">接收</th><th class="num">发送速度</th><th class="num">接收速度</th>
    </tr></thead><tbody>${ifRows || '<tr><td colspan="5">—</td></tr>'}</tbody></table></div>`;

  const volRows = (d.vols || [])
    .map(
      (v) => `<tr>
      <td>${esc(v.fs)}</td>
      <td class="num">${fmtBytes(v.total)}</td>
      <td class="num">${fmtBytes(v.used)}</td>
      <td class="num">${fmtPct(v.usedPct)}%</td>
      <td class="num">${fmtBytes(v.avail)}</td>
      <td>${esc(v.mount)}</td>
    </tr>`
    )
    .join('');
  const vols = `<div class="info-sec"><h4>文件系统</h4>
    <table class="grid plain"><thead><tr>
      <th>名称</th><th class="num">大小</th><th class="num">已用</th><th class="num">占比</th><th class="num">可用</th><th>挂载点</th>
    </tr></thead><tbody>${volRows || '<tr><td colspan="6">—</td></tr>'}</tbody></table></div>`;

  const infoBodyEl = $('#infoBody');
  if (hasSelectionIn(infoBodyEl)) {
    infoDirty = true;
    return;
  }
  infoDirty = false;
  infoBodyEl.innerHTML = basic + cpu + modes + memHtml + nets + vols;
}

$('#btnInfo').addEventListener('click', openInfo);
$('#btnInfoRefresh').addEventListener('click', loadInfo);
$('#infoClose').addEventListener('click', closeInfo);
$('#infoPage').addEventListener('click', (e) => {
  if (e.target.id === 'infoPage') closeInfo();
});

/* 抽屉内点击：排序 / 过滤 / 结束进程 */
$('#drawerTools').addEventListener('click', (e) => {
  const routeBtn = e.target.closest('[data-route]');
  if (routeBtn) {
    if (!routeBtn.disabled) startRoute();
    return;
  }
  const sortBtn = e.target.closest('[data-sort]');
  if (sortBtn) {
    state.sort.proc = sortBtn.dataset.sort;
    renderPanel();
    return;
  }
  const filterBtn = e.target.closest('[data-filter]');
  if (filterBtn) {
    state.filter = filterBtn.dataset.filter;
    renderPanel();
  }
});

$('#drawerBody').addEventListener('click', async (e) => {
  const th = e.target.closest('th[data-sort]');
  if (th) {
    state.sort.proc = th.dataset.sort;
    renderPanel();
    return;
  }
  const btn = e.target.closest('button[data-kill]');
  if (!btn) return;
  const pid = Number(btn.dataset.kill);
  const name = btn.dataset.name || '进程';
  if (!pid) return toast('该连接没有 pid 信息（需要 root 权限）', 'err');
  const hard = e.shiftKey;
  const ok = await askConfirm({
    title: hard ? '强制结束进程' : '结束进程',
    html:
      `确定结束进程 <b>${esc(name)}</b>（PID ${pid}）吗？<br />` +
      `<span class="muted">${hard ? 'SIGKILL：立即终止，进程无法做清理' : 'SIGTERM：请求进程自行退出'}</span><br />` +
      `<span class="warn">结束系统或服务的关键进程，可能造成业务中断。</span>`,
    okText: hard ? '强制结束' : '结束进程',
    danger: true,
  });
  if (!ok) return;
  const res = await bridge.kill(S().sid || state.activeSid, pid, hard ? 'KILL' : 'TERM');
  if (res.ok) {
    btn.textContent = '已发送';
    btn.disabled = true;
    toast(`已向 ${name}(${pid}) 发送 ${hard ? 'SIGKILL' : 'SIGTERM'}`, 'ok');
  } else {
    toast(`结束失败：${res.message}`, 'err');
  }
});

/* ------------------------------- 会话切换 ------------------------------- */
// 把一条会话的数据整个画到主界面上（切换设备 / 刷新都用它）
function paintAll() {
  paintCards();
  paintVols();
  paintNetFoot();
  paintPing();
}

function switchSession(sid, fresh) {
  if (!sid) return;
  const s = sessionOf(sid);
  state.activeSid = sid;
  if (s.id) {
    state.activeId = s.id;
  }
  state.lastErrTs = 0;
  document.body.classList.toggle('connected', !!s.connected);
  if (!PANEL_MODE) {
    // 终端：换设备就把这台设备的输出缓冲重放一遍，之前的上下文不会丢
    term.reset();
    if (fresh) s.buf = '';
    if (s.buf) term.write(s.buf);
    $('#termTitle').textContent = s.connected
      ? s.name
        ? `${s.name} · ${s.host}`
        : s.host
      : s.state === 'connecting'
        ? '正在连接…'
        : '未连接';
    $('#termMeta').textContent =
      s.info && s.connected ? `${s.info.kernel} · ${s.info.ncpu} 核${s.info.hostname ? ' · ' + s.info.hostname : ''}` : '';
    $('#termPlaceholder').classList.toggle('hidden', !!s.connected || s.state === 'connecting');
    if (s.connected) term.focus();
  }
  setStatus(
    s.connected ? `已连接 ${s.host}` : s.state === 'connecting' ? '正在连接…' : '未连接',
    s.connected ? 'ok' : s.state === 'connecting' ? 'busy' : ''
  );
  syncConnButtons();
  $('#btnInfo').disabled = !s.connected;
  paintAll();
  renderTabs();
  renderHosts();
}

// 顶部设备标签栏：有节点在线/连接中就显示小按钮（哪怕只有一个），点一下切换
function renderTabs() {
  const box = $('#devTabs');
  if (!box) return;
  const head = box.closest('.term-head');
  const list = Object.values(state.sessions).filter((s) => s && s.sid && (s.connected || s.state === 'connecting'));
  if (!list.length || PANEL_MODE) {
    box.innerHTML = '';
    box.classList.add('hidden');
    if (head) head.classList.remove('multi');
    if (!PANEL_MODE && !list.length && !S().connected) {
      $('#termTitle').textContent = '未连接';
      $('#termMeta').textContent = '';
    }
    return;
  }
  box.classList.remove('hidden');
  // 只要走标签小按钮，头部就不显示节点名称/IP 和系统信息
  if (head) head.classList.add('multi');
  box.innerHTML = list
    .map(
      (s) =>
        `<button class="dev-tab ${s.sid === state.activeSid ? 'on' : ''} ${s.state === 'connecting' ? 'busy' : ''}"` +
        ` data-sid="${esc(s.sid)}" title="点击切换 · 右键断开连接">` +
        `<i class="dev-dot"></i>${esc(s.name || s.host || '未命名')}</button>`
    )
    .join('');
}

$('#devTabs').addEventListener('click', (e) => {
  const b = e.target.closest('[data-sid]');
  if (b) switchSession(b.dataset.sid);
});

$('#devTabs').addEventListener('contextmenu', (e) => {
  const b = e.target.closest('[data-sid]');
  if (!b) return;
  e.preventDefault();
  e.stopPropagation();
  showConnMenu(e.clientX, e.clientY, { sid: b.dataset.sid }, [{ label: '断开', act: 'disconnect' }]);
});

$('#hostList').addEventListener('contextmenu', (e) => {
  const li = e.target.closest('.host-item');
  if (!li) return;
  e.preventDefault();
  e.stopPropagation();
  const id = li.dataset.id;
  const s = state.sessions[id];
  const on = !!(s && (s.connected || s.state === 'connecting'));
  showConnMenu(e.clientX, e.clientY, { id }, on ? [{ label: '断开', act: 'disconnect' }] : [{ label: '连接', act: 'connect' }]);
});

/* ------------------------------- 亮 / 暗主题 ------------------------------- */
// 主题以主进程为准：任意窗口切换后，后端会广播给主窗口和所有独立窗口
function applyTheme(mode) {
  const light = mode === 'light';
  document.documentElement.dataset.theme = light ? 'light' : 'dark';
  document.querySelectorAll('.theme-seg .seg-btn').forEach((b) => {
    b.classList.toggle('active', b.dataset.themeMode === (light ? 'light' : 'dark'));
  });
  try {
    localStorage.setItem('theme', light ? 'light' : 'dark');
  } catch {}
}

function setTheme(mode) {
  applyTheme(mode);
  const r = bridge.theme && bridge.theme.set(mode);
  if (r && r.catch) r.catch(() => {});
}

/* ------------------------------- 设置弹窗 ------------------------------- */
function applyKeyDirInfo(r) {
  if (!r || !r.ok) return;
  const cur = r.keyDir || '';
  const def = r.defaultKeyDir || '';
  const inp = $('#keyDirPath');
  inp.value = cur;
  inp.title = cur;
  const isDefault = cur.replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase() === def.replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase();
  $('#btnKeyDirReset').hidden = isDefault;
}

function openSettings() {
  const dlg = $('#settingsDialog');
  applyTheme(document.documentElement.dataset.theme === 'light' ? 'light' : 'dark');
  if (!dlg.open) dlg.showModal();
  if (bridge.settings) {
    bridge.settings.get().then(applyKeyDirInfo).catch(() => {});
  }
}

$('#btnSettings').addEventListener('click', openSettings);
$('#btnSettingsClose').addEventListener('click', () => $('#settingsDialog').close());

document.querySelectorAll('.theme-seg .seg-btn').forEach((btn) => {
  btn.addEventListener('click', () => {
    setTheme(btn.dataset.themeMode === 'light' ? 'light' : 'dark');
  });
});

$('#btnKeyDirBrowse').addEventListener('click', async () => {
  const btn = $('#btnKeyDirBrowse');
  if (btn.disabled || !bridge.settings) return;
  btn.disabled = true;
  try {
    const r = await bridge.settings.pickKeyDir();
    if (r && r.ok) {
      if (!r.cancel) {
        applyKeyDirInfo(r);
        toast('密钥存放目录已更新', 'ok');
      }
    } else {
      toast((r && r.message) || '更改目录失败', 'err');
    }
  } catch (e) {
    toast('更改目录失败', 'err');
  } finally {
    btn.disabled = false;
  }
});

$('#btnKeyDirOpen').addEventListener('click', async () => {
  if (!bridge.settings) return;
  const r = await bridge.settings.openKeyDir();
  if (r && r.ok === false) toast(r.message || '无法打开目录', 'err');
});

$('#btnKeyDirReset').addEventListener('click', async () => {
  if (!bridge.settings) return;
  const r = await bridge.settings.setKeyDir('');
  if (r && r.ok) {
    applyKeyDirInfo(r);
    toast('已恢复默认目录', 'ok');
  } else {
    toast((r && r.message) || '恢复失败', 'err');
  }
});

document.querySelectorAll('.author-link[data-url]').forEach((btn) => {
  btn.addEventListener('click', () => {
    bridge.openExternal(btn.dataset.url);
  });
});

if (bridge.theme && bridge.theme.onChange) {
  bridge.theme.onChange((mode) => applyTheme(mode === 'light' ? 'light' : 'dark'));
}

/* --------------------------- 独立窗口（明细页）模式 --------------------------- */
// index.html?panel=cpu&sid=h_xxx —— 后端 openPanel 打开的第二个窗口走这条分支：
// 只显示一块内容，数据靠 panel.snapshot 每秒轮询（事件只会推给主窗口）。
function applySnap(snap) {
  const s = sessionOf(PANEL_SID);
  if (!snap) return;
  if (snap.host) s.host = snap.host;
  if (snap.name) s.name = snap.name;
  if (snap.stats) s.stats = snap.stats;
  if (snap.hist) {
    s.hist = {
      cpu: Array.isArray(snap.hist.cpu) ? snap.hist.cpu.map(Number) : [],
      down: Array.isArray(snap.hist.down) ? snap.hist.down.map(Number) : [],
      up: Array.isArray(snap.hist.up) ? snap.hist.up.map(Number) : [],
    };
  }
  if (Array.isArray(snap.procs)) s.procs = snap.procs;
  if (Array.isArray(snap.conns)) s.conns = snap.conns;
  if (snap.hasBytes != null) s.hasBytes = snap.hasBytes;
  if (Array.isArray(snap.vols)) s.vols = snap.vols;
  if (Array.isArray(snap.ping)) s.ping = snap.ping.map((v) => (v == null ? null : Number(v)));
  if (snap.pingLast != null) s.pingLast = snap.pingLast;
  if (snap.info) s.info = snap.info;
  if (snap.route) {
    const r = snap.route;
    s.route = {
      running: !!r.running,
      hops: Array.isArray(r.hops) ? r.hops : [],
      target: r.target || s.route.target,
      local: r.local || '',
      tool: r.tool || '',
      err: r.err || '',
      ms: Number(r.ms) || 0,
      count: Number(r.count) || 0,
      geoBusy: !!r.geoBusy,
    };
  }
  s.connected = snap.state !== 'closed' && snap.state !== 'error';
}

async function pollPanel() {
  try {
    const res = await window.api.panel.snapshot(PANEL_SID);
    if (!res || !res.ok) {
      if (res && res.message) {
        $('#drawerSub').textContent = res.message;
      }
      return;
    }
    applySnap(res.snap);
    if (state.panel === 'info') {
      if (res.snap && res.snap.detail) {
        S().detail = res.snap.detail;
        renderInfo(res.snap.detail);
      }
    } else {
      renderPanel();
    }
  } catch (e) {}
}

function bootPanelWindow() {
  document.body.classList.add('panel-mode');
  document.body.classList.add('connected');
  // 新增主机是独立窗口：直接把表单铺满窗口，不要主界面
  if (PANEL_KIND === 'hostnew') {
    document.body.classList.add('host-mode');
    openHostDialog(null);
    return;
  }
  state.panel = PANEL_KIND;
  state.activeSid = PANEL_SID;
  // 进程排行：从哪张卡进来就先用哪种排序（CPU 卡 → 按 CPU，内存卡 → 按内存）
  if (PANEL_KIND === 'proc' && (PANEL_SORT === 'cpu' || PANEL_SORT === 'rssKb')) {
    state.sort.proc = PANEL_SORT;
  }
  const s = sessionOf(PANEL_SID);
  s.connected = true;
  s.state = 'ready';
  if (PANEL_KIND === 'info') {
    $('#drawer').classList.remove('show');
    $('#infoPage').hidden = false;
    $('#infoSub').textContent = '读取中…';
    loadInfo();
    setInterval(loadInfo, 15000); // 15 秒自动刷一次，也可手动点「刷新」
    return;
  }
  if (PANEL_KIND === 'files') {
    $('#drawer').classList.remove('show');
    $('#filePage').hidden = false;
    if (window.FileUI) window.FileUI.boot(PANEL_SID);
    return;
  }
  if (PANEL_KIND === 'editor') {
    $('#drawer').classList.remove('show');
    $('#editorPage').hidden = false;
    if (window.FileUI && window.FileUI.bootEditor) window.FileUI.bootEditor(PANEL_SID, QS.get('extra') || '');
    return;
  }
  $('#drawer').classList.add('show');
  renderPanel();
  pollPanel();
  setInterval(pollPanel, 1000);
  // 路由跟踪是独立窗口里真发起的一次探测，打开就自动跑
  if (PANEL_KIND === 'route') setTimeout(() => startRoute(), 300);
}

/* 主窗口再点另一张卡时，后端会调它来切换排序（窗口不重开） */
window.__procSort = function (key) {
  if (key !== 'cpu' && key !== 'rssKb') return;
  state.sort.proc = key;
  if (PANEL_MODE && state.panel === 'proc') renderPanel();
};

/* ------------------------------- 启动 ------------------------------- */
const bootTheme = (() => {
  try {
    return localStorage.getItem('theme') === 'dark' ? 'dark' : 'light';
  } catch {
    return 'light';
  }
})();
applyTheme(bootTheme);

// 主题以主进程为准：主窗口启动时登记一次，独立窗口打开时按它对齐
if (bridge.theme) {
  if (PANEL_MODE) {
    bridge.theme
      .get()
      .then((r) => {
        if (r && (r.mode === 'light' || r.mode === 'dark')) applyTheme(r.mode);
      })
      .catch(() => {});
  } else {
    setTheme(bootTheme);
  }
}

if (PANEL_MODE) {
  bootPanelWindow();
} else {
  // 新增主机在独立窗口里保存后，后端会把最新列表广播过来
  if (bridge.hosts && bridge.hosts.onChange) {
    bridge.hosts.onChange((list) => {
      state.hosts = Array.isArray(list) ? list : state.hosts;
      if (!state.activeId && state.hosts.length) state.activeId = state.hosts[0].id;
      renderHosts();
    });
  }
  refreshHosts().then(() => {
    paintAll();
    if (state.hosts.length) {
      state.activeId = state.hosts[0].id;
      renderHosts();
    }
    syncConnButtons();
    renderTabs();
  });
}
