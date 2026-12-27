'use strict';
/* ------------------------------------------------------------------
 * host.js —— Go + WebView2 版的宿主桥接层
 * 把 Go 侧 Bind 出来的 window.hostCall（原始函数）包装成与 Electron
 * preload 完全一致的 window.api，前端 app.js 不需要任何改动。
 * 注意：内部函数名不能叫 hostCall，否则会覆盖掉 Go 绑定的同名函数。
 * ------------------------------------------------------------------ */

let seq = 0;
const listeners = { data: [], mon: [], closed: [], theme: [], hosts: [], geo: [], files: [] };
/* 异步桥调用：Go 侧跑远端命令这类活儿时不会堵住窗口线程，
   先回 {__pending:true}，干完再用 {type:'reply', n} 把结果推回来 */
const waiters = new Map();

function call(method, ...args) {
  seq += 1;
  const n = seq;
  return window.hostCall(JSON.stringify({ m: method, a: args, n })).then((raw) => {
    const res = parseCallResult(raw);
    if (res && res.__pending) {
      return new Promise((resolve) => {
        const timer = setTimeout(() => {
          if (!waiters.has(n)) return;
          waiters.delete(n);
          resolve({ ok: false, message: '请求超时（服务器没回应）' });
        }, 180000);
        waiters.set(n, (data) => {
          clearTimeout(timer);
          waiters.delete(n);
          resolve(data);
        });
      });
    }
    return res;
  });
}

function parseCallResult(raw) {
  if (typeof raw !== 'string') return raw;
  try {
    return JSON.parse(raw);
  } catch (e) {
    return raw;
  }
}

function log(text) {
  try {
    window.hostCall(JSON.stringify({ m: 'log', a: [String(text)] }));
  } catch (e) {}
}

window.addEventListener('error', (e) => log('JS error: ' + (e.message || e)));
window.addEventListener('unhandledrejection', (e) =>
  log('JS reject: ' + ((e.reason && (e.reason.stack || e.reason.message)) || e.reason))
);

/* Go 侧用 w.Eval("__hostEmit(...)") 把事件推回来 */
window.__hostEmit = function (msg) {
  try {
    if (msg.type === 'reply') {
      const w = waiters.get(msg.n);
      if (w) w(msg.data);
      return;
    }
    if (msg.type === 'ssh:data') {
      const bin = atob(msg.data);
      const buf = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) buf[i] = bin.charCodeAt(i);
      listeners.data.forEach((fn) => fn(buf, msg.sid));
      return;
    }
    if (msg.type === 'theme') {
      listeners.theme.forEach((fn) => fn(msg.mode === 'light' ? 'light' : 'dark'));
      return;
    }
    if (msg.type === 'hosts') {
      listeners.hosts.forEach((fn) => fn(msg.hosts || []));
      return;
    }
    if (msg.type === 'geo') {
      listeners.geo.forEach((fn) => fn(msg.geo || {}));
      return;
    }
    if (msg.type === 'files') {
      listeners.files.forEach((fn) => fn(msg));
      return;
    }
    if (msg.type === 'mon:event') {
      const ev = msg.event || {};
      if (ev.type === 'state' && ev.state === 'closed') {
        listeners.closed.forEach((fn) => fn(ev.message || '连接已断开'));
      }
      listeners.mon.forEach((fn) => fn(ev));
      return;
    }
  } catch (e) {
    log('emit failed: ' + e);
  }
};

/* 终端按键文本 -> base64（按 UTF-8 字节传，避免多字节字符跨包被截断） */
function toBase64(str) {
  const bytes = new TextEncoder().encode(str);
  let bin = '';
  const CHUNK = 0x8000;
  for (let i = 0; i < bytes.length; i += CHUNK) {
    bin += String.fromCharCode.apply(null, bytes.subarray(i, i + CHUNK));
  }
  return btoa(bin);
}

window.api = {
  hosts: {
    list: () => call('hosts.list'),
    save: (host) => call('hosts.save', host),
    remove: (id) => call('hosts.delete', id),
    pickKey: () => call('hosts.pickKey'),
    checkKey: (args) => call('hosts.checkKey', args),
    onChange: (fn) => listeners.hosts.push(fn),
  },
  ssh: {
    connect: (id, cols, rows) => call('ssh.connect', { id, cols, rows }),
    disconnect: (sid) => call('ssh.disconnect', sid || ''),
    send: (sid, data) => call('ssh.send', { sid, data: toBase64(data) }),
    resize: (sid, cols, rows) => call('ssh.resize', { sid, cols, rows }),
    onData: (fn) => listeners.data.push(fn),
    onClosed: (fn) => listeners.closed.push(fn),
  },
  monitor: {
    onEvent: (fn) => listeners.mon.push(fn),
  },
  sessions: {
    list: () => call('sessions.list'),
  },
  panel: {
    open: (kind, sid, sort, extra) => call('panel.open', { kind, sid, sort: sort || '', extra: extra || '' }),
    close: (kind) => call('panel.close', kind),
    closeSelf: () => call('panel.closeSelf'),
    snapshot: (sid) => call('panel.snapshot', sid),
  },
  geo: {
    batch: (ips) => call('geo.batch', ips),
    onChange: (fn) => listeners.geo.push(fn),
  },
  files: {
    home: (a) => call('files.home', a),
    list: (a) => call('files.list', a),
    mkdir: (a) => call('files.mkdir', a),
    newfile: (a) => call('files.newfile', a),
    remove: (a) => call('files.remove', a),
    rename: (a) => call('files.rename', a),
    paste: (a) => call('files.paste', a),
    chmod: (a) => call('files.chmod', a),
    compress: (a) => call('files.compress', a),
    extract: (a) => call('files.extract', a),
    upload: (a) => call('files.upload', a),
    uploadpaths: (a) => call('files.uploadpaths', a),
    download: (a) => call('files.download', a),
    read: (a) => call('files.read', a),
    write: (a) => call('files.write', a),
    uploaddata: (a) => call('files.uploaddata', a),
    onChange: (fn) => listeners.files.push(fn),
  },
  kill: (sid, pid, signal) => call('proc.kill', { sid, pid, signal }),
  sys: {
    detail: (sid) => call('sys.detail', sid || ''),
  },
  route: {
    trace: (sid) => call('route.trace', sid || ''),
  },
  clip: {
    read: () => call('clip.read'),
    write: (text) => call('clip.write', text),
  },
  theme: {
    get: () => call('win.theme', ''),
    set: (mode) => call('win.theme', mode),
    onChange: (fn) => listeners.theme.push(fn),
  },
  settings: {
    get: () => call('settings.get'),
    pickKeyDir: () => call('settings.pickKeyDir'),
    setKeyDir: (dir) => call('settings.setKeyDir', dir || ''),
    openKeyDir: () => call('settings.openKeyDir'),
  },
  openExternal: (url) => call('shell.open', url),
  appInfo: () => call('app.info'),
};
