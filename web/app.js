'use strict';
/* PiMon front-end. No framework: each page renders its skeleton once and then
   patches only the cells whose content changed when stream data arrives. */

// ---------- helpers ----------
const $ = (s, el = document) => el.querySelector(s);
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const ic = (id, cls = 'i') => `<svg class="${cls}"><use href="#${id}"/></svg>`;
const logo = (id, color) => `<svg class="logo"${color ? ` style="color:${color}"` : ''}><use href="#l-${id}"/></svg>`;
const LOGO = {
  docker: () => logo('docker', '#2496ed'),
  systemd: () => logo('systemd'),
  tailscale: () => logo('tailscale'),
  pi: () => logo('raspberrypi', '#c51a4a'),
};

function fmtBytes(b, d) {
  if (b == null || isNaN(b)) return '—';
  const u = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
  let i = 0;
  while (Math.abs(b) >= 1024 && i < u.length - 1) { b /= 1024; i++; }
  return b.toFixed(d ?? (i === 0 || b >= 100 ? 0 : 1)) + ' ' + u[i];
}
const fmtRate = b => fmtBytes(b) + '/s';
const pct = (a, b) => (b > 0 ? (a / b) * 100 : 0);
const fmtPct = v => (v == null ? '—' : (v < 10 && v > 0 ? v.toFixed(1) : Math.round(v)) + '%');
const nu = s => { const i = s.lastIndexOf(' '); return i < 0 ? esc(s) : `${esc(s.slice(0, i))}<small>${esc(s.slice(i + 1))}</small>`; };
function fmtDur(s) {
  s = Math.max(0, Math.floor(s));
  const d = Math.floor(s / 86400), h = Math.floor((s % 86400) / 3600), m = Math.floor((s % 3600) / 60);
  if (d) return `${d}d ${h}h`;
  if (h) return `${h}h ${m}m`;
  if (m) return `${m}m`;
  return `${s}s`;
}
const fmtAgo = t => (t ? fmtDur(Date.now() / 1000 - t) + ' ago' : '—');
const fmtTemp = t => (t == null ? '—' : t.toFixed(1) + ' °C');
const tempCls = t => (t == null ? '' : t >= 80 ? 'bad' : t >= 70 ? 'warn' : '');
const barCls = p => (p >= 90 ? 'bad' : p >= 75 ? 'warn' : '');
const unitName = u => u.replace(/\.service$/, '');

// Update helpers: only touch the DOM when content actually changes.
function setText(el, v) { if (el && el._v !== v) { el._v = v; el.textContent = v; } }
function setHTML(el, v) { if (el && el._v !== v) { el._v = v; el.innerHTML = v; } }
function setBar(el, p) { if (!el) return; const w = Math.max(0, Math.min(100, p)).toFixed(1) + '%'; if (el.style.width !== w) el.style.width = w; const c = barCls(p); if (el.className !== c) el.className = c; }

// Keyed list reconciliation. cells(item) -> [[html, className], ...]
function keyed(parent, items, key, cells, tag = 'tr', rowCls) {
  const map = parent._map || (parent._map = new Map());
  const seen = new Set();
  let prev = null;
  for (const it of items) {
    const k = key(it);
    seen.add(k);
    let el = map.get(k);
    if (!el) { el = document.createElement(tag); el.dataset.k = k; map.set(k, el); }
    if (rowCls) { const c = rowCls(it); if (el.className !== c) el.className = c; }
    const cs = cells(it), sub = tag === 'tr' ? 'td' : 'div';
    cs.forEach(([html, cls], i) => {
      let c = el.children[i];
      if (!c) c = el.appendChild(document.createElement(sub));
      if (cls != null && c.className !== cls) c.className = cls;
      if (c._v !== html) { c._v = html; c.innerHTML = html; }
    });
    const next = prev ? prev.nextSibling : parent.firstChild;
    if (next !== el) parent.insertBefore(el, next);
    prev = el;
  }
  for (const [k, el] of map) if (!seen.has(k)) { el.remove(); map.delete(k); }
}

// Self-fitting tables. A <th data-drop="n"> marks its column as optional; while a
// table is wider than its card, optional columns are hidden one at a time, lowest
// n first. It is measured, not guessed from breakpoints, so it adapts to any window
// width and to the content itself (long names, big numbers). A column comes back
// only once there is clear room for it, so live updates don't make it flicker. If
// a table is still too wide with every optional column hidden, the grey second
// lines under names (.sub) are cut shorter, and as a last resort its .tscroll box
// scrolls sideways; it never spills out of the card.
const fitBoxes = new WeakSet();
const fitRO = new ResizeObserver(es => { if (es.some(e => e.target._fitW !== (e.target._fitW = Math.round(e.contentRect.width)))) fitSoon(); });
let fitRaf = 0;
function fitSoon() { if (!fitRaf) fitRaf = requestAnimationFrame(() => { fitRaf = 0; new Set([...document.querySelectorAll('thead th[data-drop]')].map(th => th.closest('table'))).forEach(fitTable); }); }
function fitTable(t) {
  const box = t.closest('.card') || t.parentElement;
  if (!fitBoxes.has(box)) { fitBoxes.add(box); fitRO.observe(box); }
  const cs = getComputedStyle(box), br = box.getBoundingClientRect();
  if (!br.width) return; // not on screen
  const right = br.right - parseFloat(cs.paddingRight) - parseFloat(cs.borderRightWidth);
  const cols = [...t.tHead.rows[0].cells].map((th, i) => [i + 1, +th.dataset.drop || 0]).filter(c => c[1]).sort((a, b) => a[1] - b[1]).map(c => c[0]);
  const show = k => cols.forEach((c, i) => t.classList.toggle('hc' + c, i < k));
  const was = t._fitK || 0;
  t.style.removeProperty('--subw');
  let k = 0;
  for (; k < cols.length; k++) {
    show(k);
    if (t.getBoundingClientRect().right <= right - (k < was ? 24 : 0) + 0.5) break;
  }
  show(k);
  t._fitK = k;
  const over = t.getBoundingClientRect().right - right;
  const subs = over > 0.5 ? [...t.querySelectorAll('.nm .sub')] : [];
  if (subs.length) t.style.setProperty('--subw', Math.max(72, Math.max(...subs.map(x => x.offsetWidth)) - Math.ceil(over)) + 'px');
}
new MutationObserver(fitSoon).observe(document.documentElement, { childList: true, subtree: true, characterData: true });

async function api(method, url, body) {
  const r = await fetch(url, { method, headers: { 'Content-Type': 'application/json', 'X-PiMon': '1' }, body: body && JSON.stringify(body) });
  const j = await r.json().catch(() => ({}));
  if (!r.ok) { const e = new Error(j.error || r.statusText); e.status = r.status; throw e; }
  return j;
}

function toast(msg, bad, action) {
  const el = document.createElement('div');
  el.className = 'toast' + (bad ? ' bad' : '');
  el.innerHTML = `<span class="dot ${bad ? 'bad' : 'ok'}"></span><span>${esc(msg)}</span>`;
  if (action) {
    const b = document.createElement('button');
    b.className = 'btn primary'; b.textContent = action.label;
    b.onclick = () => { el.remove(); action.fn(); };
    el.appendChild(b);
  }
  $('#toasts').appendChild(el);
  setTimeout(() => el.remove(), action ? 15000 : bad ? 6000 : 3000);
}

// ---------- state ----------
const WIN = 180000; // chart window: 3 minutes
const HMAX = 400;
const S = {
  me: null,
  theme: { bg: '#0e0f11', accent: '#4c8dff' },
  data: {},
  hist: { t: [], cpu: [], mem: [], rx: [], tx: [], rd: [], wr: [], temp: [] },
};
const HK = ['t', 'cpu', 'mem', 'rx', 'tx', 'rd', 'wr', 'temp'];

function pushHist(s) {
  const H = S.hist, n = H.t.length;
  if (n && H.t[n - 1] >= s.t) return;
  let rd = 0, wr = 0;
  for (const d of s.disks || []) { rd += d.read; wr += d.write; }
  const row = [s.t, s.cpu.usage, pct(s.mem.used, s.mem.total), s.net.rx, s.net.tx, rd, wr, s.cpu.temp ?? 0];
  HK.forEach((k, i) => H[k].push(row[i]));
  let drop = 0;
  while (drop < H.t.length - 2 && (H.t[drop] < s.t - WIN - 5000 || H.t.length - drop > HMAX)) drop++;
  if (drop) HK.forEach(k => H[k].splice(0, drop));
}

// ---------- colors / charts ----------
function hexRGB(h) { const n = parseInt(h.slice(1), 16); return [(n >> 16) & 255, (n >> 8) & 255, n & 255]; }
function lum(h) { const c = hexRGB(h).map(v => { v /= 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; }); return 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2]; }
function rgba(h, a) { const [r, g, b] = hexRGB(h); return `rgba(${r},${g},${b},${a})`; }
function chartColors() {
  const light = lum(S.theme.bg) > 0.4, fg = light ? '#17191d' : '#e7e8ea';
  return { a: S.theme.accent, b: fg, grid: rgba(fg, 0.07) };
}

const charts = new Set();
class Spark {
  // series: [{k: 'cpu', c: 'a'|'b'}], opts: {max: number | null, floor}
  constructor(canvas, series, opts = {}) {
    this.cv = canvas; this.series = series; this.o = opts;
    charts.add(this);
  }
  draw() {
    const cv = this.cv;
    if (!cv.isConnected) { charts.delete(this); return; }
    const dpr = window.devicePixelRatio || 1, w = cv.clientWidth, h = cv.clientHeight;
    if (!w || !h) return;
    if (cv.width !== Math.round(w * dpr) || cv.height !== Math.round(h * dpr)) { cv.width = Math.round(w * dpr); cv.height = Math.round(h * dpr); }
    const ctx = cv.getContext('2d'), col = chartColors();
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, w, h);
    let max = this.o.max;
    if (max == null) {
      max = this.o.floor || 1;
      for (const s of this.series) for (const v of S.hist[s.k]) if (v > max) max = v;
      max *= 1.15;
    }
    ctx.strokeStyle = col.grid; ctx.lineWidth = 1;
    ctx.beginPath(); ctx.moveTo(0, h - 0.5); ctx.lineTo(w, h - 0.5); ctx.stroke();
    const T = S.hist.t, tl = T[T.length - 1], pad = 2;
    const xAt = i => w - ((tl - T[i]) / WIN) * w;
    for (let si = this.series.length - 1; si >= 0; si--) {
      const s = this.series[si], vals = S.hist[s.k], n = vals.length;
      if (n < 2) continue;
      const color = col[s.c || 'a'];
      let i0 = 0;
      while (i0 < n - 2 && xAt(i0 + 1) < 0) i0++;
      const x0 = xAt(i0);
      const y = v => h - pad - (Math.min(v, max) / max) * (h - pad * 2);
      ctx.beginPath();
      for (let i = i0; i < n; i++) { const x = xAt(i); i > i0 ? ctx.lineTo(x, y(vals[i])) : ctx.moveTo(x, y(vals[i])); }
      ctx.lineWidth = 1.5; ctx.strokeStyle = s.c === 'b' ? rgba(color, 0.55) : color; ctx.lineJoin = 'round';
      ctx.stroke();
      ctx.lineTo(w, h); ctx.lineTo(x0, h); ctx.closePath();
      ctx.fillStyle = rgba(color, s.c === 'b' ? 0.05 : 0.12);
      ctx.fill();
    }
  }
}
let drawQueued = false;
function drawCharts() {
  if (drawQueued) return;
  drawQueued = true;
  requestAnimationFrame(() => { drawQueued = false; for (const c of charts) c.draw(); });
}
window.addEventListener('resize', drawCharts);

// ---------- stream ----------
let es = null, esKey = '', page = null, retry = null;
function connect(topics) {
  const key = topics.join(',');
  if (es && key === esKey && es.readyState !== 2) return;
  if (es) es.close();
  es = null; esKey = key;
  clearTimeout(retry);
  if (!topics.length || document.hidden) return;
  es = new EventSource('/api/stream?t=' + key);
  es.addEventListener('history', e => {
    const rows = JSON.parse(e.data) || [];
    HK.forEach((k, i) => { S.hist[k] = rows.map(r => r[i]).slice(-HMAX); });
    if (S.data.system) pushHist(S.data.system);
    drawCharts();
  });
  for (const t of topics) {
    es.addEventListener(t, e => {
      const d = JSON.parse(e.data);
      if (d && d.error && Object.keys(d).length === 1) { page?.error?.(t, d.error); return; }
      S.data[t] = d;
      if (t === 'system') { pushHist(d); drawCharts(); updateNavHost(d); }
      page?.update?.(t, d);
    });
  }
  es.onerror = async () => {
    if (es && es.readyState === 2) {
      const me = await api('GET', '/api/me').catch(() => null);
      if (me && me.authRequired && !me.authed) { S.me = me; route(); return; }
      retry = setTimeout(() => { esKey = ''; connect(topics); }, 3000);
    }
  };
}
document.addEventListener('visibilitychange', () => {
  if (document.hidden) { if (es) { es.close(); es = null; } }
  else if (page) connect(page.topics || []);
});

