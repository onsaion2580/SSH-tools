/* 文件管理：走同一条 SSH 连接上的 SFTP 子系统，独立窗口里使用。
   交互照着宝塔面板那套来：右键菜单、多选、复制/剪切/粘贴、新建文件、权限、
   压缩/解压、在线编辑、按列排序、隐藏点文件。
   所有远端操作都是异步的（后端 goroutine 干活后按 req 号广播回来），
   这样列慢盘目录、传大文件、打包解包时界面不会卡住。 */
(function () {
  const $ = (s) => document.querySelector(s);

  const ARCHIVE_RE = /\.(tar\.gz|tgz|tar\.bz2|tbz2|tar\.xz|txz|tar|zip|gz)$/i;
  const TEXT_RE = /\.(txt|md|markdown|conf|cfg|ini|json|ya?ml|sh|bash|profile|zsh|py|js|mjs|cjs|jsx|ts|tsx|vue|go|php|html?|css|scss|less|log|service|env|sql|lua|rs|java|c|h|cpp|hpp|toml|xml|properties|crt|pem|dockerfile)$/i;

  let sid = '';
  // 每个窗口实例的唯一标识：回包广播给所有窗口时，只认领本窗口发出的请求，避免与文件管理/其它编辑器窗口抢 req 号
  const clientId = Math.random().toString(36).slice(2) + Date.now().toString(36);
  let cwd = '';
  let home = '';
  let parent = '';
  let all = [];          // 后端返回的原始目录项
  let view = [];         // 过滤 + 排序后真正显示的
  let sel = new Set();   // 选中项的 path
  let anchor = -1;       // Shift 连选的锚点
  let sortKey = 'name';
  let sortDir = 1;       // 1 升序 / -1 降序
  let viewMode = localStorage.getItem('woker.fileView') === 'grid' ? 'grid' : 'list';
  let clip = null;       // { mode:'copy'|'cut', paths:[...] }
  let seq = 0;
  let loading = false;
  let navWant = null;     // 读目录期间用户又点了要去的地方，读完接着跳
  let editing = null;    // { path, name, dirty }
  let lastClick = { path: '', t: 0 }; // 自己判双击：WebView2 里 dblclick 事件不可靠
  let marqueeClick = false;           // 框选结束后的那一次 click 不再清空选择
  const pending = new Map();

  /* 宝塔同款文件图标（css_sprites.png 雪碧图 + icon-bg / *-icon 定位类） */
  const ICON_EXT_MAP = {
    php: 'php-icon',
    py: 'py-icon', pyw: 'py-icon',
    sh: 'sh-icon', bash: 'sh-icon', zsh: 'sh-icon',
    js: 'js-icon', mjs: 'js-icon', cjs: 'js-icon', jsx: 'js-icon',
    css: 'css-icon', less: 'css-icon', scss: 'css-icon',
    html: 'html-icon', htm: 'html-icon',
    xml: 'xml-icon',
    json: 'json-icon',
    sql: 'sql-icon',
    java: 'java-icon',
    lua: 'lua-icon',
    log: 'log-icon',
    doc: 'doc-icon', docx: 'doc-icon',
    xls: 'xls-icon', xlsx: 'xls-icon', csv: 'xls-icon',
    ppt: 'ppt-icon', pptx: 'ppt-icon',
    pdf: 'pdf-icon',
    png: 'png-icon', svg: 'png-icon',
    jpg: 'jpg-icon', jpeg: 'jpeg-icon',
    gif: 'gif-icon', bmp: 'bmp-icon', webp: 'webp-icon', ico: 'ico-icon',
    mp4: 'mp4-icon', avi: 'avi-icon', mkv: 'mkv-icon', mov: 'mov-icon',
    mpg: 'mpg-icon', mpeg: 'mpeg-icon', webm: 'webm-icon',
    rm: 'rm-icon', rmvb: 'rmvb-icon', wmv: 'wmv-icon', flv: 'mp4-icon',
    mp3: 'wma-icon', wma: 'wma-icon', wav: 'wma-icon', flac: 'wma-icon', ogg: 'wma-icon', m4a: 'wma-icon',
    swf: 'swf-icon', apk: 'apk-icon', cdr: 'cdr-icon',
    mdb: 'access-icon', accdb: 'access-icon',
  };
  const ARCHIVE_ICON_EXTS = /^(zip|rar|7z|gz|tgz|tar|bz2|xz|war)$/;

  function iconClassFor(e) {
    if (e.isDir) return 'folder-icon';
    const name = String(e.name || '').toLowerCase();
    if (/^(\.bashrc|\.bash_profile|\.zshrc|\.profile|bashrc|profile)$/.test(name)) return 'sh-icon';
    const ext = name.indexOf('.') >= 0 ? name.split('.').pop() : '';
    if (ARCHIVE_ICON_EXTS.test(ext)) return 'compress-icon';
    return ICON_EXT_MAP[ext] || 'file-icon';
  }

  function api() {
    return window.api.files;
  }

  function ask(op, payload) {
    // 慢操作（上传/下载/压缩/解压）给足时间，其余 30 秒超时：
    // 任何一条回包丢了也只报错，不会把「正在读取目录…」卡死在这里
    const slow =
      op === 'upload' || op === 'uploadpaths' || op === 'download' || op === 'compress' || op === 'extract';
    const ms = slow ? 600000 : 30000;
    return new Promise((resolve) => {
      const fn = api()[op];
      if (!fn) {
        resolve({ ok: false, message: '不支持的接口：' + op });
        return;
      }
      const req = ++seq;
      let done = false;
      const finish = (v) => {
        if (done) return;
        done = true;
        clearTimeout(timer);
        pending.delete(req);
        resolve(v);
      };
      const timer = setTimeout(() => finish({ ok: false, message: '请求超时（服务器没回应）' }), ms);
      pending.set(req, finish);
      const panel = typeof PANEL_KIND !== 'undefined' ? PANEL_KIND : 'files';
      fn(Object.assign({ sid, req, panel, client: clientId }, payload || {})).catch(() => {
        finish({ ok: false, message: '请求发送失败' });
      });
    });
  }

  function toastMsg(text, type) {
    if (window.toast) window.toast(text, type || '');
  }

  function fmtTime(sec) {
    if (!sec) return '--';
    const d = new Date(sec * 1000);
    const p = (n) => String(n).padStart(2, '0');
    return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
  }

  function fmtSize(e) {
    if (e.isDir) return '—';
    return window.fmtBytes ? window.fmtBytes(e.size) : e.size + ' B';
  }

  function say(text) {
    const foot = $('#fileFoot');
    if (foot) foot.textContent = text;
    const ep = $('#editorPage');
    const st = $('#fileEditStatus');
    if (st && ep && !ep.hidden) st.textContent = text || '';
  }

  function joinPath(dir, name) {
    return (dir === '/' ? '' : dir.replace(/\/+$/, '')) + '/' + String(name).replace(/^\/+/, '');
  }

  function selEntries() {
    return view.filter((e) => sel.has(e.path));
  }

  /* ---------------------------- 列表与状态 ---------------------------- */

  function buildView() {
    // 点开头的隐藏文件现在一律显示（宝塔默认也是全显示）
    let list = all.slice();
    list.sort((a, b) => {
      if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
      let r = 0;
      if (sortKey === 'size') r = a.size - b.size;
      else if (sortKey === 'mtime') r = a.mtime - b.mtime;
      else r = String(a.name).toLowerCase() < String(b.name).toLowerCase() ? -1 : String(a.name).toLowerCase() > String(b.name).toLowerCase() ? 1 : 0;
      return r * sortDir;
    });
    view = list;
  }

  function paintHead() {
    const sub = $('#fileSub');
    if (sub) {
      const n = sel.size;
      sub.textContent = `${cwd ? 'SFTP · ' + cwd : 'SFTP'} · ${all.length} 项` + (n ? ` · 选中 ${n}` : '');
    }
    const p = $('#filePath');
    if (p && document.activeElement !== p) p.value = cwd;
    const up = $('#fileUp');
    if (up) up.disabled = !cwd || cwd === '/';

    const n = sel.size;
    const one = selEntries()[0];
    const set = (id, on) => {
      const b = $('#' + id);
      if (b) b.disabled = !on;
    };
    set('fileDownload', n === 1 && one && !one.isDir);
    set('fileCopy', n >= 1);
    set('fileCut', n >= 1);
    set('filePaste', !!clip);
    set('fileDelete', n >= 1);
    set('fileChmod', n >= 1);
    set('fileZip', n >= 1);
    set('fileUnzip', n === 1 && one && ARCHIVE_RE.test(one.name));

    const pasteBtn = $('#filePaste');
    if (pasteBtn) pasteBtn.textContent = clip ? `粘贴(${clip.paths.length})` : '粘贴';
    const viewBtn = $('#fileView');
    if (viewBtn) viewBtn.textContent = viewMode === 'grid' ? '列表' : '图标';

    document.querySelectorAll('.file-row-head .sort').forEach((el) => {
      el.classList.toggle('asc', el.dataset.sort === sortKey && sortDir === 1);
      el.classList.toggle('desc', el.dataset.sort === sortKey && sortDir === -1);
    });
  }

  function paintList() {
    const box = $('#fileList');
    if (!box) return;
    box.classList.toggle('grid', viewMode === 'grid');
    const head = document.querySelector('.file-row-head');
    if (head) head.hidden = viewMode === 'grid';
    if (!view.length) {
      box.innerHTML = '<div class="file-empty">这里没有文件</div>';
      return;
    }
    box.innerHTML = view
      .map((e, i) => {
        const cls = e.isDir ? 'dir' : 'file';
        const iconCls = iconClassFor(e);
        const selCls = sel.has(e.path) ? ' sel' : '';
        return (
          `<div class="file-row${selCls}" data-i="${i}">` +
          `<span class="ficon ${cls}"><i class="icon-bg ${iconCls}"></i></span>` +
          `<span class="fname" title="${window.esc(e.name)}">${window.esc(e.name)}${e.isLink ? '<i class="flink">链接</i>' : ''}</span>` +
          `<span class="fsize">${fmtSize(e)}</span>` +
          `<span class="fmode">${window.esc(e.mode || '')}</span>` +
          `<span class="ftime">${fmtTime(e.mtime)}</span>` +
          `<span class="fowner">${window.esc(e.owner || '')}</span>` +
          `</div>`
        );
      })
      .join('');
  }

  function paint() {
    buildView();
    paintList();
    paintHead();
  }

  async function nav(target) {
    // 读目录期间再点「上级/主目录/前往」不丢：先记下来，这一轮结束后接着读
    if (loading) {
      navWant = target;
      return;
    }
    loading = true;
    try {
      say('正在读取目录…');
      const r = await ask('list', { path: target || '' });
      if (!r || !r.ok) {
        toastMsg((r && r.message) || '读取目录失败', 'err');
        say((r && r.message) || '读取目录失败');
        return;
      }
      cwd = r.path || target || '';
      parent = r.parent || '';
      if (r.home) home = r.home;
      all = Array.isArray(r.entries) ? r.entries : [];
      sel = new Set();
      anchor = -1;
      paint();
      say('');
    } finally {
      loading = false;
      if (navWant !== null) {
        const next = navWant;
        navWant = null;
        nav(next);
      }
    }
  }

  /* ------------------------------ 各种操作 ------------------------------ */

  async function mkdir() {
    const name = await askName('新建文件夹', '', '在当前目录下创建，支持 a/b 这样的多级路径');
    if (!name) return;
    say('正在创建…');
    const r = await ask('mkdir', { path: joinPath(cwd, name) });
    if (!r || !r.ok) return toastMsg((r && r.message) || '创建失败', 'err');
    toastMsg('已新建文件夹');
    nav(cwd);
  }

  async function newfile() {
    const name = await askName('新建文件', '', '留空内容，进入后可以双击编辑');
    if (!name) return;
    say('正在创建…');
    const r = await ask('newfile', { path: joinPath(cwd, name) });
    if (!r || !r.ok) return toastMsg((r && r.message) || '创建失败', 'err');
    toastMsg('已新建文件');
    nav(cwd);
  }

  async function renameOne(e) {
    const item = e || selEntries()[0];
    if (!item) return;
    const name = await askName('重命名', item.name, '只改名字，不改位置');
    if (!name || name === item.name) return;
    say('正在重命名…');
    const r = await ask('rename', { path: item.path, to: joinPath(cwd, name) });
    if (!r || !r.ok) return toastMsg((r && r.message) || '重命名失败', 'err');
    toastMsg('已重命名');
    nav(cwd);
  }

  async function removeSel(only) {
    const items = only ? [only] : selEntries();
    if (!items.length) return;
    const dirs = items.filter((e) => e.isDir).length;
    const ok = await window.askConfirm({
      title: items.length > 1 ? `删除 ${items.length} 项` : items[0].isDir ? '删除目录' : '删除文件',
      html:
        (items.length === 1
          ? `确定删除 <b>${window.esc(items[0].name)}</b> 吗？`
          : `确定删除选中的 <b>${items.length}</b> 项吗？`) +
        (dirs ? '<br /><span class="modal-hint">目录会连同里面的内容一起删除，不可恢复。</span>' : '<br /><span class="modal-hint">删除后不可恢复。</span>'),
      okText: '删除',
      danger: true,
    });
    if (!ok) return;
    say('正在删除…');
    const r = await ask('remove', { paths: items.map((e) => e.path), isDir: items.length === 1 && items[0].isDir });
    if (!r || !r.ok) return toastMsg((r && r.message) || '删除失败', 'err');
    toastMsg(r.message || '已删除');
    sel = new Set();
    nav(cwd);
  }

  async function downloadOne(e) {
    const item = e || selEntries()[0];
    if (!item) return;
    if (item.isDir) {
      toastMsg('目录不能直接下载：先勾选后点「压缩」，再下载压缩包', 'err');
      return;
    }
    const r = await ask('download', { path: item.path, name: item.name });
    if (!r || r.cancel) return;
    if (!r.ok) return toastMsg(r.message || '下载失败', 'err');
    toastMsg(r.message || '已下载');
  }

  async function upload() {
    const r = await ask('upload', { path: cwd });
    if (!r || r.cancel) return;
    if (!r.ok) toastMsg(r.message || '上传失败', 'err');
    else toastMsg(r.message || '已上传');
    nav(cwd);
  }

  async function chmodSel() {
    if (!sel.size) return;
    const item = selEntries()[0];
    const cur = (item.mode || '').slice(-9);
    const guess = permToOctal(cur);
    const val = await askName('修改权限', guess, `当前 ${cur || '未知'}，填 755 / 644 这样的三位八进制；选中 ${sel.size} 项会一起改`);
    if (!val) return;
    say('正在修改权限…');
    const r = await ask('chmod', { paths: selEntries().map((e) => e.path), mode: val.trim() });
    if (!r || !r.ok) return toastMsg((r && r.message) || '修改权限失败', 'err');
    toastMsg(r.message || '权限已修改');
    nav(cwd);
  }

  function permToOctal(s) {
    if (!s || s.length !== 9) return '755';
    let out = '';
    for (let i = 0; i < 9; i += 3) {
      const t = s.slice(i, i + 3);
      out += String((t[0] === 'r' ? 4 : 0) + (t[1] === 'w' ? 2 : 0) + (t[2] === 'x' || t[2] === 's' || t[2] === 't' ? 1 : 0));
    }
    return out;
  }

  function copySel(cut) {
    const items = selEntries();
    if (!items.length) return;
    clip = { mode: cut ? 'cut' : 'copy', paths: items.map((e) => e.path) };
    paintHead();
    toastMsg((cut ? '已剪切 ' : '已复制 ') + items.length + ' 项');
  }

  async function pasteHere() {
    if (!clip) return;
    say('正在粘贴…');
    const payload = { paths: clip.paths, to: cwd, path: cwd, cut: clip.mode === 'cut' };
    const r = await ask('paste', payload);
    if (!r || !r.ok) return toastMsg((r && r.message) || '粘贴失败', 'err');
    toastMsg(r.message || '已粘贴');
    if (clip.mode === 'cut') clip = null;
    nav(cwd);
  }

  async function compressSel() {
    const items = selEntries();
    if (!items.length) return;
    const base = items.length === 1 ? items[0].name : 'archive';
    const def = (base.replace(/\.[^.]+$/, '') || 'archive') + '.tar.gz';
    const name = await askName('压缩', def, '默认 .tar.gz；写成 .zip 会尽量用 zip 打包');
    if (!name) return;
    say('正在压缩…');
    const r = await ask('compress', { path: cwd, paths: items.map((e) => e.path), name });
    if (!r || !r.ok) return toastMsg((r && r.message) || '压缩失败', 'err');
    toastMsg(r.message || '已压缩');
    nav(cwd);
  }

  async function extractSel(e) {
    const item = e || selEntries()[0];
    if (!item) return;
    if (!ARCHIVE_RE.test(item.name)) return toastMsg('不是可识别的压缩包', 'err');
    say('正在解压…');
    const r = await ask('extract', { path: cwd, paths: [item.path], to: cwd });
    if (!r || !r.ok) return toastMsg((r && r.message) || '解压失败', 'err');
    toastMsg(r.message || '已解压');
    nav(cwd);
  }

  /* ------------------------------ 在线编辑 ------------------------------ */

  function b64encode(text) {
    const bytes = new TextEncoder().encode(text);
    let bin = '';
    const chunk = 0x8000;
    for (let i = 0; i < bytes.length; i += chunk) {
      bin += String.fromCharCode.apply(null, bytes.subarray(i, i + chunk));
    }
    return btoa(bin);
  }

  function b64decodeToBytes(b64) {
    const bin = atob(b64);
    const bytes = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
    return bytes;
  }

  function isEditorWin() {
    return typeof PANEL_KIND !== 'undefined' && PANEL_KIND === 'editor';
  }

  function openEntry(e) {
    if (e.isDir) {
      nav(e.path);
      return;
    }
    const looksText = TEXT_RE.test(e.name) || e.size <= 64 * 1024;
    if (!looksText) {
      downloadOne(e);
      return;
    }
    // 单独弹一个「编辑器」窗口改代码，文件管理窗口保留不动
    if (window.api && window.api.panel) {
      window.api.panel.open('editor', sid, '', e.path).then((res) => {
        if (res && res.ok === false) toastMsg(res.message || '无法打开编辑器', 'err');
      }).catch(() => toastMsg('无法打开编辑器', 'err'));
    }
  }

  async function loadEditorFile(filePath) {
    if (!filePath) {
      say('缺少文件路径');
      return;
    }
    say('正在读取…');
    const r = await ask('read', { path: filePath });
    const name = String(filePath).split('/').pop() || filePath;
    if (!r || !r.ok || r.data === undefined) {
      const msg = (r && r.message) || '读取失败';
      say(msg);
      toastMsg(msg, 'err');
      return;
    }
    const bytes = b64decodeToBytes(r.data);
    for (let i = 0; i < bytes.length; i++) {
      if (bytes[i] === 0) {
        say('二进制文件不支持文本编辑');
        toastMsg('这是二进制文件，不支持文本编辑', 'err');
        return;
      }
    }
    const text = new TextDecoder('utf-8', { fatal: false }).decode(bytes);
    openEditor({ path: filePath, name }, text);
    say('');
  }

  let cmEditor = null; // CodeMirror 实例（复用，不反复重建）

  // 按扩展名 / 特殊文件名挑语法高亮模式（CodeMirror MIME）
  function modeForFile(name, path) {
    const base = String(name || '').toLowerCase();
    if (/^dockerfile(\.|$)/.test(base) || /\.dockerfile$/.test(base)) return 'text/x-dockerfile';
    if (base === 'nginx.conf' || (path && path.indexOf('/nginx/') >= 0 && /\.(conf|vhost)$/.test(base))) return 'text/x-nginx-conf';
    if (/^(\.bashrc|\.bash_profile|\.zshrc|\.profile|bashrc|profile)$/.test(base)) return 'text/x-sh';
    const ext = base.split('.').pop();
    const map = {
      sh: 'text/x-sh', bash: 'text/x-sh', zsh: 'text/x-sh',
      py: 'text/x-python', pyw: 'text/x-python',
      js: 'text/javascript', mjs: 'text/javascript', cjs: 'text/javascript', jsx: 'text/javascript',
      ts: 'text/typescript', tsx: 'text/typescript',
      json: 'application/json',
      html: 'text/html', htm: 'text/html',
      xml: 'application/xml', svg: 'application/xml',
      css: 'text/css', scss: 'text/x-scss', less: 'text/x-less',
      yaml: 'text/x-yaml', yml: 'text/x-yaml',
      sql: 'text/x-sql',
      md: 'text/x-markdown', markdown: 'text/x-markdown',
      php: 'application/x-httpd-php',
      nginx: 'text/x-nginx-conf',
      lua: 'text/x-lua',
      toml: 'text/x-toml',
      go: 'text/x-go',
      c: 'text/x-csrc', h: 'text/x-csrc', cpp: 'text/x-c++src', cc: 'text/x-c++src', hpp: 'text/x-c++src',
      java: 'text/x-java', cs: 'text/x-csharp',
    };
    return map[ext] || null;
  }

  function editorThemeName() {
    return document.documentElement.dataset.theme === 'light' ? 'eclipse' : 'monokai';
  }

  function paintEditTitle() {
    const el = $('#fileEditName');
    if (el && editing) el.textContent = (editing.dirty ? '● ' : '') + editing.path;
  }

  function ensureCM() {
    if (cmEditor || typeof window.CodeMirror !== 'function') return cmEditor;
    const area = $('#fileEditArea');
    cmEditor = window.CodeMirror.fromTextArea(area, {
      theme: editorThemeName(),
      lineNumbers: true,
      lineWrapping: true,
      styleActiveLine: true,
      matchBrackets: true,
      autoCloseBrackets: true,
      foldGutter: true,
      gutters: ['CodeMirror-linenumbers', 'CodeMirror-foldgutter'],
      indentUnit: 4,
      tabSize: 4,
      extraKeys: {
        'Ctrl-S': () => saveEditor(),
        'Cmd-S': () => saveEditor(),
        'Ctrl-H': 'replace',
        F3: 'findNext',
        'Shift-F3': 'findPrev',
        'Shift-Tab': 'indentLess',
      },
    });
    cmEditor.on('change', () => {
      if (editing && !editing.loading) {
        editing.dirty = true;
        paintEditTitle();
      }
    });
    return cmEditor;
  }

  function openEditor(info, text) {
    const box = $('#fileEdit');
    const area = $('#fileEditArea');
    if (!box || !area) return;
    box.hidden = false;
    editing = { path: info.path, name: info.name, dirty: false, saving: false, loading: true };
    const cm = ensureCM();
    if (cm) {
      cm.setOption('mode', modeForFile(info.name, info.path));
      cm.setOption('theme', editorThemeName());
      cm.setValue(text || '');
      cm.clearHistory();
    } else {
      area.value = text || '';
    }
    editing.loading = false;
    paintEditTitle();
    setTimeout(() => {
      if (!editing || editing.path !== info.path) return;
      if (cm) {
        cm.refresh();
        cm.setCursor({ line: 0, ch: 0 });
        cm.scrollTo(0, 0);
        cm.focus();
      } else {
        area.focus();
      }
    }, 30);
  }

  function closeEditor() {
    editing = null;
    closeCMMenu();
    if (isEditorWin() && window.api && window.api.panel) {
      window.api.panel.closeSelf().catch(() => {});
    }
  }

  async function saveEditor() {
    if (!editing || editing.saving) return;
    const area = $('#fileEditArea');
    const value = cmEditor ? cmEditor.getValue() : area.value;
    const target = editing;
    target.saving = true;
    say('正在保存…');
    try {
      const data = b64encode(value);
      const r = await ask('write', { path: target.path, data });
      if (!r || !r.ok) return toastMsg((r && r.message) || '保存失败', 'err');
      if (editing !== target) return;
      target.dirty = false;
      paintEditTitle();
      toastMsg('已保存 ' + target.name, 'ok');
      say('已保存 ' + target.name);
    } finally {
      target.saving = false;
    }
  }

  /* 编辑器内右键菜单：复制 / 剪切 / 粘贴 / 全选 / 查找 / 替换（直接操作 CodeMirror 选区） */
  let cmMenuEl = null;

  function closeCMMenu() {
    if (cmMenuEl) {
      cmMenuEl.remove();
      cmMenuEl = null;
    }
  }

  function showCMMenu(x, y) {
    closeCMMenu();
    const cm = cmEditor;
    if (!cm) return;
    const hasSel = !!cm.getSelection();
    const items = [
      { label: '复制', disabled: !hasSel, act: async () => { const t = cm.getSelection(); if (t) { await window.api.clip.write(t); cm.focus(); } } },
      { label: '剪切', disabled: !hasSel, act: async () => { const t = cm.getSelection(); if (t) { await window.api.clip.write(t); cm.replaceSelection(''); cm.focus(); } } },
      { label: '粘贴', act: async () => { const t = await window.api.clip.read(); if (t) { cm.focus(); cm.replaceSelection(t); } } },
      { sep: true },
      { label: '全选', act: () => { cm.focus(); cm.execCommand('selectAll'); } },
      { label: '查找', act: () => { cm.focus(); cm.execCommand('find'); } },
      { label: '替换', act: () => { cm.focus(); cm.execCommand('replace'); } },
    ];
    const el = document.createElement('div');
    el.className = 'file-menu';
    el.style.position = 'fixed';
    el.style.zIndex = '90';
    el.innerHTML = items
      .map((it, i) =>
        it.sep
          ? '<div class="fm-sep"></div>'
          : `<button type="button" class="fm-item" data-ci="${i}"${it.disabled ? ' disabled' : ''}>${window.esc(it.label)}</button>`
      )
      .join('');
    document.body.appendChild(el);
    el.hidden = false;
    const r = el.getBoundingClientRect();
    el.style.left = `${Math.max(8, Math.min(x, window.innerWidth - r.width - 8))}px`;
    el.style.top = `${Math.max(8, Math.min(y, window.innerHeight - r.height - 8))}px`;
    cmMenuEl = el;
    el.addEventListener('click', (ev) => {
      const b = ev.target.closest('button[data-ci]');
      if (!b || b.disabled) return;
      const it = items[Number(b.dataset.ci)];
      closeCMMenu();
      if (it && it.act) it.act();
    });
  }

  document.addEventListener('mousedown', (e) => {
    if (cmMenuEl && !cmMenuEl.contains(e.target)) closeCMMenu();
  }, true);

  /* ------------------------------ 右键菜单 ------------------------------ */

  function menuItems(target) {
    const items = [];
    if (target) {
      const one = target;
      items.push({ label: one.isDir ? '打开' : '编辑 / 打开', act: () => openEntry(one) });
      if (!one.isDir) items.push({ label: '下载到本地', act: () => downloadOne(one) });
      items.push({ sep: true });
      items.push({ label: '重命名', act: () => renameOne(one) });
      items.push({ label: '复制', act: () => { sel = new Set([one.path]); copySel(false); } });
      items.push({ label: '剪切', act: () => { sel = new Set([one.path]); copySel(true); } });
      if (clip) items.push({ label: `粘贴到此处`, act: pasteHere });
      items.push({ sep: true });
      items.push({ label: '修改权限', act: () => { if (!sel.has(one.path)) sel = new Set([one.path]); chmodSel(); } });
      items.push({ label: '压缩', act: () => { if (!sel.has(one.path)) sel = new Set([one.path]); compressSel(); } });
      if (ARCHIVE_RE.test(one.name)) items.push({ label: '解压到当前目录', act: () => extractSel(one) });
      items.push({ sep: true });
      items.push({ label: '删除', danger: true, act: () => removeSel(sel.has(one.path) ? null : one) });
      return items;
    }
    items.push({ label: '新建文件夹', act: mkdir });
    items.push({ label: '新建文件', act: newfile });
    items.push({ label: '上传文件…', act: upload });
    items.push({ sep: true });
    items.push({ label: '粘贴', disabled: !clip, act: pasteHere });
    items.push({ label: '刷新', act: () => nav(cwd) });
    items.push({ sep: true });
    items.push({ label: setViewModeLabel(), act: () => setViewMode(viewMode === 'grid' ? 'list' : 'grid') });
    return items;
  }

  function showMenu(x, y, target) {
    const box = $('#fileMenu');
    if (!box) return;
    const items = menuItems(target);
    box.innerHTML = items
      .map((it, i) =>
        it.sep
          ? '<div class="fm-sep"></div>'
          : `<button class="fm-item${it.danger ? ' danger' : ''}" data-k="${i}"${it.disabled ? ' disabled' : ''}>${window.esc(it.label)}</button>`
      )
      .join('');
    box.hidden = false;
    box.style.left = '0px';
    box.style.top = '0px';
    const w = box.offsetWidth;
    const h = box.offsetHeight;
    const maxX = window.innerWidth - w - 8;
    const maxY = window.innerHeight - h - 8;
    box.style.left = Math.max(8, Math.min(x, maxX)) + 'px';
    box.style.top = Math.max(8, Math.min(y, maxY)) + 'px';
    box.querySelectorAll('.fm-item').forEach((btn) => {
      btn.addEventListener('click', () => {
        const it = items[Number(btn.dataset.k)];
        hideMenu();
        if (it && !it.disabled) it.act();
      });
    });
  }

  function hideMenu() {
    const box = $('#fileMenu');
    if (box) box.hidden = true;
  }

  /* ---------------------- 视图模式：列表 / 大图标 ---------------------- */

  function setViewModeLabel() {
    return viewMode === 'grid' ? '切换成列表' : '切换成大图标';
  }

  function setViewMode(m) {
    viewMode = m === 'grid' ? 'grid' : 'list';
    try {
      localStorage.setItem('woker.fileView', viewMode);
    } catch (e) {}
    paint();
  }

  /* ------------------------ 拖拽上传（支持整个文件夹） ------------------------ */

  const UP_CHUNK = 512 * 1024; // 每块 512KB：base64 后约 700KB，单条消息不至于压垮桥

  function b64encodeBytes(bytes) {
    let bin = '';
    const chunk = 0x8000;
    for (let i = 0; i < bytes.length; i += chunk) {
      bin += String.fromCharCode.apply(null, bytes.subarray(i, i + chunk));
    }
    return btoa(bin);
  }

  /* ---------------------------- 上传情况面板 ---------------------------- */
  // 拖拽上传（前端分块）和后端流式上传（上传按钮）都往这里报进度，
  // 面板按任务一行：名称、进度条、已传/总量、状态。

  const upTasks = new Map(); // id -> { id, name, total, done, state, message }

  function upsPanel() {
    return $('#fileUps');
  }

  function upsOpen(on) {
    const p = upsPanel();
    if (!p) return;
    p.hidden = !on;
    if (on) renderUps();
  }

  function upsShow(on) {
    const p = upsPanel();
    if (p) p.hidden = !on;
  }

  function upCount() {
    let n = 0;
    upTasks.forEach((t) => {
      if (t.state === 'start' || t.state === 'progress') n += 1;
    });
    return n;
  }

  function upSet(id, patch) {
    const old = upTasks.get(id) || { id, name: '', total: 0, done: 0, state: 'start', message: '' };
    upTasks.set(id, Object.assign(old, patch));
    renderUps();
  }

  function upDone() {
    renderUps();
  }

  function renderUps() {
    const btn = $('#fileUpBtn');
    const n = upCount();
    if (btn) btn.textContent = n ? `上传情况 (${n})` : '上传情况';

    const body = $('#fileUpsBody');
    const sum = $('#fileUpsSum');
    if (!body) return;
    const list = Array.from(upTasks.values());
    if (sum) {
      sum.textContent = list.length ? (n ? `${n} 个进行中 / 共 ${list.length} 个` : `共 ${list.length} 个`) : '—';
    }
    if (!list.length) {
      body.innerHTML = '<div class="file-ups-empty">还没有上传任务</div>';
      return;
    }
    body.innerHTML = list
      .map((t) => {
        const total = t.total || 0;
        const done = t.done || 0;
        const pct = total > 0 ? Math.min(100, Math.round((done / total) * 100)) : t.state === 'done' ? 100 : 0;
        const cls = t.state === 'done' ? ' done' : t.state === 'error' ? ' err' : '';
        const fmt = window.fmtBytes || ((b) => b + ' B');
        let sub;
        if (t.state === 'error') sub = '失败：' + (t.message || '未知错误');
        else if (t.state === 'done') sub = `${fmt(total || done)} · 已完成`;
        else sub = `${fmt(done)} / ${fmt(total)} · 上传中`;
        return (
          `<div class="up-row${cls}">` +
          `<div class="up-top"><span class="up-name" title="${window.esc(t.name)}">${window.esc(t.name)}</span>` +
          `<span class="up-pct">${t.state === 'error' ? '失败' : pct + '%'}</span></div>` +
          `<div class="up-bar"><i style="width:${t.state === 'error' ? 100 : pct}%"></i></div>` +
          `<div class="up-sub">${window.esc(sub)}</div>` +
          `</div>`
        );
      })
      .join('');
  }

  function pageVisible() {
    const p = $('#filePage');
    return !!p && !p.hidden;
  }

  // 窗口级别接管了原生拖放：路径由 Go 侧从 CF_HDROP 读出来推给页面，
  // 文件夹也能带进来（页面里 items 拿不到 FileSystemEntry，只能靠这条路）
  window.nativeDrag = (on) => {
    if (!pageVisible()) return;
    const mask = $('#fileDrop');
    if (mask) mask.hidden = !on;
    const tip = $('#fileDropPath');
    if (on && tip) tip.textContent = cwd || '/';
  };

  window.nativeDrop = async (paths) => {
    if (!pageVisible()) return;
    const mask = $('#fileDrop');
    if (mask) mask.hidden = true;
    if (!Array.isArray(paths) || !paths.length) return;
    say(`正在上传 ${paths.length} 项…`);
    const r = await ask('uploadpaths', { path: cwd, paths });
    if (!r) return;
    if (r.message) toastMsg(r.message, r.ok ? '' : 'err');
    nav(cwd);
  };

  function bindDrop() {
    const mask = $('#fileDrop');
    let depth = 0;
    const showMask = (on) => {
      if (mask) mask.hidden = !on;
      const tip = $('#fileDropPath');
      if (tip && on) tip.textContent = cwd || '/';
    };
    // 绑在 document 上：拖到列表、空白、遮罩任何位置都算，页面不可见时直接忽略
    document.addEventListener('dragenter', (ev) => {
      if (!pageVisible() || !ev.dataTransfer) return;
      ev.preventDefault();
      depth += 1;
      showMask(true);
    });
    document.addEventListener('dragover', (ev) => {
      if (!pageVisible() || !ev.dataTransfer) return;
      ev.preventDefault();
      ev.dataTransfer.dropEffect = 'copy';
    });
    document.addEventListener('dragleave', () => {
      depth = Math.max(0, depth - 1);
      if (!depth) showMask(false);
    });
    document.addEventListener('drop', (ev) => {
      depth = 0;
      showMask(false);
      ev.preventDefault();
      ev.stopPropagation();
      let dt = null;
      try {
        dt = ev.dataTransfer;
      } catch (e) {
        dt = null;
      }
      let nItems = -1;
      let nFiles = -1;
      try {
        nItems = dt && dt.items ? dt.items.length : -1;
        nFiles = dt && dt.files ? dt.files.length : -1;
      } catch (e) {
        /* 读不了就当没有 */
      }
      say(`拖入：items=${nItems} files=${nFiles}`);
      if (!pageVisible()) {
        say('拖入：文件管理页不可见，已忽略');
        return;
      }
      if (!dt) return;
      const roots = [];
      const plain = [];
      // 兜底用：走不了 entry（有些 WebView2 上 webkitGetAsEntry 拿到的 entry 不回调）时
      // 直接拿 DataTransfer.files 上传，单文件至少能传上去
      const dtFiles = Array.from(dt.files || []);
      const items = dt.items ? Array.from(dt.items) : [];
      for (const it of items) {
        if (it.kind !== 'file') continue;
        const entry = it.webkitGetAsEntry ? it.webkitGetAsEntry() : null;
        if (entry) roots.push(entry);
        else {
          const f = it.getAsFile();
          if (f) plain.push({ file: f, rel: f.name });
        }
      }
      if (!roots.length && !plain.length) {
        dtFiles.forEach((f) => plain.push({ file: f, rel: f.name }));
      }
      say(`拖入：${roots.length} 项（含文件夹）· ${plain.length} 个单文件`);
      if (!roots.length && !plain.length) return;
      dropUpload(roots, plain, dtFiles);
    });
  }

  // 把拖进来的 entry 树摊平成文件列表 + 需要新建的目录（父目录排在前面）
  // prefix 是「父目录路径，以 / 结尾」，entry 自己的名字由 rel 拼出来，不能重复拼
  function collectEntry(entry, prefix, out, dirs) {
    return new Promise((resolve) => {
      const rel = prefix + entry.name;
      if (entry.isFile) {
        // entry.file 在某些环境里回调永远不来，超时就当这一个文件没拿到
        let settled = false;
        const finish = () => {
          if (settled) return;
          settled = true;
          resolve();
        };
        const timer = setTimeout(finish, 4000);
        entry.file(
          (f) => {
            clearTimeout(timer);
            out.push({ file: f, rel: prefix + f.name });
            finish();
          },
          () => {
            clearTimeout(timer);
            finish();
          }
        );
        return;
      }
      if (!entry.isDirectory) return resolve();
      dirs.push(rel);
      const reader = entry.createReader();
      const step = () => {
        reader.readEntries((batch) => {
          if (!batch.length) return resolve();
          (async () => {
            for (const en of batch) await collectEntry(en, rel + '/', out, dirs);
            step();
          })();
        }, () => resolve());
      };
      step();
    });
  }

  async function dropUpload(roots, plain, dtFiles) {
    const out = [];
    const dirs = [];
    // 文件夹只在这里进一次：目录名由 collectEntry 自己按 rel 推，避免出现 dropdir/dropdir
    for (const r of roots) await collectEntry(r, '', out, dirs);
    let files = plain.concat(out);
    // entry 一个文件都没拿到时退回 DataTransfer.files（至少单文件能传）
    if (!files.length && dtFiles && dtFiles.length) {
      files = dtFiles.map((f) => ({ file: f, rel: f.webkitRelativePath || f.name }));
    }
    if (!files.length) return toastMsg('没有可上传的文件', 'err');
    for (const d of dirs) {
      const r = await ask('mkdir', { path: joinPath(cwd, d) });
      if (r && r.ok === false && !/exist/i.test(r.message || '')) toastMsg(r.message, 'err');
    }
    // 先把整批任务登记到「上传情况」，再一个个传，进度实时刷
    const base = osTaskPrefix();
    files.forEach((f, i) => {
      upSet(`${base}-${i}`, { name: f.rel, total: f.file.size, done: 0, state: 'start', message: '' });
    });
    if (files.length) upsShow(true);
    let ok = 0;
    let bad = 0;
    for (let i = 0; i < files.length; i++) {
      const id = `${base}-${i}`;
      say(`正在上传 ${i + 1}/${files.length}：${files[i].rel}`);
      const done = await uploadOne(files[i].file, joinPath(cwd, files[i].rel), (d) => {
        upSet(id, { done: d, state: 'progress' });
      });
      if (done) {
        ok += 1;
        upSet(id, { done: files[i].file.size, state: 'done' });
      } else {
        bad += 1;
        upSet(id, { state: 'error', message: '上传中断' });
      }
    }
    toastMsg(bad ? `上传结束：成功 ${ok}，失败 ${bad}` : `已上传 ${ok} 个文件`, bad ? 'err' : '');
    say(`已上传 ${ok} 个文件` + (bad ? `，失败 ${bad}` : ''));
    upDone();
    nav(cwd);
  }

  // 前端分块上传的任务号前缀（后端流式上传用 req-i，这里用 d<seq>，不会撞）
  let dropSeq = 0;
  function osTaskPrefix() {
    dropSeq += 1;
    return 'd' + dropSeq;
  }

  async function uploadOne(file, remote, onProgress) {
    const total = file.size;
    if (total === 0) {
      const r = await ask('uploaddata', { path: remote, data: '', append: false });
      return !!(r && r.ok);
    }
    let off = 0;
    let first = true;
    while (off < total) {
      const end = Math.min(total, off + UP_CHUNK);
      const buf = await file.slice(off, end).arrayBuffer();
      const r = await ask('uploaddata', {
        path: remote,
        data: b64encodeBytes(new Uint8Array(buf)),
        append: !first,
      });
      if (!r || !r.ok) {
        toastMsg(`${file.name} 上传失败：` + ((r && r.message) || '未知错误'), 'err');
        return false;
      }
      first = false;
      off = end;
      if (onProgress) onProgress(off);
      say(`正在上传 ${file.name}：${Math.round((off / total) * 100)}%`);
    }
    return true;
  }

  /* ------------------------------ 交互绑定 ------------------------------ */

  // 资源管理器式框选：左键按住拖出选框，碰到的项目实时选中。
  // 不重绘整个列表，只改选中 class，文件多的时候也不会拖一下闪一下。
  function bindMarquee(box) {
    const page = $('#filePage');
    let drag = null;
    let rect = null;
    let raf = 0;
    let mx = 0;
    let my = 0;

    const update = () => {
      raf = 0;
      if (!drag || !drag.active) return;
      const x1 = Math.min(drag.x, mx);
      const x2 = Math.max(drag.x, mx);
      const y1 = Math.min(drag.y, my);
      const y2 = Math.max(drag.y, my);
      Object.assign(rect.style, {
        left: x1 + 'px', top: y1 + 'px', width: x2 - x1 + 'px', height: y2 - y1 + 'px',
      });
      const next = new Set(drag.additive ? drag.base : []);
      let last = -1;
      box.querySelectorAll('.file-row').forEach((row) => {
        const i = Number(row.dataset.i);
        const item = view[i];
        if (!item) return;
        const r = row.getBoundingClientRect();
        const hit = r.right >= x1 && r.left <= x2 && r.bottom >= y1 && r.top <= y2;
        if (hit) {
          next.add(item.path);
          last = i;
        }
        row.classList.toggle('sel', next.has(item.path));
      });
      sel = next;
      anchor = last;
      paintHead();
    };

    const stop = (cancelled) => {
      if (!drag) return;
      if (raf) cancelAnimationFrame(raf);
      raf = 0;
      const wasActive = drag.active;
      if (wasActive && !cancelled) update();
      if (rect) rect.hidden = true;
      box.classList.remove('marqueeing');
      drag = null;
      if (wasActive) {
        // mouseup 后紧跟的 click 也归这次框选，不能再去执行单击/双击逻辑
        marqueeClick = true;
        setTimeout(() => { marqueeClick = false; }, 0);
      }
    };

    box.addEventListener('mousedown', (ev) => {
      if (ev.button !== 0 || !pageVisible()) return;
      mx = ev.clientX;
      my = ev.clientY;
      drag = {
        x: mx, y: my, active: false,
        additive: ev.ctrlKey || ev.metaKey,
        base: new Set(sel),
      };
    });

    window.addEventListener('mousemove', (ev) => {
      if (!drag) return;
      mx = ev.clientX;
      my = ev.clientY;
      if (!drag.active) {
        if (Math.abs(mx - drag.x) < 6 && Math.abs(my - drag.y) < 6) return;
        drag.active = true;
        hideMenu();
        if (!rect) {
          rect = document.createElement('div');
          rect.className = 'file-marquee';
          rect.hidden = true;
          page.appendChild(rect);
        }
        rect.hidden = false;
        box.classList.add('marqueeing');
      }
      ev.preventDefault();
      if (!raf) raf = requestAnimationFrame(update);
    }, { passive: false });

    window.addEventListener('mouseup', (ev) => {
      if (!drag) return;
      if (drag.active) ev.preventDefault();
      stop(false);
    });
    window.addEventListener('blur', () => stop(true));
    document.addEventListener('keydown', (ev) => {
      if (ev.key === 'Escape' && drag && drag.active) {
        sel = new Set(drag.base);
        box.querySelectorAll('.file-row').forEach((row) => {
          const item = view[Number(row.dataset.i)];
          row.classList.toggle('sel', !!item && sel.has(item.path));
        });
        paintHead();
        stop(true);
      }
    });
  }

  function bindRows() {
    const box = $('#fileList');
    if (!box || box.dataset.bound === '1') return;
    box.dataset.bound = '1';
    bindMarquee(box);

    box.addEventListener('click', (ev) => {
      if (marqueeClick) {
        marqueeClick = false;
        ev.preventDefault();
        ev.stopPropagation();
        return;
      }
      const row = ev.target.closest('.file-row');
      if (!row) {
        sel = new Set();
        anchor = -1;
        paint();
        return;
      }
      const i = Number(row.dataset.i);
      const e = view[i];
      if (!e) return;
      if (ev.shiftKey && anchor >= 0) {
        const [a, b] = anchor < i ? [anchor, i] : [i, anchor];
        sel = new Set();
        for (let k = a; k <= b; k++) sel.add(view[k].path);
      } else if (ev.ctrlKey || ev.metaKey) {
        if (sel.has(e.path)) sel.delete(e.path);
        else sel.add(e.path);
        anchor = i;
        lastClick = { path: '', t: 0 }; // Ctrl 点选不算双击
      } else {
        sel = new Set([e.path]);
        anchor = i;
        // WebView2 里 dblclick 事件经常不触发，自己按「同一行 450ms 内点两下」判双击
        const now = Date.now();
        if (lastClick.path === e.path && now - lastClick.t < 450) {
          lastClick = { path: '', t: 0 };
          paint();
          openEntry(e);
          return;
        }
        lastClick = { path: e.path, t: now };
      }
      paint();
    });

    box.addEventListener('dblclick', (ev) => {
      const row = ev.target.closest('.file-row');
      if (!row) return;
      const e = view[Number(row.dataset.i)];
      if (e) {
        lastClick = { path: '', t: 0 };
        openEntry(e);
      }
    });

    box.addEventListener('contextmenu', (ev) => {
      ev.preventDefault();
      ev.stopPropagation(); // 文件区用自己的菜单，不再冒泡触发通用复制菜单
      const row = ev.target.closest('.file-row');
      hideMenu();
      if (row) {
        const e = view[Number(row.dataset.i)];
        if (e && !sel.has(e.path)) {
          sel = new Set([e.path]);
          anchor = Number(row.dataset.i);
          paint();
        }
        showMenu(ev.clientX, ev.clientY, e || null);
      } else {
        showMenu(ev.clientX, ev.clientY, null);
      }
    });
  }

  function bindTools() {
    $('#fileUp').addEventListener('click', () => nav(parent || '/'));
    $('#fileHome').addEventListener('click', () => nav('/'));
    $('#fileGo').addEventListener('click', () => nav($('#filePath').value.trim()));
    $('#filePath').addEventListener('keydown', (e) => {
      if (e.key === 'Enter') nav($('#filePath').value.trim());
    });
    $('#fileRefresh').addEventListener('click', () => nav(cwd));
    $('#fileUpload').addEventListener('click', upload);
    $('#fileNewDir').addEventListener('click', mkdir);
    $('#fileNewFile').addEventListener('click', newfile);
    $('#fileDownload').addEventListener('click', () => downloadOne());
    $('#fileCopy').addEventListener('click', () => copySel(false));
    $('#fileCut').addEventListener('click', () => copySel(true));
    $('#filePaste').addEventListener('click', pasteHere);
    $('#fileChmod').addEventListener('click', chmodSel);
    $('#fileZip').addEventListener('click', compressSel);
    $('#fileUnzip').addEventListener('click', () => extractSel());
    $('#fileDelete').addEventListener('click', () => removeSel());
    const viewBtn = $('#fileView');
    if (viewBtn) viewBtn.addEventListener('click', () => setViewMode(viewMode === 'grid' ? 'list' : 'grid'));

    // 上传情况：点按钮开合面板；关掉只隐藏，「上传」还在后台继续
    const upBtn = $('#fileUpBtn');
    if (upBtn) {
      upBtn.addEventListener('click', () => {
        const p = upsPanel();
        if (p) upsOpen(p.hidden);
      });
    }
    const upsClose = $('#fileUpsClose');
    if (upsClose) upsClose.addEventListener('click', () => upsShow(false));
    const upsClear = $('#fileUpsClear');
    if (upsClear) {
      upsClear.addEventListener('click', () => {
        // 只清已经结束的，进行中的留着
        Array.from(upTasks.keys()).forEach((id) => {
          const t = upTasks.get(id);
          if (t && t.state !== 'start' && t.state !== 'progress') upTasks.delete(id);
        });
        renderUps();
      });
    }
    renderUps();

    bindDrop();
    document.querySelectorAll('.file-row-head .sort').forEach((el) => {
      el.addEventListener('click', () => {
        const k = el.dataset.sort;
        if (sortKey === k) sortDir = -sortDir;
        else {
          sortKey = k;
          sortDir = 1;
        }
        paint();
      });
    });

    document.addEventListener('click', (ev) => {
      if (!ev.target.closest('#fileMenu')) hideMenu();
    });
    window.addEventListener('blur', hideMenu);

    document.addEventListener('keydown', (e) => {
      if (e.key === 'Escape') {
        if (!$('#fileMenu').hidden) {
          hideMenu();
          return;
        }
        if (document.getElementById('fileModalInput')) return;
        sel = new Set();
        paint();
        return;
      }
      const inInput = e.target && (e.target.tagName === 'INPUT' || e.target.tagName === 'TEXTAREA');
      if (inInput) return;
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'a') {
        e.preventDefault();
        sel = new Set(view.map((x) => x.path));
        paint();
      } else if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'c') {
        if (sel.size) {
          e.preventDefault();
          copySel(false);
        }
      } else if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'x') {
        if (sel.size) {
          e.preventDefault();
          copySel(true);
        }
      } else if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'v') {
        if (clip) {
          e.preventDefault();
          pasteHere();
        }
      } else if (e.key === 'Delete') {
        if (sel.size) {
          e.preventDefault();
          removeSel();
        }
      } else if (e.key === 'F2') {
        if (sel.size === 1) {
          e.preventDefault();
          renameOne();
        }
      } else if (e.key === 'Backspace') {
        e.preventDefault();
        nav(parent || home);
      } else if (e.key === 'Enter') {
        const one = selEntries()[0];
        if (sel.size === 1 && one) {
          e.preventDefault();
          openEntry(one);
        }
      }
    });
  }

  function askName(title, value, hint) {
    const promise = window.askConfirm({
      title,
      html: `<p class="modal-hint">${hint || ''}</p><input class="modal-input" id="fileModalInput" spellcheck="false" />`,
      okText: '确定',
    });
    const el = document.getElementById('fileModalInput');
    if (el) {
      el.value = value || '';
      setTimeout(() => {
        el.focus();
        el.select();
        el.addEventListener('keydown', (e) => {
          if (e.key === 'Enter') {
            e.preventDefault();
            const ok = document.getElementById('modalOk');
            if (ok) ok.click();
          }
        });
      }, 30);
    }
    return promise.then((ok) => {
      const input = document.getElementById('fileModalInput');
      return ok ? (input ? input.value : '') : '';
    });
  }

  function bindEditorTools() {
    $('#fileEditSave').addEventListener('click', saveEditor);
    $('#fileEditClose').addEventListener('click', () => {
      if (editing && editing.dirty) {
        window.askConfirm({ title: '放弃修改', html: '<p class="modal-hint">有未保存的改动，确定关闭吗？</p>', okText: '关闭' }).then((ok) => {
          if (ok) closeEditor();
        });
        return;
      }
      closeEditor();
    });
    $('#fileEditArea').addEventListener('input', () => {
      if (editing) editing.dirty = true;
    });
    // 编辑器区域右键：在 CodeMirror 里出代码编辑菜单，不冒泡到通用页面菜单
    $('#fileEdit').addEventListener('contextmenu', (ev) => {
      if (ev.target.closest('input, .CodeMirror-dialog')) return;
      if (!ev.target.closest('.CodeMirror')) return;
      ev.preventDefault();
      ev.stopPropagation();
      showCMMenu(ev.clientX, ev.clientY);
    });
    document.addEventListener('keydown', (e) => {
      if (e.key === 'Escape' && cmMenuEl) {
        e.preventDefault();
        closeCMMenu();
        return;
      }
      if (!editing) return;
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
        e.preventDefault();
        saveEditor();
      } else if (e.key === 'Escape') {
        if (document.querySelector('.CodeMirror-dialog')) return; // 查找/替换框开着时 Esc 只关查找框
        e.preventDefault();
        $('#fileEditClose').click();
      }
    });
    // 主窗口切换亮 / 暗色时，打开的代码编辑器同步换主题
    if (window.api && window.api.theme && window.api.theme.onChange) {
      window.api.theme.onChange((mode) => {
        if (cmEditor) cmEditor.setOption('theme', mode === 'light' ? 'eclipse' : 'monokai');
      });
    }
  }

  let booted = false;
  let transportInit = false;

  function initTransport() {
    if (transportInit) return;
    transportInit = true;
    api().onChange((msg) => {
      // 回包是广播给所有窗口的：按 client（同窗口）+ sid（会话）双重认领
      if (msg.client && msg.client !== clientId) return;
      if (msg.sid && sid && msg.sid !== sid) return;
      // 后端流式上传（选文件上传）的进度事件，没有对应的 Promise
      if (msg.type === 'up') {
        upSet(msg.id, {
          name: msg.name || '',
          total: msg.total || 0,
          done: msg.done || 0,
          state: msg.state || 'progress',
          message: msg.message || '',
        });
        return;
      }
      const done = pending.get(msg.req);
      if (!done) return;
      done(msg);
    });
  }

  window.FileUI = {
    boot(panelSid) {
      sid = panelSid || '';
      if (booted) {
        nav(cwd);
        return;
      }
      booted = true;
      initTransport();
      bindTools();
      bindRows();
      $('#fileSub').textContent = 'SFTP · 读取中…';
      nav('/');
    },
    bootEditor(panelSid, filePath) {
      sid = panelSid || '';
      document.title = '编辑器';
      initTransport();
      bindEditorTools();
      loadEditorFile(filePath);
    },
  };
})();