// ---------- shell ----------
const NAV = [
  ['/', 'Overview', ic('i-grid', 'i nav-ic')],
  ['/system', 'System', ic('i-cpu', 'i nav-ic')],
  ['/docker', 'Docker', `<svg class="logo nav-ic"><use href="#l-docker"/></svg>`],
  ['/systemd', 'Systemd', `<svg class="logo nav-ic"><use href="#l-systemd"/></svg>`],
  ['/tailscale', 'Tailscale', `<svg class="logo nav-ic"><use href="#l-tailscale"/></svg>`],
  ['/files', 'Files', ic('i-folder', 'i nav-ic')],
];
function shell() {
  const root = $('#root');
  root.innerHTML = `<div class="app">
    <nav class="nav">
      <a class="brand" href="/">${logo('raspberrypi')}<span>PiMon</span></a>
      ${NAV.filter(([p]) => p !== '/files' || S.me?.files !== false).map(([p, n, i]) => `<a href="${p}" data-nav="${p}">${i}<span>${n}</span></a>`).join('')}
      <div class="grow"></div>
      <div class="xfer hidden" id="xfer"></div>
      <a href="/settings" data-nav="/settings">${ic('i-gear', 'i nav-ic')}<span>Settings</span></a>
      <div class="nav-host" id="navhost"></div>
    </nav>
    <main class="main" id="view"></main>
  </div>${S.me?.mock ? '<div class="mockflag">MOCK DATA</div>' : ''}`;
}
function updateNavHost(s) {
  setHTML($('#navhost'), `<b>${esc(s.host.hostname)}</b>up ${fmtDur(s.host.uptime)}<br>${fmtTemp(s.cpu.temp)} · ${fmtPct(s.cpu.usage)} CPU`);
}

document.addEventListener('click', e => {
  const a = e.target.closest('a[href^="/"]');
  if (!a || a.hasAttribute('download') || e.ctrlKey || e.metaKey || e.shiftKey || e.button !== 0) return;
  e.preventDefault();
  if (a.getAttribute('href') !== location.pathname) history.pushState(null, '', a.getAttribute('href'));
  route();
});
window.addEventListener('popstate', route);

const PAGES = {};
function route() {
  if (S.me && S.me.authRequired && !S.me.authed) { if (es) es.close(); es = null; esKey = ''; page = null; return loginPage(); }
  if (!$('#view')) shell();
  const path = location.pathname.replace(/\/+$/, '') || '/';
  const P = PAGES[path] || PAGES['/'];
  document.querySelectorAll('[data-nav]').forEach(a => a.classList.toggle('on', a.dataset.nav === (PAGES[path] ? path : '/')));
  charts.clear();
  closeMenu();
  page?.leave?.();
  const view = $('#view');
  view.innerHTML = '';
  page = P(view) || {};
  for (const t of page.topics || []) if (S.data[t]) page.update?.(t, S.data[t]);
  drawCharts();
  connect(page.topics || []);
  window.scrollTo(0, 0);
}

// ---------- state presentation ----------
function ctrState(c) {
  switch (c.state) {
    case 'running': return c.health === 'unhealthy' ? ['warn', 'Unhealthy'] : ['ok', 'Running'];
    case 'paused': return ['warn', 'Paused'];
    case 'restarting': return ['warn', 'Restarting'];
    case 'dead': return ['bad', 'Dead'];
    case 'created': return ['', 'Created'];
    default: return ['', 'Stopped'];
  }
}
function unitState(u) {
  if (u.active === 'failed') return ['bad', 'Failed'];
  if (u.active === 'active') return u.sub === 'running' ? ['ok', 'Running'] : ['ok', 'Active · ' + u.sub];
  if (u.active === 'activating' || u.active === 'deactivating' || u.active === 'reloading') return ['warn', u.active[0].toUpperCase() + u.active.slice(1)];
  return ['', 'Stopped'];
}
const isUp = u => u.active === 'active' || u.active === 'activating' || u.active === 'reloading';
const badge = ([cls, txt]) => `<span class="badge ${cls}"><span class="dot ${cls}"></span>${esc(txt)}</span>`;
const osLogo = os => {
  const o = (os || '').toLowerCase();
  const id = o === 'macos' || o === 'ios' || o === 'darwin' || o === 'tvos' ? 'apple' : o === 'android' ? 'android' : o === 'windows' ? 'windows' : 'linux';
  return `<span class="os"><svg><use href="#l-${id}"/></svg></span>`;
};
const osName = os => ({ linux: 'Linux', macos: 'macOS', ios: 'iOS', windows: 'Windows', android: 'Android', freebsd: 'FreeBSD', tvos: 'tvOS' }[(os || '').toLowerCase()] || os || '—');
function sortCtr(a, b) { return (b.state === 'running') - (a.state === 'running') || a.name.localeCompare(b.name); }
function sortPeers(a, b) { return b.self - a.self || b.online - a.online || a.name.localeCompare(b.name); }

// ---------- overview ----------
const ROWS = 5;
const more = n => (n > ROWS ? `<span class="r">+${n - ROWS} more</span>` : '');
PAGES['/'] = view => {
  view.innerHTML = `
  <div class="head">
    <div class="hero"><div class="pi">${logo('raspberrypi')}</div>
      <div><h1 id="o-host">—</h1><div class="sub" id="o-hostsub">&nbsp;</div></div></div>
    <div class="chips"><span class="chip">Uptime <b id="o-up">—</b></span><span class="chip">Load <b id="o-load">—</b></span></div>
  </div>
  <div class="grid">
    <a class="card link" href="/system">
      <div class="card-h">${ic('i-cpu')}<h2>System</h2><div class="right"><span id="o-model"></span>${ic('i-chev', 'i chev')}</div></div>
      <div class="ov-sys">
        <div class="stat"><div class="label">CPU</div><div class="v" id="o-cpu">—</div><div class="s" id="o-cpus">&nbsp;</div><canvas class="spark" id="o-cpuc"></canvas></div>
        <div class="stat"><div class="label">Memory</div><div class="v" id="o-mem">—</div><div class="s" id="o-mems">&nbsp;</div><canvas class="spark" id="o-memc"></canvas></div>
        <div class="stat"><div class="label">Network</div><div class="v" id="o-net">—</div><div class="s" id="o-nets">&nbsp;</div><canvas class="spark" id="o-netc"></canvas></div>
        <div class="stat"><div class="label">Disk</div><div class="v" id="o-disk">—</div><div class="s" id="o-disks">&nbsp;</div><canvas class="spark" id="o-diskc"></canvas></div>
      </div>
      <div class="ov-foot" id="o-foot"></div>
    </a>
    <div class="grid g3">
      <a class="card link" href="/docker">
        <div class="card-h">${LOGO.docker()}<h2>Docker</h2><div class="right"><span id="o-dsum"></span>${ic('i-chev', 'i chev')}</div></div>
        <div class="rows" id="o-dock"></div>
        <div class="ov-foot" id="o-dfoot"></div>
      </a>
      <a class="card link" href="/systemd">
        <div class="card-h">${LOGO.systemd()}<h2>Systemd</h2><div class="right"><span id="o-ssum"></span>${ic('i-chev', 'i chev')}</div></div>
        <div class="rows" id="o-sysd"></div>
        <div class="ov-foot" id="o-sfoot"></div>
      </a>
      <a class="card link" href="/tailscale">
        <div class="card-h">${LOGO.tailscale()}<h2>Tailscale</h2><div class="right"><span id="o-tsum"></span>${ic('i-chev', 'i chev')}</div></div>
        <div class="rows" id="o-ts"></div>
        <div class="ov-foot" id="o-tfoot"></div>
      </a>
    </div>
  </div>`;
  new Spark($('#o-cpuc'), [{ k: 'cpu' }], { max: 100 });
  new Spark($('#o-memc'), [{ k: 'mem' }], { max: 100 });
  new Spark($('#o-netc'), [{ k: 'rx' }, { k: 'tx', c: 'b' }], { floor: 64 * 1024 });
  new Spark($('#o-diskc'), [{ k: 'rd' }, { k: 'wr', c: 'b' }], { floor: 256 * 1024 });
  return {
    topics: ['system', 'docker', 'systemd', 'tailscale'],
    update(t, d) {
      if (t === 'system') {
        setText($('#o-host'), d.host.hostname);
        setText($('#o-hostsub'), `${d.host.model} · ${d.host.os} · ${d.host.kernel}`);
        setText($('#o-up'), fmtDur(d.host.uptime));
        setText($('#o-load'), d.host.load.map(v => v.toFixed(2)).join('  '));
        setText($('#o-model'), d.cpu.model);
        setHTML($('#o-cpu'), nu(fmtPct(d.cpu.usage).replace('%', ' %')));
        setText($('#o-cpus'), `${(d.cpu.freq / 1000).toFixed(1)} GHz · ${fmtTemp(d.cpu.temp)}`);
        setHTML($('#o-mem'), nu(fmtPct(pct(d.mem.used, d.mem.total)).replace('%', ' %')));
        setText($('#o-mems'), `${fmtBytes(d.mem.used)} of ${fmtBytes(d.mem.total)}`);
        setHTML($('#o-net'), nu(fmtRate(d.net.rx)));
        setText($('#o-nets'), `↑ ${fmtRate(d.net.tx)}`);
        const root = d.fs.find(f => f.mount === '/') || d.fs[0];
        if (root) {
          setHTML($('#o-disk'), nu(fmtPct(pct(root.used, root.total)).replace('%', ' %')));
          setText($('#o-disks'), `${fmtBytes(root.used)} of ${fmtBytes(root.total)}`);
        }
        const disk = d.disks[0];
        const parts = [
          `CPU temp <b>${fmtTemp(d.cpu.temp)}</b>`,
          d.cpu.fan != null ? `Fan <b>${Math.round(d.cpu.fan)} RPM</b>` : '',
          `Swap <b>${fmtBytes(d.mem.swapUsed)}</b> / ${fmtBytes(d.mem.swapTotal)}`,
          disk && disk.temp != null ? `Disk temp <b>${fmtTemp(disk.temp)}</b>` : '',
          disk ? `Disk I/O <b>${fmtRate(disk.read)}</b> r · <b>${fmtRate(disk.write)}</b> w` : '',
        ].filter(Boolean);
        setHTML($('#o-foot'), parts.map(p => `<span>${p}</span>`).join(''));
      } else if (t === 'docker') {
        const cs = (d.containers || []).slice().sort(sortCtr);
        const run = cs.filter(c => c.state === 'running').length;
        setText($('#o-dsum'), d.available ? `${run} / ${cs.length} running` : 'unavailable');
        const list = $('#o-dock');
        if (!cs.length) { setHTML(list, `<div class="empty">${d.available ? 'No containers' : esc(d.error || 'Docker unavailable')}</div>`); list._map = null; return; }
        if (list.firstChild?.className === 'empty') list.innerHTML = '';
        const live = cs.filter(c => c.state === 'running');
        setHTML($('#o-dfoot'), `<span>CPU <b>${fmtPct(live.reduce((a, c) => a + c.cpu, 0))}</b></span><span>Memory <b>${fmtBytes(live.reduce((a, c) => a + c.mem, 0))}</b></span>${more(cs.length)}`);
        keyed(list, cs.slice(0, ROWS), c => c.id, c => {
          const [cls] = ctrState(c);
          return [[`<span class="dot ${cls}"></span>`, ''], [esc(c.name), 'name'],
            [c.state === 'running' ? `<span>${fmtPct(c.cpu)}</span><span>${fmtBytes(c.mem)}</span>` : `<span>${esc(ctrState(c)[1])}</span>`, 'meta']];
        }, 'div', () => 'row');
      } else if (t === 'systemd') {
        const us = d.user || [];
        const sysRun = (d.system || []).filter(u => u.active === 'active' && u.sub === 'running').length;
        const sysFail = (d.system || []).filter(u => u.active === 'failed').length;
        setText($('#o-ssum'), `${us.filter(isUp).length} / ${us.length} running`);
        keyed($('#o-sysd'), us.slice(0, ROWS), u => u.scope + ':' + (u.user || '') + ':' + u.unit, u => {
          const st = unitState(u);
          return [[`<span class="dot ${st[0]}"></span>`, ''], [esc(unitName(u.unit)) + (u.self ? ' <span class="tag">PiMon</span>' : ''), 'name'],
            [`<span>${esc(st[1])}</span>${u.mem != null ? `<span>${fmtBytes(u.mem)}</span>` : ''}`, 'meta']];
        }, 'div', () => 'row');
        setHTML($('#o-sfoot'), `<span>System <b>${sysRun}</b> running${sysFail ? ` · <b style="color:var(--bad)">${sysFail}</b> failed` : ''}</span>${more(us.length)}`);
      } else if (t === 'tailscale') {
        const ps = (d.peers || []).slice().sort(sortPeers);
        setText($('#o-tsum'), d.available ? `${ps.filter(p => p.online).length} / ${ps.length} online` : 'unavailable');
        const on = ps.filter(p => p.online && !p.self);
        setHTML($('#o-tfoot'), `<span>Direct <b>${on.filter(p => p.direct).length}</b></span><span>Relayed <b>${on.filter(p => !p.direct && p.relay).length}</b></span>${more(ps.length)}`);
        keyed($('#o-ts'), ps.slice(0, ROWS), p => p.name, p => [
          [`<span class="dot ${p.online ? 'ok' : ''}"></span>`, ''],
          [esc(p.name) + (p.self ? ' <span class="tag">this</span>' : ''), 'name'],
          [`<span class="mono">${esc(p.ips[0] || '')}</span>`, 'meta']], 'div', () => 'row');
      }
    },
  };
};

// ---------- system ----------
PAGES['/system'] = view => {
  const L = (a, b) => `<div class="right legend"><span><i style="background:var(--accent)"></i>${a}</span><span><i style="background:var(--muted)"></i>${b}</span></div>`;
  view.innerHTML = `
  <div class="head"><div><h1>${ic('i-cpu')}System</h1><div class="sub" id="s-sub">&nbsp;</div></div>
    <div class="chips"><span class="chip">Uptime <b id="s-up">—</b></span><span class="chip">Load <b id="s-load">—</b></span></div></div>
  <div class="grid g2">
    <div class="card span2">
      <div class="card-h"><h2>CPU</h2><span class="muted" id="s-cpumodel" style="font-size:12.5px"></span>${L('Usage', 'Temperature')}</div>
      <div class="stats">
        <div class="stat"><div class="label">Usage</div><div class="v" id="s-cpu">—</div><div class="s" id="s-cpus">&nbsp;</div></div>
        <div class="stat"><div class="label">Temperature</div><div class="v" id="s-temp">—</div><div class="s" id="s-temps">&nbsp;</div></div>
        <div class="stat"><div class="label">Clock</div><div class="v" id="s-freq">—</div><div class="s" id="s-freqmax">&nbsp;</div></div>
        <div class="stat"><div class="label">Fan</div><div class="v" id="s-fan">—</div><div class="s">pwm-fan</div></div>
      </div>
      <div class="chart tall"><canvas id="s-cpuc"></canvas></div>
      <div class="cores" id="s-cores"></div>
    </div>
    <div class="card">
      <div class="card-h"><h2>Memory</h2><div class="right" id="s-memtot"></div></div>
      <div class="split">
        <div class="stat"><div class="label">Used</div><div class="v" id="s-mem">—</div><div class="s" id="s-mems">&nbsp;</div></div>
        <dl class="kv"><dt>Available</dt><dd id="s-mavail">—</dd><dt>Cache</dt><dd id="s-mcache">—</dd><dt>Swap</dt><dd id="s-swap">—</dd></dl>
      </div>
      <div class="split" style="margin-top:var(--in)">
        <div><div class="label" style="margin-bottom:6px">RAM</div><div class="bar"><i id="s-membar"></i></div></div>
        <div><div class="label" style="margin-bottom:6px">Swap</div><div class="bar"><i id="s-swapbar"></i></div></div>
      </div>
      <div class="chart"><canvas id="s-memc"></canvas></div>
    </div>
    <div class="card">
      <div class="card-h"><h2>Network</h2>${L('Download', 'Upload')}</div>
      <div class="split">
        <div class="stat"><div class="label">Download</div><div class="v" id="s-rx">—</div></div>
        <div class="stat"><div class="label">Upload</div><div class="v" id="s-tx">—</div></div>
      </div>
      <div class="chart"><canvas id="s-netc"></canvas></div>
      <div class="tscroll" style="margin-top:var(--in)"><table class="t dense"><thead><tr><th>Interface</th><th class="num">Down</th><th class="num">Up</th><th class="num hide-sm" data-drop="1">Total ↓ / ↑</th></tr></thead><tbody id="s-ifs"></tbody></table></div>
    </div>
    <div class="card span2">
      <div class="card-h"><h2>Storage</h2>${L('Read', 'Write')}</div>
      <div class="cols">
        <div id="s-fs"></div>
        <div>
          <div class="tscroll"><table class="t"><thead><tr><th>Disk</th><th class="num" data-drop="1">Temp</th><th class="num">Read</th><th class="num">Write</th></tr></thead><tbody id="s-disks"></tbody></table></div>
          <div class="chart"><canvas id="s-ioc"></canvas></div>
        </div>
      </div>
    </div>
    <div class="card span2 hidden" id="s-gpu">
      <div class="card-h"><h2>GPU</h2><div class="right" id="s-gpuname"></div></div>
      <div class="stats">
        <div class="stat"><div class="label">Usage</div><div class="v" id="s-gu">—</div></div>
        <div class="stat"><div class="label">Temperature</div><div class="v" id="s-gt">—</div></div>
        <div class="stat"><div class="label">Power</div><div class="v" id="s-gp">—</div></div>
        <div class="stat"><div class="label">VRAM</div><div class="v" id="s-gv">—</div><div class="s" id="s-gvs"></div></div>
      </div>
    </div>
  </div>`;
  new Spark($('#s-cpuc'), [{ k: 'cpu' }, { k: 'temp', c: 'b' }], { max: 100 });
  new Spark($('#s-memc'), [{ k: 'mem' }], { max: 100 });
  new Spark($('#s-netc'), [{ k: 'rx' }, { k: 'tx', c: 'b' }], { floor: 64 * 1024 });
  new Spark($('#s-ioc'), [{ k: 'rd' }, { k: 'wr', c: 'b' }], { floor: 256 * 1024 });
  return {
    topics: ['system'],
    update(t, d) {
      const H = d.host, c = d.cpu, m = d.mem;
      setText($('#s-sub'), `${H.model} · ${H.os} · ${H.kernel} · ${H.arch}`);
      setText($('#s-up'), fmtDur(H.uptime));
      setText($('#s-load'), H.load.map(v => v.toFixed(2)).join('  '));
      setText($('#s-cpumodel'), `${c.model.replace(/ × \d+$/, '')} · ${c.cores.length} cores`);
      setHTML($('#s-cpu'), nu(fmtPct(c.usage).replace('%', ' %')));
      setText($('#s-cpus'), `load ${H.load[0].toFixed(2)}`);
      setHTML($('#s-temp'), `<span style="color:${tempCls(c.temp) ? `var(--${tempCls(c.temp)})` : 'inherit'}">${nu(fmtTemp(c.temp))}</span>`);
      setText($('#s-temps'), d.disks[0]?.temp != null ? `disk ${fmtTemp(d.disks[0].temp)}` : 'thermal zone');
      setHTML($('#s-freq'), nu((c.freq / 1000).toFixed(2) + ' GHz'));
      setText($('#s-freqmax'), `max ${(c.freqMax / 1000).toFixed(1)} GHz`);
      setHTML($('#s-fan'), c.fan != null ? nu(Math.round(c.fan) + ' RPM') : '—');
      const cores = $('#s-cores');
      if (cores.children.length !== c.cores.length) cores.innerHTML = c.cores.map((_, i) => `<div class="core"><div class="l"><span>Core ${i}</span><b></b></div><div class="bar thin"><i></i></div></div>`).join('');
      c.cores.forEach((v, i) => { const el = cores.children[i]; setText(el.querySelector('b'), fmtPct(v)); setBar(el.querySelector('i'), v); });

      const mp = pct(m.used, m.total);
      setText($('#s-memtot'), fmtBytes(m.total) + ' total');
      setHTML($('#s-mem'), nu(fmtPct(mp).replace('%', ' %')));
      setText($('#s-mems'), `${fmtBytes(m.used)} of ${fmtBytes(m.total)}`);
      setText($('#s-mavail'), fmtBytes(m.available)); setText($('#s-mcache'), fmtBytes(m.cached));
      setBar($('#s-membar'), mp);
      setText($('#s-swap'), m.swapTotal ? `${fmtBytes(m.swapUsed)} / ${fmtBytes(m.swapTotal)}` : 'none');
      setBar($('#s-swapbar'), pct(m.swapUsed, m.swapTotal));

      setHTML($('#s-rx'), nu(fmtRate(d.net.rx))); setHTML($('#s-tx'), nu(fmtRate(d.net.tx)));
      keyed($('#s-ifs'), d.net.ifaces, i => i.name, i => [
        [`<span class="mono">${esc(i.name)}</span>`, ''], [fmtRate(i.rx), 'num'], [fmtRate(i.tx), 'num'],
        [`<span class="muted">${fmtBytes(i.rxTotal)} / ${fmtBytes(i.txTotal)}</span>`, 'num hide-sm']]);

      const fsEl = $('#s-fs');
      setHTML(fsEl, d.fs.map(f => { const p = pct(f.used, f.total); return `<div class="fsrow"><div class="l"><span><span class="mono">${esc(f.mount)}</span> <span class="faint">${esc(f.dev)} · ${esc(f.type)}</span></span><span class="muted">${fmtBytes(f.used)} / ${fmtBytes(f.total)} · <b style="color:var(--fg);font-weight:600">${fmtPct(p)}</b></span></div><div class="bar"><i class="${barCls(p)}" style="width:${p.toFixed(1)}%"></i></div></div>`; }).join(''));
      keyed($('#s-disks'), d.disks, x => x.name, x => [
        [`<div class="nm"><div><b class="mono">${esc(x.name)}</b><span class="sub">${esc(x.model)}${x.size ? ' · ' + fmtBytes(x.size, 0) : ''}</span></div></div>`, ''],
        [fmtTemp(x.temp), 'num'], [fmtRate(x.read), 'num'], [fmtRate(x.write), 'num']]);


      const g = d.gpu, gc = $('#s-gpu');
      gc.classList.toggle('hidden', !g);
      if (g) {
        setText($('#s-gpuname'), g.name);
        setHTML($('#s-gu'), g.usage != null ? nu(fmtPct(g.usage).replace('%', ' %')) : '—');
        setHTML($('#s-gt'), nu(fmtTemp(g.temp)));
        setHTML($('#s-gp'), g.power != null ? nu(g.power.toFixed(1) + ' W') : '—');
        setHTML($('#s-gv'), g.vramUsed != null ? nu(fmtBytes(g.vramUsed)) : '—');
        setText($('#s-gvs'), g.vramTotal ? `of ${fmtBytes(g.vramTotal)}` : '');
      }
    },
  };
};

// ---------- action buttons ----------
function actBtn(act, label, extra = '') {
  const icon = { start: 'i-play', stop: 'i-stop', restart: 'i-restart' }[act];
  const cls = { start: 'go', stop: 'danger', restart: '' }[act];
  return `<button class="btn ${cls}${label ? '' : ' icon'}" data-act="${act}" ${extra} title="${act[0].toUpperCase() + act.slice(1)}">${ic(icon)}${label ? `<span>${label}</span>` : ''}</button>`;
}
// Stop needs a second click within 3s. Returns true when the action should run.
function confirmStop(btn) {
  if (btn.dataset.act !== 'stop' || btn.classList.contains('confirm')) return true;
  btn.classList.add('confirm');
  btn._prev = btn.innerHTML;
  btn.innerHTML = `${ic('i-stop')}<span>Stop?</span>`;
  btn.classList.remove('icon');
  setTimeout(() => { if (btn.isConnected && btn.classList.contains('confirm')) { btn.classList.remove('confirm'); btn.innerHTML = btn._prev; if (!btn.querySelector('span')) btn.classList.add('icon'); } }, 3000);
  return false;
}
async function runAction(btn, url, body, what) {
  if (!confirmStop(btn)) return;
  btn.classList.remove('confirm');
  btn.classList.add('busy');
  btn.innerHTML = ic('i-restart') + (btn.classList.contains('icon') ? '' : '<span>Working…</span>');
  try {
    await api('POST', url, body);
    toast(`${what}: ${body.action} ok`);
  } catch (e) {
    toast(`${what}: ${e.message}`, true);
    btn.classList.remove('busy');
    if (btn._prev) btn.innerHTML = btn._prev;
    // force the cell to re-render on next update
    const td = btn.closest('td'); if (td) td._v = null;
  }
}

// ---------- docker ----------
PAGES['/docker'] = view => {
  let filter = 'all', q = '';
  view.innerHTML = `
  <div class="head"><div><h1>${LOGO.docker()}Docker</h1><div class="sub" id="d-sub">&nbsp;</div></div>
    <div class="toolbar">
      <div class="seg" id="d-seg"><button data-f="all" class="on">All</button><button data-f="running">Running</button><button data-f="stopped">Stopped</button></div>
      <label class="search">${ic('i-search')}<input id="d-q" placeholder="Filter containers" autocomplete="off"></label>
    </div></div>
  <div class="card tscroll"><table class="t">
    <thead><tr><th>Container</th><th class="hide-sm" data-drop="1">State</th><th class="hide-sm" data-drop="3">Ports</th><th class="num hide-sm" data-drop="4">CPU</th><th class="num">Memory</th><th class="num hide-sm" data-drop="2">Net ↓ / ↑</th><th></th></tr></thead>
    <tbody id="d-rows"></tbody></table><div class="empty hidden" id="d-empty"></div></div>`;
  const render = () => {
    const d = S.data.docker;
    if (!d) return;
    const all = (d.containers || []).slice().sort(sortCtr);
    const run = all.filter(c => c.state === 'running').length;
    setText($('#d-sub'), d.available ? `Engine ${d.version} · ${run} running · ${all.length - run} stopped` : 'Docker is not available');
    const cs = all.filter(c => (filter === 'all' || (filter === 'running') === (c.state === 'running')) && (!q || (c.name + ' ' + c.image).toLowerCase().includes(q)));
    const empty = $('#d-empty');
    empty.classList.toggle('hidden', cs.length > 0);
    setText(empty, d.available ? 'No containers match' : d.error || 'Docker unavailable');
    keyed($('#d-rows'), cs, c => c.id, c => {
      const st = ctrState(c), up = c.state === 'running';
      return [
        [`<div class="nm"><span class="dot ${st[0]}"></span><div style="min-width:0"><b>${esc(c.name)}</b><span class="sub mono">${esc(c.image)}</span></div></div>`, ''],
        [`${badge(st)}<div class="muted" style="font-size:12px;margin-top:3px">${esc(c.status)}</div>`, 'hide-sm'],
        [(c.ports || []).map(p => `<span class="port">${esc(p)}</span>`).join('') || '<span class="faint">—</span>', 'hide-sm'],
        [up ? fmtPct(c.cpu) : '<span class="faint">—</span>', 'num hide-sm'],
        [up ? fmtBytes(c.mem) : '<span class="faint">—</span>', 'num'],
        [up ? `${fmtRate(c.netRx)}<br><span class="muted">${fmtRate(c.netTx)}</span>` : '<span class="faint">—</span>', 'num hide-sm'],
        [`<div class="act" data-id="${esc(c.id)}" data-name="${esc(c.name)}">${up ? actBtn('restart') + actBtn('stop') : actBtn('start', 'Start')}</div>`, ''],
      ];
    });
  };
  $('#d-seg').onclick = e => { const b = e.target.closest('button'); if (!b) return; filter = b.dataset.f; [...$('#d-seg').children].forEach(x => x.classList.toggle('on', x === b)); render(); };
  $('#d-q').oninput = e => { q = e.target.value.trim().toLowerCase(); render(); };
  $('#d-rows').onclick = e => {
    const b = e.target.closest('button[data-act]'); if (!b) return;
    const a = b.closest('.act');
    runAction(b, '/api/docker/action', { id: a.dataset.id, action: b.dataset.act }, a.dataset.name);
  };
  return { topics: ['docker'], update: render };
};

// ---------- systemd ----------
PAGES['/systemd'] = view => {
  let filter = 'running', q = '';
  view.innerHTML = `
  <div class="head"><div><h1>${LOGO.systemd()}Systemd</h1><div class="sub" id="u-sub">&nbsp;</div></div></div>
  <div class="grid">
    <div class="card tscroll">
      <div class="card-h"><h2>User services</h2><div class="right">created by you (incl. systemctl --user) · controllable</div></div>
      <table class="t"><thead><tr><th>Service</th><th class="hide-sm" data-drop="1">State</th><th class="hide-sm" data-drop="2">Boot</th><th class="num">Memory</th><th class="num hide-sm" data-drop="4">CPU</th><th class="num hide-sm" data-drop="3">Uptime</th><th></th></tr></thead>
      <tbody id="u-rows"></tbody></table><div class="empty hidden" id="u-empty">No user-created services found</div>
    </div>
    <div class="card tscroll">
      <div class="card-h"><h2>System services</h2>
        <div class="right">
          <div class="seg" id="u-seg"><button data-f="running" class="on">Running</button><button data-f="failed">Failed</button><button data-f="all">All</button></div>
          <label class="search">${ic('i-search')}<input id="u-q" placeholder="Filter" autocomplete="off"></label>
        </div></div>
      <table class="t dense"><thead><tr><th>Service</th><th class="hide-sm" data-drop="1">Description</th><th>State</th><th class="num">${ic('i-lock')}</th></tr></thead>
      <tbody id="u-sys"></tbody></table><div class="empty hidden" id="u-sempty">Nothing here</div>
    </div>
  </div>`;
  const render = () => {
    const d = S.data.systemd;
    if (!d) return;
    const us = d.user || [], ss = d.system || [];
    setText($('#u-sub'), `${us.length} user services · ${ss.length} system services · ${ss.filter(u => u.active === 'failed').length} failed`);
    $('#u-empty').classList.toggle('hidden', us.length > 0);
    keyed($('#u-rows'), us, u => u.scope + ':' + (u.user || '') + ':' + u.unit, u => {
      const st = unitState(u), up = isUp(u);
      const acts = u.self ? '<span class="faint" style="font-size:12px">this app</span>' : up ? actBtn('restart') + actBtn('stop') : actBtn('start', 'Start');
      return [
        [`<div class="nm"><span class="dot ${st[0]}"></span><div style="min-width:0"><b>${esc(unitName(u.unit))}</b>${u.self ? ' <span class="tag">PiMon</span>' : ''}${u.scope === 'user' ? ` <span class="tag" title="Runs under ${esc(u.user)}'s own service manager (systemctl --user)">user · ${esc(u.user)}</span>` : ''}<span class="sub">${esc(u.desc)}</span></div></div>`, ''],
        [badge(st), 'hide-sm'],
        [`<span class="muted">${esc(u.enabled || '—')}</span>`, 'hide-sm'],
        [u.mem != null ? fmtBytes(u.mem) : '<span class="faint">—</span>', 'num'],
        [up ? fmtPct(u.cpu) : '<span class="faint">—</span>', 'num hide-sm'],
        [up && u.since ? fmtDur(Date.now() / 1000 - u.since) : '<span class="faint">—</span>', 'num hide-sm'],
        [`<div class="act" data-unit="${esc(u.unit)}" data-scope="${esc(u.scope)}" data-user="${esc(u.user || '')}">${acts}</div>`, ''],
      ];
    });
    const sys = ss.filter(u => (filter === 'all' || (filter === 'failed' ? u.active === 'failed' : u.active === 'active' && u.sub === 'running'))
      && (!q || (u.unit + ' ' + u.desc).toLowerCase().includes(q)));
    $('#u-sempty').classList.toggle('hidden', sys.length > 0);
    keyed($('#u-sys'), sys, u => u.unit, u => {
      const st = unitState(u);
      return [[`<div class="nm"><span class="dot ${st[0]}"></span><span class="mono">${esc(unitName(u.unit))}</span>${u.self ? ' <span class="tag">PiMon</span>' : ''}</div>`, ''],
        [`<span class="muted">${esc(u.desc)}</span>`, 'hide-sm'], [`<span class="muted">${esc(st[1])}</span>`, ''], ['', 'num']];
    });
  };
  $('#u-seg').onclick = e => { const b = e.target.closest('button'); if (!b) return; filter = b.dataset.f; [...$('#u-seg').children].forEach(x => x.classList.toggle('on', x === b)); render(); };
  $('#u-q').oninput = e => { q = e.target.value.trim().toLowerCase(); render(); };
  $('#u-rows').onclick = e => {
    const b = e.target.closest('button[data-act]'); if (!b) return;
    const a = b.closest('.act');
    runAction(b, '/api/systemd/action', { scope: a.dataset.scope, user: a.dataset.user, unit: a.dataset.unit, action: b.dataset.act }, unitName(a.dataset.unit));
  };
  return { topics: ['systemd'], update: render };
};

// ---------- tailscale ----------
PAGES['/tailscale'] = view => {
  view.innerHTML = `
  <div class="head"><div><h1>${LOGO.tailscale()}Tailscale</h1><div class="sub" id="t-sub">&nbsp;</div></div></div>
  <div class="card tscroll"><table class="t">
    <thead><tr><th>Machine</th><th>Address</th><th class="hide-sm" data-drop="1">OS</th><th>Status</th><th class="hide-sm" data-drop="3">Connection</th><th class="num hide-sm" data-drop="2">Traffic ↓ / ↑</th></tr></thead>
    <tbody id="t-rows"></tbody></table><div class="empty hidden" id="t-empty"></div></div>`;
  $('#t-rows').onclick = e => {
    const c = e.target.closest('.copy'); if (!c) return;
    navigator.clipboard?.writeText(c.textContent).then(() => toast('Copied ' + c.textContent), () => {});
  };
  return {
    topics: ['tailscale'],
    update(t, d) {
      const ps = (d.peers || []).slice().sort(sortPeers);
      setText($('#t-sub'), d.available ? `${d.tailnet} · ${ps.filter(p => p.online).length} of ${ps.length} online · v${d.version}` : 'Tailscale is not available');
      const empty = $('#t-empty');
      empty.classList.toggle('hidden', ps.length > 0);
      setText(empty, d.available ? 'No machines' : d.error || 'Tailscale unavailable');
      keyed($('#t-rows'), ps, p => p.name, p => [
        [`<div class="nm">${osLogo(p.os)}<div style="min-width:0"><b>${esc(p.name)}</b>${p.self ? ' <span class="tag">this device</span>' : ''}${p.exitNode ? ' <span class="tag">exit node</span>' : ''}<span class="sub">${esc(p.dns)}</span></div></div>`, ''],
        [p.ips.map((ip, i) => `<span class="mono copy${i ? ' muted' : ''}" title="Copy" style="display:block;width:max-content">${esc(ip)}</span>`).slice(0, 2).join(''), ''],
        [`<span class="muted">${esc(osName(p.os))}</span>`, 'hide-sm'],
        [p.online ? badge(['ok', p.self ? 'Online' : p.active ? 'Active' : 'Online']) : `${badge(['', 'Offline'])}<div class="muted" style="font-size:12px;margin-top:3px">${fmtAgo(p.lastSeen)}</div>`, ''],
        [p.self ? '<span class="faint">—</span>' : p.online ? (p.direct ? '<span class="badge acc">Direct</span>' : p.relay ? `<span class="badge">Relay · ${esc(p.relay)}</span>` : '<span class="muted">Idle</span>') : '<span class="faint">—</span>', 'hide-sm'],
        [p.rx || p.tx ? `${fmtBytes(p.rx)}<br><span class="muted">${fmtBytes(p.tx)}</span>` : '<span class="faint">—</span>', 'num hide-sm'],
      ]);
    },
  };
};

// ---------- files ----------
const FX = {};
for (const [k, v] of Object.entries({
  image: 'png jpg jpeg jfif pjpeg pjp gif webp avif bmp ico cur svg apng heic heif',
  video: 'mp4 m4v webm ogv mov mkv',
  audio: 'mp3 wav ogg oga opus flac m4a aac weba',
  pdf: 'pdf',
  font: 'ttf otf woff woff2',
  archive: 'zip jar war apk docx xlsx pptx odt ods odp epub whl tar tgz tbz tbz2',
  md: 'md markdown mdown mkd',
  csv: 'csv tsv',
  json: 'json geojson webmanifest ipynb jsonl',
  code: 'js mjs cjs ts tsx jsx go py rb rs c h cc cpp hpp java kt swift sh bash zsh fish ps1 lua pl php html htm xhtml css scss less xml yaml yml toml ini cfg conf env sql vue svelte dart service timer socket mount desktop lock gradle properties mk cmake diff patch',
  text: 'txt log text rst nfo out list csr pem crt pub key',
})) for (const x of v.split(' ')) FX[x] = k;
const fext = n => { const i = n.lastIndexOf('.'); return i > 0 ? n.slice(i + 1).toLowerCase() : ''; };
function fkind(e) {
  if (e.kind === 'd') return 'dir';
  if (e.kind !== 'f') return 'special';
  const n = e.name.toLowerCase();
  if (/\.tar\.(gz|bz2)$/.test(n)) return 'archive';
  return FX[fext(n)] || 'other';
}
const FICON = { dir: 'i-folder', image: 'i-image', video: 'i-film', audio: 'i-music', archive: 'i-archive', code: 'i-code', json: 'i-code', md: 'i-file-text', text: 'i-file-text', csv: 'i-file-text', pdf: 'i-file-text', font: 'i-type' };
const ficon = e => { const k = fkind(e); return ic(FICON[k] || 'i-file', 'i' + (k === 'dir' ? ' dir' : '')); };
const pjoin = (d, n) => (d === '/' ? '' : d) + '/' + n;
const pdir = p => p.slice(0, p.lastIndexOf('/')) || '/';
const rawURL = (p, dl) => '/api/files/raw?path=' + encodeURIComponent(p) + (dl ? '&dl=1' : '');
const dtShort = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
const dtYear = new Intl.DateTimeFormat(undefined, { year: 'numeric', month: 'short', day: 'numeric' });
const fmtDate = t => { if (!t) return '—'; const d = new Date(t * 1000); return d.getFullYear() === new Date().getFullYear() ? dtShort.format(d) : dtYear.format(d); };
const TEXT_MAX = 256 * 1024;

// ----- context menu -----
let menuEl = null;
function closeMenu() { if (menuEl) { menuEl._btn?.classList.remove('on'); menuEl.remove(); menuEl = null; } }
function openMenu(btn, title, items) {
  const again = menuEl && menuEl._btn === btn;
  closeMenu();
  if (again) return;
  const m = document.createElement('div');
  m.className = 'menu';
  m.innerHTML = `<div class="mh">${esc(title)}</div>` + items.map(([id, icon, label], i) => `<button data-i="${i}">${ic(icon)}<span>${label}</span></button>`).join('');
  m.onclick = e => { const b = e.target.closest('button'); if (!b) return; closeMenu(); items[b.dataset.i][3](); };
  document.body.appendChild(m);
  const r = btn.getBoundingClientRect(), mw = m.offsetWidth, mh = m.offsetHeight;
  m.style.left = Math.max(8, Math.min(r.right - mw, innerWidth - mw - 8)) + 'px';
  m.style.top = (r.bottom + 4 + mh > innerHeight - 8 ? Math.max(8, r.top - mh - 4) : r.bottom + 4) + 'px';
  m._btn = btn; btn.classList.add('on');
  menuEl = m;
  m.querySelector('button')?.focus({ preventScroll: true });
}
document.addEventListener('pointerdown', e => { if (menuEl && !menuEl.contains(e.target) && !menuEl._btn.contains(e.target)) closeMenu(); }, true);
document.addEventListener('keydown', e => { if (e.key === 'Escape') closeMenu(); });
window.addEventListener('resize', closeMenu);
document.addEventListener('scroll', e => { if (menuEl && !menuEl.contains(e.target)) closeMenu(); }, true);

// ----- clipboard / download / share -----
function copyTextFallback(t) {
  const ta = document.createElement('textarea');
  ta.value = t; ta.setAttribute('readonly', ''); ta.style.cssText = 'position:fixed;opacity:0;top:0;left:0';
  document.body.appendChild(ta); ta.select();
  let ok = false;
  try { ok = document.execCommand('copy'); } catch (e) {}
  ta.remove();
  return ok;
}
async function copyText(t) {
  if (navigator.clipboard && window.isSecureContext) { try { await navigator.clipboard.writeText(t); return true; } catch (e) {} }
  return copyTextFallback(t);
}
async function fetchOK(url, opts) {
  const r = await fetch(url, opts);
  if (!r.ok && r.status !== 206) { const j = await r.json().catch(() => ({})); throw new Error(j.error || r.statusText); }
  return r;
}
function pngBlob(url) {
  return new Promise((res, rej) => {
    const img = new Image();
    img.onload = () => {
      const c = document.createElement('canvas');
      c.width = img.naturalWidth || 512; c.height = img.naturalHeight || 512;
      c.getContext('2d').drawImage(img, 0, 0, c.width, c.height);
      c.toBlob(b => (b ? res(b) : rej(new Error('Could not encode image'))), 'image/png');
    };
    img.onerror = () => rej(new Error('Could not decode image'));
    img.src = url;
  });
}
const textish = k => ['code', 'json', 'md', 'text', 'csv'].includes(k);
async function fileCopy(p, e) {
  const k = fkind(e), secure = window.isSecureContext && navigator.clipboard;
  const pathOnly = async why => { if (await copyText(p)) toast(`Copied path${why ? ' · ' + why : ''}`); else toast('Clipboard is unavailable', true); };
  if (e.kind !== 'f') return pathOnly();
  try {
    if (k === 'image' && secure && window.ClipboardItem) {
      // The promise is handed to ClipboardItem synchronously so Safari keeps the user gesture.
      await navigator.clipboard.write([new ClipboardItem({ 'image/png': pngBlob(rawURL(p)) })]);
      return toast('Copied image ' + e.name);
    }
    if (textish(k) || (k === 'other' && e.size <= TEXT_MAX)) {
      if (e.size > 4 * 1024 * 1024) return pathOnly('file too large to copy as text');
      const textP = fetchOK(rawURL(p)).then(r => r.arrayBuffer()).then(b => {
        const u = new Uint8Array(b);
        if (u.subarray(0, 8000).includes(0)) throw new Error('binary');
        return new TextDecoder().decode(u);
      });
      if (secure && window.ClipboardItem) {
        try {
          await navigator.clipboard.write([new ClipboardItem({ 'text/plain': textP.then(t => new Blob([t], { type: 'text/plain' })) })]);
          return toast('Copied contents of ' + e.name);
        } catch (err) { if (err.message === 'binary') return pathOnly('binary file'); }
      }
      const t = await textP;
      if (copyTextFallback(t)) return toast('Copied contents of ' + e.name);
      return toast('Ready to copy ' + e.name, false, { label: 'Copy', fn: () => (copyTextFallback(t) ? toast('Copied contents of ' + e.name) : toast('Clipboard is unavailable', true)) });
    }
  } catch (err) {
    if (err.message === 'binary') return pathOnly('binary file');
    if (k !== 'image') return toast(err.message, true);
  }
  pathOnly(k === 'image' && !secure ? 'copying images needs HTTPS' : 'browsers can only copy text and images');
}
function fileDownload(p, e) {
  const a = document.createElement('a');
  a.href = rawURL(p, true); a.download = e.kind === 'd' ? '' : e.name;
  document.body.appendChild(a); a.click(); a.remove();
  toast(e.kind === 'd' ? `Zipping ${e.name || '/'}…` : `Downloading ${e.name}`);
}
const httpsURL = () => 'https://' + location.host + location.pathname + location.search;
const fileLink = (p, e) => location.origin + '/files?p=' + encodeURIComponent(e.kind === 'd' ? p : pdir(p)) + (e.kind === 'd' ? '' : '&f=' + encodeURIComponent(e.name));
async function fileShare(p, e) {
  const link = fileLink(p, e);
  if (!navigator.share) {
    const copied = await copyText(link);
    if (!window.isSecureContext && S.me?.https) return toast(`Sharing needs HTTPS${copied ? ' · link copied' : ''}`, false, { label: 'Open HTTPS', fn: () => { location.href = httpsURL(); } });
    if (copied) toast(window.isSecureContext ? 'Sharing is not supported here · link copied' : 'Sharing needs HTTPS · link copied');
    else toast('Sharing is not supported by this browser', true);
    return;
  }
  const doShare = async data => {
    try { await navigator.share(data); }
    catch (err) {
      if (err.name === 'AbortError') return;
      if (err.name === 'NotAllowedError') return toast(`${e.name} is ready to share`, false, { label: 'Share', fn: () => navigator.share(data).catch(() => {}) });
      toast(err.message, true);
    }
  };
  if (e.kind === 'f' && e.size <= 50 * 1024 * 1024 && navigator.canShare) {
    try {
      const r = await fetchOK(rawURL(p));
      const f = new File([await r.blob()], e.name, { type: (r.headers.get('Content-Type') || '').split(';')[0] || 'application/octet-stream' });
      if (navigator.canShare({ files: [f] })) return doShare({ files: [f], title: e.name });
    } catch (err) { return toast(err.message, true); }
  }
  doShare({ title: e.name, url: link });
}

// ----- previews -----
function hexDump(u) {
  const n = Math.min(u.length, 4096), hx = b => b.toString(16).padStart(2, '0');
  let out = '';
  for (let o = 0; o < n; o += 16) {
    const row = u.subarray(o, Math.min(o + 16, n));
    let h = '', a = '';
    for (let i = 0; i < 16; i++) {
      h += (i < row.length ? hx(row[i]) : '  ') + (i === 7 ? '  ' : ' ');
      if (i < row.length) a += row[i] >= 32 && row[i] < 127 ? String.fromCharCode(row[i]) : '.';
    }
    out += o.toString(16).padStart(8, '0') + '  ' + h + ' ' + a + '\n';
  }
  return out;
}
function codeView(t) {
  if (t.endsWith('\n')) t = t.slice(0, -1);
  let lines = 1;
  for (let i = 0; i < t.length; i++) if (t.charCodeAt(i) === 10) lines++;
  let ln = '';
  for (let i = 1; i <= lines; i++) ln += i + '\n';
  return `<div class="pv-code"><pre class="ln">${ln}</pre><pre class="tx">${esc(t)}</pre></div>`;
}
function parseCSV(t, sep, max) {
  const rows = []; let row = [], f = '', q = false;
  for (let i = 0; i < t.length && rows.length < max; i++) {
    const c = t[i];
    if (q) { if (c === '"') { if (t[i + 1] === '"') { f += '"'; i++; } else q = false; } else f += c; }
    else if (c === '"' && f === '') q = true;
    else if (c === sep) { row.push(f); f = ''; }
    else if (c === '\n' || c === '\r') { if (c === '\r' && t[i + 1] === '\n') i++; row.push(f); rows.push(row); row = []; f = ''; }
    else f += c;
  }
  if ((f || row.length) && rows.length < max) { row.push(f); rows.push(row); }
  return rows;
}
function mdInline(s) {
  const codes = [];
  s = s.replace(/`([^`]+)`/g, (m, c) => { codes.push(c); return '\u0000' + (codes.length - 1) + '\u0000'; });
  s = esc(s)
    .replace(/!?\[([^\]]*)\]\(([^)\s]+)(?:\s+&quot;[^)]*&quot;)?\)/g, (m, t, u) => (/^https?:\/\//i.test(u) ? `<a href="${u}" target="_blank" rel="noopener noreferrer">${t || u}</a>` : t))
    .replace(/\*\*(.+?)\*\*|__(.+?)__/g, (m, a, b) => `<b>${a || b}</b>`)
    .replace(/(^|[^\w*])\*(?!\s)(.+?)\*(?!\w)/g, '$1<i>$2</i>')
    .replace(/~~(.+?)~~/g, '<s>$1</s>');
  return s.replace(/\u0000(\d+)\u0000/g, (m, i) => `<code>${esc(codes[i])}</code>`);
}
function mdRender(src) {
  const L = src.replace(/\r\n?/g, '\n').split('\n');
  let out = '', i = 0;
  const cells = l => l.trim().replace(/^\||\|$/g, '').split('|').map(c => c.trim());
  while (i < L.length) {
    const l = L[i];
    let m;
    if (!l.trim()) { i++; continue; }
    if ((m = l.match(/^\s*(```|~~~)/))) {
      const buf = []; i++;
      while (i < L.length && !L[i].trim().startsWith(m[1])) buf.push(L[i++]);
      i++; out += `<pre><code>${esc(buf.join('\n'))}</code></pre>`; continue;
    }
    if ((m = l.match(/^(#{1,6})\s+(.*?)\s*#*$/))) { const n = Math.min(m[1].length, 4); out += `<h${n}>${mdInline(m[2])}</h${n}>`; i++; continue; }
    if (/^\s*([-*_])(\s*\1){2,}\s*$/.test(l)) { out += '<hr>'; i++; continue; }
    if (/^\s*>/.test(l)) {
      const buf = [];
      while (i < L.length && /^\s*>/.test(L[i])) buf.push(L[i++].replace(/^\s*>\s?/, ''));
      out += `<blockquote>${mdRender(buf.join('\n'))}</blockquote>`; continue;
    }
    if (l.includes('|') && i + 1 < L.length && /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$/.test(L[i + 1])) {
      const head = cells(l); i += 2;
      let body = '';
      while (i < L.length && L[i].includes('|') && L[i].trim()) body += '<tr>' + cells(L[i++]).map(c => `<td>${mdInline(c)}</td>`).join('') + '</tr>';
      out += `<table><thead><tr>${head.map(c => `<th>${mdInline(c)}</th>`).join('')}</tr></thead><tbody>${body}</tbody></table>`; continue;
    }
    if ((m = l.match(/^\s*([-*+]|\d+[.)])\s+/))) {
      const ol = /\d/.test(m[1]), items = [];
      while (i < L.length && (m = L[i].match(/^\s*([-*+]|\d+[.)])\s+(.*)$/))) {
        let it = m[2]; i++;
        while (i < L.length && L[i].trim() && /^\s{2,}/.test(L[i]) && !/^\s*([-*+]|\d+[.)])\s+/.test(L[i])) it += ' ' + L[i++].trim();
        items.push(it.replace(/^\[([ xX])\]\s+/, (x, c) => (c === ' ' ? '☐ ' : '☑ ')));
      }
      out += `<${ol ? 'ol' : 'ul'}>${items.map(t => `<li>${mdInline(t)}</li>`).join('')}</${ol ? 'ol' : 'ul'}>`; continue;
    }
    const buf = [];
    while (i < L.length && L[i].trim() && !/^(#{1,6}\s|\s*(```|~~~)|\s*>|\s*([-*+]|\d+[.)])\s+)/.test(L[i])) buf.push(L[i++]);
    if (!buf.length) buf.push(L[i++]);
    out += `<p>${mdInline(buf.join('\n')).replace(/ {2,}\n/g, '<br>')}</p>`;
  }
  return out;
}
async function fetchHead(p, signal) {
  const r = await fetchOK(rawURL(p), { headers: { Range: `bytes=0-${TEXT_MAX - 1}` }, signal });
  const u = new Uint8Array(await r.arrayBuffer());
  const cr = r.headers.get('Content-Range'), total = cr ? +cr.split('/')[1] : u.length;
  return { u: u.subarray(0, TEXT_MAX), truncated: total > TEXT_MAX || u.length > TEXT_MAX, total };
}
const pvNote = s => `<div class="note">${s}</div>`;
async function renderPreview(body, p, e, info, signal) {
  const k = fkind(e), url = rawURL(p);
  const fail = msg => { body.innerHTML = `<div class="empty">${esc(msg)}</div>`; };
  const media = el => { el.onerror = () => fail("This format can't be played by your browser"); };
  switch (k) {
    case 'dir': {
      body.innerHTML = `<div class="pv-dir">${ic('i-folder')}<div>${info.items != null ? `${info.items >= 10000 ? '10000+' : info.items} item${info.items === 1 ? '' : 's'}` : ''}</div><button class="btn primary" data-open>Open folder</button></div>`;
      return;
    }
    case 'special': return fail('Devices, sockets and pipes have no preview');
    case 'image': {
      body.innerHTML = `<div class="pv-img"><img alt="" decoding="async"></div><div class="note"></div>`;
      const img = body.querySelector('img');
      img.onload = () => setText(body.querySelector('.note'), `${img.naturalWidth} × ${img.naturalHeight} px`);
      img.onerror = () => fail("This image format can't be displayed by your browser");
      img.src = url;
      return;
    }
    case 'video': body.innerHTML = `<video controls preload="metadata" playsinline></video>`; media(body.firstChild); body.firstChild.src = url; return;
    case 'audio': body.innerHTML = `<audio controls preload="metadata"></audio>`; media(body.firstChild); body.firstChild.src = url; return;
    case 'pdf': body.innerHTML = `<iframe title="${esc(e.name)}"></iframe>`; body.firstChild.src = url; return;
    case 'font': {
      const fam = 'pv' + Math.random().toString(36).slice(2);
      const ff = new FontFace(fam, `url("${url}")`);
      await ff.load();
      if (signal.aborted) return;
      document.fonts.add(ff);
      const s = 'The quick brown fox jumps over the lazy dog';
      body.innerHTML = `<div class="pv-font" style="font-family:'${fam}'">${[40, 28, 20, 15].map(z => `<div style="font-size:${z}px">${s}</div>`).join('')}<div style="font-size:20px">ABCDEFGHIJKLMNOPQRSTUVWXYZ<br>abcdefghijklmnopqrstuvwxyz<br>0123456789 !@#$%&amp;*()</div></div>`;
      return;
    }
    case 'archive': {
      const j = await fetchOK('/api/files/archive?path=' + encodeURIComponent(p), { signal }).then(r => r.json());
      const ents = j.entries || [];
      const files = ents.filter(x => !x.dir), tot = files.reduce((a, x) => a + x.size, 0);
      body.innerHTML = `<div class="pv-tbl"><table><thead><tr><th>Name</th><th>Size</th></tr></thead><tbody>${ents.map(x => `<tr><td class="mono" title="${esc(x.name)}">${esc(x.name)}</td><td>${x.dir ? '' : fmtBytes(x.size)}</td></tr>`).join('')}</tbody></table></div>`
        + pvNote(`${files.length} file${files.length === 1 ? '' : 's'} · ${fmtBytes(tot)} uncompressed${j.truncated ? ' · list truncated' : ''}`);
      return;
    }
  }
  // Everything else: sniff the first 256 KB and show text or a hex dump.
  const { u, truncated, total } = await fetchHead(p, signal);
  if (signal.aborted) return;
  const trunc = truncated ? pvNote(`Showing the first ${fmtBytes(TEXT_MAX)} of ${fmtBytes(total)}`) : '';
  if (!u.length) return fail('Empty file');
  if (u.subarray(0, 8000).includes(0)) {
    body.innerHTML = `<div class="pv-code"><pre class="hex">${esc(hexDump(u))}</pre></div>` + pvNote(`Binary file · hex dump of the first ${fmtBytes(Math.min(u.length, 4096))}`);
    return;
  }
  const t = new TextDecoder().decode(u);
  const tabs = (a, b) => `<div class="pv-tabs"><div class="seg"><button class="on" data-v="0">${a}</button><button data-v="1">${b}</button></div></div>`;
  const toggle = (rendered) => {
    body.innerHTML = tabs('Preview', 'Source') + `<div data-pane="0">${rendered}</div><div data-pane="1" class="hidden">${codeView(t)}</div>` + trunc;
    body.querySelector('.seg').onclick = ev => {
      const b = ev.target.closest('button'); if (!b) return;
      body.querySelectorAll('.seg button').forEach(x => x.classList.toggle('on', x === b));
      body.querySelectorAll('[data-pane]').forEach(x => x.classList.toggle('hidden', x.dataset.pane !== b.dataset.v));
    };
  };
  if (k === 'md') return toggle(`<div class="pv-md">${mdRender(t)}</div>`);
  if (k === 'csv') {
    const rows = parseCSV(t, fext(e.name) === 'tsv' ? '\t' : ',', 501);
    if (rows.length > 1) {
      const [h, ...rs] = rows;
      return toggle(`<div class="pv-tbl"><table><thead><tr>${h.map(c => `<th>${esc(c)}</th>`).join('')}</tr></thead><tbody>${rs.slice(0, 500).map(r => `<tr>${r.map(c => `<td title="${esc(c)}">${esc(c)}</td>`).join('')}</tr>`).join('')}</tbody></table></div>`
        + (rs.length >= 500 ? pvNote('Showing the first 500 rows') : ''));
    }
  }
  if (k === 'json' && !truncated && fext(e.name) !== 'jsonl') {
    try { body.innerHTML = codeView(JSON.stringify(JSON.parse(t), null, 2)); return; } catch (err) {}
  }
  body.innerHTML = codeView(t) + trunc;
}

// ----- copying files to the Pi -----
const UP = { jobs: [], i: 0, total: 0, done: 0, cur: 0, ok: 0, nfiles: 0, failed: [], skipped: 0, xhr: null, samples: [], running: false, cancel: false, hideT: 0, raf: 0, name: '', dest: '' };
const isFileDrag = ev => [...(ev.dataTransfer?.types || [])].includes('Files');
// Never let a stray drop make the browser navigate away to the file.
window.addEventListener('dragover', ev => { if (isFileDrag(ev)) ev.preventDefault(); });
window.addEventListener('drop', ev => { if (isFileDrag(ev)) ev.preventDefault(); });
window.addEventListener('beforeunload', ev => { if (UP.running) { ev.preventDefault(); ev.returnValue = ''; } });

// collectDrop turns dropped files and folders into upload jobs. It must be
// called synchronously from the drop handler: DataTransfer is emptied after.
async function collectDrop(dt) {
  const out = [];
  let skipped = 0;
  const roots = [...(dt.items || [])].filter(i => i.kind === 'file').map(i => i.webkitGetAsEntry?.()).filter(Boolean);
  if (!roots.length) {
    for (const f of dt.files || []) f.name.startsWith('.') ? skipped++ : out.push({ rel: f.name, file: f, size: f.size });
    return { list: out, skipped };
  }
  const fileOf = en => new Promise((res, rej) => en.file(res, rej));
  const kids = async en => {
    const r = en.createReader(), all = [];
    for (;;) { const b = await new Promise((res, rej) => r.readEntries(res, rej)); if (!b.length) return all; all.push(...b); }
  };
  const walk = async (en, pre) => {
    if (en.name.startsWith('.')) { skipped++; return; }
    const rel = pre + en.name;
    if (en.isFile) { try { const f = await fileOf(en); out.push({ rel, file: f, size: f.size }); } catch (e) { skipped++; } return; }
    const ks = await kids(en).catch(() => []);
    if (!ks.length) out.push({ rel, mkdir: true, size: 0 });
    for (const k of ks) await walk(k, rel + '/');
  };
  for (const en of roots) await walk(en, '');
  return { list: out, skipped };
}

function upEnqueue(dir, list, skipped = 0) {
  if (!list.length) return toast(skipped ? `Nothing to copy · ${skipped} hidden item${skipped === 1 ? '' : 's'} skipped` : 'Nothing to copy', true);
  if (!UP.running) Object.assign(UP, { jobs: [], i: 0, total: 0, done: 0, cur: 0, ok: 0, nfiles: 0, failed: [], skipped: 0, samples: [], cancel: false, dest: dir });
  clearTimeout(UP.hideT);
  for (const j of list) { j.dir = dir; UP.jobs.push(j); UP.total += j.size; if (!j.mkdir) UP.nfiles++; }
  UP.skipped += skipped;
  if (UP.dest !== dir) UP.dest = '';
  if (!UP.running) upRun();
  upDraw();
}

function upSend(j) {
  return new Promise((res, rej) => {
    const q = new URLSearchParams({ dir: j.dir, path: j.rel });
    if (j.mkdir) q.set('mkdir', '1'); else if (j.file.lastModified) q.set('mtime', j.file.lastModified);
    const x = UP.xhr = new XMLHttpRequest();
    x.open('PUT', '/api/files/upload?' + q);
    x.setRequestHeader('X-PiMon', '1');
    x.setRequestHeader('Content-Type', 'application/octet-stream');
    x.upload.onprogress = ev => { UP.cur = ev.loaded; upSample(); upDraw(); };
    x.onload = () => {
      let r = {}; try { r = JSON.parse(x.responseText); } catch (e) {}
      if (x.status < 300) return res(r);
      const err = new Error(r.error || x.statusText || 'Failed');
      err.fatal = x.status === 401 || x.status === 507 || (x.status === 403 && !/hidden/i.test(err.message));
      rej(err);
    };
    x.onerror = () => rej(Object.assign(new Error('Network error'), { fatal: true }));
    x.onabort = () => rej(Object.assign(new Error('Cancelled'), { name: 'AbortError' }));
    x.send(j.mkdir ? null : j.file);
  });
}

async function upRun() {
  UP.running = true;
  while (UP.i < UP.jobs.length && !UP.cancel) {
    const j = UP.jobs[UP.i++];
    UP.name = j.rel; UP.cur = 0; upDraw();
    try { await upSend(j); if (!j.mkdir) UP.ok++; }
    catch (err) {
      if (err.name === 'AbortError') break;
      UP.failed.push(`${j.rel}: ${err.message}`);
      if (err.fatal) break;
    }
    UP.done += j.size; UP.cur = 0; upSample();
  }
  UP.running = false; UP.xhr = null;
  upDraw();
  window.dispatchEvent(new CustomEvent('pimon:copied'));
  if (UP.failed.length) toast(UP.failed[0] + (UP.failed.length > 1 ? ` (+${UP.failed.length - 1} more)` : ''), true);
  UP.hideT = setTimeout(() => $('#xfer')?.classList.add('hidden'), UP.failed.length || UP.cancel ? 8000 : 4000);
}

function upSample() {
  const now = performance.now(), s = UP.samples;
  s.push([now, UP.done + UP.cur]);
  while (s.length > 2 && now - s[0][0] > 4000) s.shift();
}
function upSpeed() {
  const s = UP.samples; if (s.length < 2) return 0;
  const [t0, b0] = s[0], [t1, b1] = s[s.length - 1];
  return t1 - t0 > 300 ? ((b1 - b0) / (t1 - t0)) * 1000 : 0;
}

function upDraw() {
  if (UP.raf) return;
  UP.raf = requestAnimationFrame(() => {
    UP.raf = 0;
    const el = $('#xfer'); if (!el) return;
    el.classList.remove('hidden');
    const sofar = UP.done + UP.cur, p = UP.total ? (sofar / UP.total) * 100 : (UP.i / Math.max(1, UP.jobs.length)) * 100;
    const nf = UP.nfiles, plural = n => `${n} file${n === 1 ? '' : 's'}`;
    const where = UP.dest ? ` to ${UP.dest}` : '';
    if (UP.running) {
      const sp = upSpeed(), left = sp > 0 ? Math.ceil((UP.total - sofar) / sp) : 0;
      const fileNo = Math.min(UP.jobs.slice(0, UP.i).filter(j => !j.mkdir).length, nf);
      el.className = 'xfer';
      setHTML(el, `<div class="xf-h">${ic('i-upload')}<b>Copying to this Pi</b><button class="btn icon ghost" data-x title="Cancel">${ic('i-x')}</button></div>
        <div class="xf-n" title="${esc(UP.name)}">${esc(UP.name)}</div>
        <div class="bar"><i style="width:${p.toFixed(1)}%"></i></div>
        <div class="xf-s"><span>${fmtBytes(sofar)} of ${fmtBytes(UP.total)}</span><span>${sp ? fmtRate(sp) : '…'}</span></div>
        <div class="xf-s"><span>${nf > 1 ? `File ${fileNo} of ${nf}` : Math.round(p) + '%'}</span><span>${sp ? (left ? fmtDur(left) + ' left' : 'almost done') : ''}</span></div>`);
    } else {
      const bad = UP.failed.length, cls = bad ? 'bad' : UP.cancel ? 'warn' : 'ok';
      el.className = 'xfer ' + cls;
      const head = UP.cancel ? 'Cancelled' : bad && !UP.ok ? 'Copy failed' : 'Copied ' + plural(UP.ok);
      const sub = [UP.cancel ? `${plural(UP.ok)} copied` : '', bad ? `${bad} failed` : '', UP.skipped ? `${UP.skipped} hidden skipped` : ''].filter(Boolean).join(' · ');
      setHTML(el, `<div class="xf-h">${ic(bad || UP.cancel ? 'i-x' : 'i-check')}<b>${esc(head)}</b><button class="btn icon ghost" data-x title="Close">${ic('i-x')}</button></div>
        <div class="xf-n" title="${esc(UP.dest)}">${esc(where ? UP.dest : fmtBytes(UP.done))}</div>${sub ? `<div class="xf-s"><span>${esc(sub)}</span></div>` : ''}`);
    }
  });
}
document.addEventListener('click', ev => {
  if (!ev.target.closest('#xfer [data-x]')) return;
  if (UP.running) { UP.cancel = true; UP.xhr?.abort(); }
  else $('#xfer').classList.add('hidden');
});

// ----- pins (stored on the server, shared by every device) -----
let PINS = null;
const isPinned = p => !!PINS?.some(x => x.path === p);
async function loadPins() { try { PINS = (await api('GET', '/api/files/pins')).pins || []; } catch (e) { PINS = PINS || []; } return PINS; }
async function togglePin(p) {
  const was = isPinned(p);
  const paths = (PINS || []).map(x => x.path).filter(x => x !== p);
  if (!was) paths.push(p);
  try { PINS = (await api('PUT', '/api/files/pins', { pins: paths })).pins; toast(`${was ? 'Unpinned' : 'Pinned'} ${p === '/' ? '/' : p.slice(p.lastIndexOf('/') + 1)}`); }
  catch (err) { toast(err.message, true); }
  window.dispatchEvent(new CustomEvent('pimon:pins'));
}

PAGES['/files'] = view => {
  const st = { dir: '/', ents: [], q: '', hidden: localStorage.getItem('pimon.hidden') === '1', sort: 'name', desc: false, sel: null, ctl: null, req: 0 };
  view.innerHTML = `
  <div class="head"><div><h1>${ic('i-folder')}Files</h1><div class="sub" id="f-sub">This machine's files</div></div>
    <div class="toolbar">
      ${S.me?.upload ? `<button class="btn" id="f-up" title="Copy files from this device into the current folder (or drag them onto the list)">${ic('i-upload')}<span>Upload</span></button><input type="file" id="f-upin" multiple hidden>` : ''}
      <button class="btn tog${st.hidden ? ' on' : ''}" id="f-hid" title="Show files starting with a dot">${ic('i-eye')}<span>Hidden</span></button>
      <label class="search">${ic('i-search')}<input id="f-q" placeholder="Filter, or type /path" autocomplete="off" spellcheck="false"></label>
    </div></div>
  <div class="fx">
    <div class="fx-col">
    <div class="card fx-pins hidden" id="f-pins"></div>
    <div class="card fx-list">
      <div class="fx-drop" id="f-drop"></div>
      <div class="crumbs" id="f-crumbs"></div>
      <div class="tscroll"><table class="t ft"><thead><tr>
        <th class="sort" data-s="name">Name</th><th class="sort num" data-s="size">Size</th><th class="sort num hide-sm" data-s="mtime" data-drop="2">Modified</th><th class="hide-sm" data-drop="1">Mode</th><th></th>
      </tr></thead><tbody id="f-rows"></tbody></table></div>
      <div class="empty hidden" id="f-empty"></div>
    </div>
    </div>
    <div class="fx-scrim" id="f-scrim"></div>
    <div class="card fx-prev idle" id="f-prev" role="dialog" aria-label="Preview"></div>
  </div>`;
  const prev = $('#f-prev');
  // On narrow screens the preview is a popup (see .fx-prev in app.css): pv-open shows
  // its backdrop and pv-lock keeps the page behind it from scrolling.
  const popup = on => { view.querySelector('.fx').classList.toggle('pv-open', on); document.documentElement.classList.toggle('pv-lock', on); };
  const placeholder = () => {
    st.ctl?.abort(); st.sel = null;
    prev.classList.add('idle'); popup(false);
    prev.innerHTML = `<div class="ph">${ic('i-eye')}<div>Select a file to preview it here</div></div>`;
    markSel();
  };
  const markSel = () => {
    $('#f-rows').querySelectorAll('tr').forEach(tr => tr.classList.toggle('sel', st.sel != null && pjoin(st.dir, tr.dataset.n) === st.sel));
    $('#f-pins').querySelectorAll('.pin').forEach(el => { const x = PINS?.[el.dataset.i]; el.classList.toggle('on', !!x && (x.path === st.sel || (x.entry?.kind === 'd' && x.path === st.dir))); });
  };
  const renderPins = () => {
    const box = $('#f-pins'), ps = PINS || [];
    box.classList.toggle('hidden', !ps.length);
    if (!ps.length) { box.innerHTML = ''; return; }
    box.innerHTML = `<div class="card-h"><h2>${ic('i-pin')}Pinned</h2><span class="right">${ps.length}</span></div><div class="pins">${ps.map((x, i) => {
      const e = x.entry || { name: x.path.slice(x.path.lastIndexOf('/') + 1) || '/', kind: 'f' };
      return `<div class="pin${x.missing ? ' miss' : ''}" data-i="${i}"><button class="pin-b" data-i="${i}" title="${esc(x.path)}${x.missing ? ' (missing)' : ''}">${x.entry ? ficon(e) : ic('i-file')}<span><b>${esc(e.name)}</b><small>${esc(x.missing ? 'missing' : pdir(x.path))}</small></span></button><button class="btn icon ghost pin-x" data-u="${i}" title="Unpin">${ic('i-x')}</button></div>`;
    }).join('')}</div>`;
    markSel();
  };
  const visible = () => {
    const q = st.q.startsWith('/') ? '' : st.q.toLowerCase();
    let es = st.ents.filter(e => (st.hidden || !e.name.startsWith('.')) && (!q || e.name.toLowerCase().includes(q)));
    const f = st.sort === 'name' ? (a, b) => a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: 'base' }) : (a, b) => a[st.sort] - b[st.sort] || a.name.localeCompare(b.name);
    es.sort((a, b) => (b.kind === 'd') - (a.kind === 'd') || (st.desc ? -f(a, b) : f(a, b)));
    return es;
  };
  const render = () => {
    const es = visible();
    $('#f-rows').innerHTML = es.map(e => {
      const lk = e.link != null ? `<span class="lk${e.broken ? ' bad' : ''}">→ ${esc(e.link)}</span>` : '';
      return `<tr data-n="${esc(e.name)}"${e.name.startsWith('.') ? ' class="dim"' : ''}>
        <td><div class="nm">${ficon(e)}<div><b>${esc(e.name)}</b>${lk}</div></div></td>
        <td class="num muted">${e.kind === 'f' ? fmtBytes(e.size) : '—'}</td>
        <td class="num muted hide-sm">${fmtDate(e.mtime)}</td>
        <td class="hide-sm"><span class="mono faint">${esc(e.mode)}</span></td>
        <td class="kb"><button class="btn icon ghost" data-m title="Actions">${ic('i-dots')}</button></td></tr>`;
    }).join('');
    const hid = st.ents.length - st.ents.filter(e => !e.name.startsWith('.')).length;
    const empty = $('#f-empty');
    if (!empty.dataset.err) { empty.classList.toggle('hidden', es.length > 0); setText(empty, st.ents.length ? 'Nothing matches' : 'This folder is empty'); }
    view.querySelectorAll('th.sort').forEach(th => { th.innerHTML = th.textContent.replace(/[↑↓]/g, '') + (th.dataset.s === st.sort ? `<span class="ar">${st.desc ? '↓' : '↑'}</span>` : ''); });
    const dirs = st.ents.filter(e => e.kind === 'd').length;
    setText($('#f-sub'), `${dirs} folder${dirs === 1 ? '' : 's'} · ${st.ents.length - dirs} file${st.ents.length - dirs === 1 ? '' : 's'}${!st.hidden && hid ? ` · ${hid} hidden` : ''}${st.truncated ? ' · showing first 10000' : ''}`);
    markSel();
  };
  const crumbs = () => {
    const parts = st.dir.split('/').filter(Boolean);
    let acc = '';
    $('#f-crumbs').innerHTML = `<button class="btn icon" data-p="${esc(pdir(st.dir))}" title="Up"${st.dir === '/' ? ' disabled' : ''}>${ic('i-up')}</button><button class="c" data-p="/">/</button>`
      + parts.map((p, i) => { acc += '/' + p; return (i ? '<span class="sep">/</span>' : '') + `<button class="c" data-p="${esc(acc)}" title="${esc(acc)}">${esc(p)}</button>`; }).join('');
  };
  const load = async (dir, push, select) => {
    const id = ++st.req;
    try {
      const j = await api('GET', '/api/files/list?path=' + encodeURIComponent(dir));
      if (id !== st.req) return;
      st.dir = j.path; st.ents = j.entries || []; st.truncated = j.truncated;
      const empty = $('#f-empty'); delete empty.dataset.err;
      const url = '/files' + (st.dir === '/' ? '' : '?p=' + encodeURIComponent(st.dir));
      if (push) history.pushState(null, '', url); else history.replaceState(null, '', url + (select ? (url.includes('?') ? '&' : '?') + 'f=' + encodeURIComponent(select) : ''));
      if (st.q) { st.q = ''; $('#f-q').value = ''; }
      crumbs(); render();
      const e = select && st.ents.find(x => x.name === select);
      if (e) { preview(e); $('#f-rows').querySelector(`tr[data-n="${CSS.escape(select)}"]`)?.scrollIntoView({ block: 'center' }); }
    } catch (err) {
      if (id !== st.req) return;
      if (err.status === 401) return route();
      if (dir !== st.dir && st.ents.length) return toast(`${dir}: ${err.message}`, true);
      st.dir = dir; st.ents = []; crumbs(); render();
      const empty = $('#f-empty'); empty.dataset.err = '1'; empty.classList.remove('hidden'); setText(empty, err.message);
    }
  };
  const full = e => pjoin(st.dir, e.name);
  const pinBtn = p => `${ic('i-pin')}<span>${isPinned(p) ? 'Unpin' : 'Pin'}</span>`;
  const preview = async (e, p = full(e)) => {
    st.ctl?.abort();
    const ctl = st.ctl = new AbortController();
    st.sel = p; markSel();
    prev.classList.remove('idle'); popup(true);
    prev.innerHTML = `<div class="pv-h"><div class="ico">${ficon(e)}</div><div class="t"><b title="${esc(e.name)}">${esc(e.name)}</b><span>${e.kind === 'f' ? fmtBytes(e.size) : e.kind === 'd' ? 'Folder' : 'Special file'}${e.link != null ? ' · symlink' : ''}</span></div>
        <button class="btn icon ghost fx-close" title="Close">${ic('i-x')}</button></div>
      <div class="pv-acts">${e.kind !== 'o' ? `<button class="btn" data-a="dl">${ic('i-download')}<span>Download${e.kind === 'd' ? ' .zip' : ''}</span></button>` : ''}<button class="btn" data-a="cp">${ic('i-copy')}<span>Copy</span></button><button class="btn" data-a="sh">${ic('i-share')}<span>Share</span></button><button class="btn" data-a="pin" id="f-pinb">${pinBtn(p)}</button></div>
      <dl class="kv pv-meta" id="f-meta"><dt>Path</dt><dd class="mono" title="${esc(p)}">${esc(p)}</dd></dl>
      <div class="pv-body" id="f-pv"><div class="empty">Loading…</div></div>`;
    prev.scrollTop = 0;
    prev.querySelector('.fx-close').onclick = placeholder;
    prev.querySelector('.pv-acts').onclick = ev => { const b = ev.target.closest('button'); if (b) act(b.dataset.a, e, p); };
    let info = {};
    try {
      info = await api('GET', '/api/files/stat?path=' + encodeURIComponent(p));
      if (ctl.signal.aborted) return;
      const en = info.entry || e;
      setHTML($('#f-meta'), `<dt>Path</dt><dd class="mono" title="${esc(p)}">${esc(p)}</dd>${e.link != null ? `<dt>Target</dt><dd class="mono" title="${esc(e.link)}">${esc(e.link)}</dd>` : ''}
        ${en.kind === 'f' ? `<dt>Size</dt><dd>${fmtBytes(en.size)}${en.size >= 1024 ? ` <span class="faint">(${en.size.toLocaleString()} B)</span>` : ''}</dd>` : ''}
        <dt>Modified</dt><dd>${en.mtime ? new Date(en.mtime * 1000).toLocaleString() : '—'}</dd>
        <dt>Mode</dt><dd class="mono">${esc(en.mode)}</dd>${info.owner ? `<dt>Owner</dt><dd>${esc(info.owner)}:${esc(info.group)}</dd>` : ''}
        ${en.kind === 'f' ? `<dt>Type</dt><dd class="mono">${esc(info.mime)}</dd>` : ''}`);
    } catch (err) { if (err.status === 401) return route(); }
    const body = $('#f-pv');
    try { await renderPreview(body, p, e, info, ctl.signal); }
    catch (err) { if (!ctl.signal.aborted && body.isConnected) body.innerHTML = `<div class="empty">${esc(err.name === 'NetworkError' ? 'Preview failed' : err.message || 'Preview failed')}</div>`; }
    const op = body.querySelector('[data-open]');
    if (op) op.onclick = () => { if (matchMedia('(max-width: 1199px)').matches) placeholder(); load(p, true); };
  };
  const act = (a, e, p = full(e)) => {
    if (a === 'view') return preview(e, p);
    if (a === 'pin') return togglePin(p);
    if (a === 'dl') return fileDownload(p, e);
    if (a === 'cp') return fileCopy(p, e);
    if (a === 'sh') return fileShare(p, e);
  };
  $('#f-rows').onclick = ev => {
    const tr = ev.target.closest('tr'); if (!tr) return;
    const e = st.ents.find(x => x.name === tr.dataset.n); if (!e) return;
    const mb = ev.target.closest('[data-m]');
    if (mb) {
      const items = [['view', 'i-eye', 'View', () => act('view', e)]];
      if (e.kind !== 'o') items.push(['dl', 'i-download', e.kind === 'd' ? 'Download as .zip' : 'Download', () => act('dl', e)]);
      items.push(['cp', 'i-copy', e.kind === 'f' ? 'Copy' : 'Copy path', () => act('cp', e)], ['sh', 'i-share', 'Share', () => act('sh', e)],
        ['pin', 'i-pin', isPinned(full(e)) ? 'Unpin' : 'Pin', () => act('pin', e)]);
      return openMenu(mb, e.name, items);
    }
    if (e.kind === 'd') load(full(e), true); else preview(e);
  };
  $('#f-scrim').onclick = placeholder;
  $('#f-crumbs').onclick = ev => { const b = ev.target.closest('[data-p]'); if (b && !b.disabled) load(b.dataset.p, true); };
  view.querySelector('thead').onclick = ev => {
    const th = ev.target.closest('th.sort'); if (!th) return;
    if (st.sort === th.dataset.s) st.desc = !st.desc; else { st.sort = th.dataset.s; st.desc = st.sort !== 'name'; }
    render();
  };
  $('#f-hid').onclick = ev => { st.hidden = !st.hidden; ev.currentTarget.classList.toggle('on', st.hidden); localStorage.setItem('pimon.hidden', st.hidden ? '1' : '0'); render(); };
  $('#f-q').oninput = ev => { st.q = ev.target.value.trim(); render(); };
  $('#f-q').onkeydown = ev => {
    if (ev.key !== 'Enter' || !st.q.startsWith('/')) return;
    const p = st.q.replace(/\/+$/, '') || '/';
    api('GET', '/api/files/stat?path=' + encodeURIComponent(p)).then(j => {
      if (j.entry?.kind === 'd') load(p, true); else load(pdir(p), true, p.slice(p.lastIndexOf('/') + 1));
    }).catch(err => toast(`${p}: ${err.message}`, true));
  };
  $('#f-pins').onclick = ev => {
    const u = ev.target.closest('[data-u]');
    if (u) return togglePin(PINS[u.dataset.u].path);
    const b = ev.target.closest('.pin-b'); if (!b) return;
    const x = PINS[b.dataset.i]; if (!x) return;
    if (x.missing) return toast(`${x.path} no longer exists`, true);
    if (x.entry.kind === 'd') load(x.path, true); else preview(x.entry, x.path);
  };
  const onPins = () => {
    renderPins();
    const pb = $('#f-pinb'); if (pb && st.sel != null) pb.innerHTML = pinBtn(st.sel);
  };
  const refresh = async () => {
    const dir = st.dir;
    try { const j = await api('GET', '/api/files/list?path=' + encodeURIComponent(dir)); if (dir === st.dir) { st.ents = j.entries || []; st.truncated = j.truncated; render(); } } catch (e) {}
    await loadPins(); renderPins();
  };
  window.addEventListener('pimon:pins', onPins);
  window.addEventListener('pimon:copied', refresh);

  // drag files/folders from this device onto the list (or onto a folder row)
  const card = view.querySelector('.fx-list'), drop = $('#f-drop');
  let dropDir = null, dropT = 0;
  const dropOff = () => { card.classList.remove('drop'); card.querySelector('tr.dropin')?.classList.remove('dropin'); dropDir = null; };
  card.addEventListener('dragover', ev => {
    if (!isFileDrag(ev)) return;
    ev.preventDefault();
    ev.dataTransfer.dropEffect = S.me?.upload ? 'copy' : 'none';
    const tr = ev.target.closest('#f-rows tr'), e = tr && st.ents.find(x => x.name === tr.dataset.n);
    const into = e && e.kind === 'd' && !e.name.startsWith('.') ? full(e) : st.dir;
    if (into !== dropDir || !card.classList.contains('drop')) {
      card.querySelector('tr.dropin')?.classList.remove('dropin');
      if (into !== st.dir) tr.classList.add('dropin');
      dropDir = into; card.classList.add('drop');
      drop.innerHTML = S.me?.upload ? `${ic('i-upload')}<div>Drop to copy into <b>${esc(into)}</b></div>` : `${ic('i-x')}<div>Copying files to this machine is disabled</div>`;
    }
    clearTimeout(dropT); dropT = setTimeout(dropOff, 200);
  });
  card.addEventListener('drop', ev => {
    if (!isFileDrag(ev)) return;
    ev.preventDefault();
    const into = dropDir || st.dir;
    clearTimeout(dropT); dropOff();
    if (!S.me?.upload) return toast('Copying files to this machine is disabled', true);
    collectDrop(ev.dataTransfer).then(r => upEnqueue(into, r.list, r.skipped)).catch(err => toast(err.message, true));
  });
  if (S.me?.upload) {
    $('#f-up').onclick = () => $('#f-upin').click();
    $('#f-upin').onchange = ev => {
      const fs = [...ev.target.files].map(f => ({ rel: f.name, file: f, size: f.size }));
      ev.target.value = '';
      upEnqueue(st.dir, fs);
    };
  }

  const onKey = ev => { if (ev.key === 'Escape' && !menuEl && st.sel != null) placeholder(); };
  document.addEventListener('keydown', onKey);
  const qs = new URLSearchParams(location.search);
  placeholder();
  renderPins();
  loadPins().then(renderPins);
  load(qs.get('p') || '/', false, qs.get('f'));
  return { topics: [], leave() {
    st.ctl?.abort(); clearTimeout(dropT); popup(false);
    document.removeEventListener('keydown', onKey);
    window.removeEventListener('pimon:pins', onPins);
    window.removeEventListener('pimon:copied', refresh);
  } };
};

// ---------- settings ----------
const ACCENTS = ['#4c8dff', '#22c55e', '#f59e0b', '#ef4444', '#c51a4a', '#a855f7', '#06b6d4', '#e7e8ea'];
const BGS = ['#0e0f11', '#000000', '#15171c', '#0f1720', '#1a1614', '#f6f6f4', '#ffffff'];
PAGES['/settings'] = view => {
  let cur = { ...S.theme };
  view.innerHTML = `
  <div class="head"><div><h1>${ic('i-gear')}Settings</h1><div class="sub">Saved on the server — applies to every device</div></div></div>
  <div class="grid">
    <div class="card">
      <div class="card-h"><h2>Appearance</h2></div>
      <div class="set-row"><div>Accent color<div class="d">Charts, highlights, active items</div></div>
        <div class="swatches" id="st-acc">${ACCENTS.map(c => `<button class="sw" data-c="${c}" style="background:${c}" title="${c}"></button>`).join('')}
          <label class="picker"><input type="color" id="st-accp"><input type="text" id="st-acct" maxlength="7" spellcheck="false"></label></div></div>
      <div class="set-row"><div>Background color<div class="d">Surfaces and text adapt automatically</div></div>
        <div class="swatches" id="st-bg">${BGS.map(c => `<button class="sw" data-c="${c}" style="background:${c}" title="${c}"></button>`).join('')}
          <label class="picker"><input type="color" id="st-bgp"><input type="text" id="st-bgt" maxlength="7" spellcheck="false"></label></div></div>
      <div class="set-row"><div></div><div class="toolbar"><button class="btn primary" id="st-save">Save</button><button class="btn" id="st-reset">Reset to default</button><span class="muted" id="st-msg"></span></div></div>
    </div>
    <div class="card">
      <div class="card-h"><h2>Session</h2></div>
      <div class="set-row"><div>Access<div class="d">LAN is trusted; tailnet requires login</div></div>
        <div class="toolbar"><span class="badge ${S.me?.net === 'tailscale' ? 'acc' : 'ok'}">${S.me?.net === 'tailscale' ? 'via Tailscale · signed in' : 'via LAN · no login needed'}</span>
        ${S.me?.net === 'tailscale' ? `<button class="btn" id="st-logout">${ic('i-logout')}<span>Sign out</span></button>` : ''}</div></div>
      <div class="set-row"><div>Version</div><div class="muted mono">PiMon ${esc(S.me?.version || '')}</div></div>
    </div>
  </div>`;
  const sync = () => {
    applyTheme(cur);
    $('#st-accp').value = cur.accent; $('#st-acct').value = cur.accent;
    $('#st-bgp').value = cur.bg; $('#st-bgt').value = cur.bg;
    document.querySelectorAll('#st-acc .sw').forEach(b => b.classList.toggle('on', b.dataset.c === cur.accent));
    document.querySelectorAll('#st-bg .sw').forEach(b => b.classList.toggle('on', b.dataset.c === cur.bg));
  };
  const set = (k, v) => { v = v.toLowerCase(); if (/^#[0-9a-f]{6}$/.test(v)) { cur[k] = v; sync(); } };
  $('#st-acc').onclick = e => { const b = e.target.closest('.sw'); if (b) set('accent', b.dataset.c); };
  $('#st-bg').onclick = e => { const b = e.target.closest('.sw'); if (b) set('bg', b.dataset.c); };
  $('#st-accp').oninput = e => set('accent', e.target.value);
  $('#st-bgp').oninput = e => set('bg', e.target.value);
  $('#st-acct').onchange = e => set('accent', e.target.value.startsWith('#') ? e.target.value : '#' + e.target.value);
  $('#st-bgt').onchange = e => set('bg', e.target.value.startsWith('#') ? e.target.value : '#' + e.target.value);
  $('#st-reset').onclick = () => { cur = { accent: ACCENTS[0], bg: BGS[0] }; sync(); };
  $('#st-save').onclick = async () => {
    try { const r = await api('PUT', '/api/settings', cur); S.theme = { accent: r.accent, bg: r.bg }; toast('Settings saved'); }
    catch (e) { toast(e.message, true); }
  };
  const lo = $('#st-logout');
  if (lo) lo.onclick = async () => { await api('POST', '/api/logout').catch(() => {}); S.me.authed = false; route(); };
  sync();
  return {
    topics: [],
    leave() { applyTheme(S.theme); },
  };
};

// ---------- login ----------
function loginPage() {
  $('#root').innerHTML = `<div class="login"><div class="card">
    <div class="hero"><div class="pi">${logo('raspberrypi')}</div><div><b style="font-size:16px">PiMon</b><div class="muted" style="font-size:12.5px">${ic('i-lock', 'i')} Tailnet access</div></div></div>
    <h1>Sign in</h1><div class="muted" style="font-size:13px">You're connecting over Tailscale, so a login is required.</div>
    <form id="lf">
      <label class="field"><span class="label">ID</span><input type="text" name="user" autocomplete="username" autocapitalize="off" required autofocus></label>
      <label class="field"><span class="label">Password</span><input type="password" name="pass" autocomplete="current-password" required></label>
      <div class="err" id="lerr"></div>
      <button class="btn primary" type="submit">Sign in</button>
    </form></div></div>`;
  $('#lf').onsubmit = async e => {
    e.preventDefault();
    const f = new FormData(e.target), btn = e.target.querySelector('button');
    btn.disabled = true; setText($('#lerr'), '');
    try {
      await api('POST', '/api/login', { user: f.get('user'), pass: f.get('pass') });
      S.me = await api('GET', '/api/me');
      await boot2();
    } catch (err) { setText($('#lerr'), err.message); btn.disabled = false; }
  };
}

// ---------- boot ----------
async function boot2() {
  try { const st = await api('GET', '/api/settings'); S.theme = st; applyTheme(st); } catch (e) {}
  $('#root').innerHTML = '';
  route();
}
(async function boot() {
  try { S.me = await api('GET', '/api/me'); } catch (e) { S.me = { authRequired: false, authed: true }; }
  try { const t = JSON.parse(localStorage.getItem('pimon.theme')); if (t) S.theme = t; } catch (e) {}
  if (S.me.authRequired && !S.me.authed) return loginPage();
  boot2();
})();
