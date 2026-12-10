'use strict';

const $ = (sel) => document.querySelector(sel);
const state = {
  view: 'phi',
  field: null,       // {sigma, phi, T, R, peak, grid, sigma1, sigma2}
  fieldKey: '',
  state: { sigma1: 1, sigma2: 1 },
  maxR: null,
  busy: false,
};

// ---------- formatting ----------
const fmt = (v, d = 4) => (Number.isFinite(v) ? v.toFixed(d) : '—');
const fmtSci = (v) => (Number.isFinite(v) ? v.toExponential(2) : '—');

function setPill(el, text, cls) {
  el.textContent = text;
  el.className = 'pill' + (cls ? ' ' + cls : '');
}

// ---------- api ----------
async function api(path, opts) {
  const res = await fetch(path, Object.assign({ headers: { 'Content-Type': 'application/json' } }, opts));
  let body = null;
  try { body = await res.json(); } catch (_) { /* ignore */ }
  return { ok: res.ok, status: res.status, body };
}

function setBusy(on) {
  state.busy = on;
  $('#busy').classList.toggle('hidden', !on);
  for (const id of ['#btnTrim', '#btnChase', '#btnReset']) $(id).disabled = on;
}

function showAlert(kind, title, detail) {
  const el = $('#alert');
  el.classList.remove('hidden', 'ok', 'reject', 'warn');
  el.classList.add(kind);
  el.innerHTML = '';
  const strong = document.createElement('strong');
  strong.textContent = title;
  el.appendChild(strong);
  if (detail) {
    const div = document.createElement('div');
    div.style.marginTop = '4px';
    div.textContent = detail;
    el.appendChild(div);
  }
}

function renderState() {
  const s = state.state;
  setPill($('#statePill'), `σ = (${fmt(s.sigma1, 3)}, ${fmt(s.sigma2, 3)})`);
  if (document.activeElement !== $('#s1')) $('#s1').value = trimNum(s.sigma1);
  if (document.activeElement !== $('#s2')) $('#s2').value = trimNum(s.sigma2);
  $('#s1').max = trimNum(s.sigma1);
  $('#s2').max = trimNum(s.sigma2);
  $('#maxR').textContent = state.maxR == null ? '—' : fmt(state.maxR, 4);
}

const trimNum = (v) => String(Math.round(v * 1e6) / 1e6);

// ---------- metrics ----------
let lastRejected = false;

function renderMetrics(res, rejected) {
  const fine = res.fine, coarse = res.coarse;
  lastRejected = !!rejected;
  const tag = $('#mFineTag');
  const isCandidate = rejected && fine && fine.sigma1 > 0 &&
    (Math.abs(fine.sigma1 - state.state.sigma1) > 1e-12 || Math.abs(fine.sigma2 - state.state.sigma2) > 1e-12);
  tag.classList.toggle('hidden', !isCandidate);
  if (isCandidate) tag.textContent = '候选 · 未落存';
  const set = (id, text, cls) => {
    const el = $(id);
    el.textContent = text;
    el.classList.remove('good', 'bad');
    if (cls) el.classList.add(cls);
  };
  if (fine && fine.sigma1 > 0 && Number.isFinite(fine.r)) {
    set('#mFineR', fmt(fine.r, 6));
    set('#mFinePeak', fmt(fine.peak, 6), fine.peak <= 0.5 ? 'good' : 'bad');
    set('#mFinePos', `(${fmt(fine.peakX, 3)}, ${fmt(fine.peakY, 3)})`);
    set('#mFineEnergy', fmtSci(fine.energyErr));
  }
  if (coarse && coarse.sigma1 > 0 && Number.isFinite(coarse.r)) {
    set('#mCoarseR', fmt(coarse.r, 6));
    set('#mCoarsePeak', fmt(coarse.peak, 6));
  }
  $('#elapsed').textContent = res.elapsedMs != null
    ? `本次耗时 ${fmt(res.elapsedMs / 1000, 3)} s · 预算 2.000 s`
    : '—';
}

// ---------- field loading ----------
async function loadField(force) {
  const grid = state.view === 'temp' ? 64 : 64;
  const key = `${grid}|${state.state.sigma1}|${state.state.sigma2}|${state.view === 'sigma' ? 's' : ''}`;
  if (!force && state.fieldKey === key && state.field) { draw(); return; }
  const { ok, body } = await api(`/api/field?grid=${grid}`);
  if (!ok || !body) return;
  state.field = body;
  state.fieldKey = key;
  draw();
}

// ---------- colour maps ----------
function ramp(t, stops) {
  t = Math.max(0, Math.min(1, t));
  for (let i = 1; i < stops.length; i++) {
    if (t <= stops[i][0]) {
      const [p0, c0] = stops[i - 1], [p1, c1] = stops[i];
      const u = (t - p0) / (p1 - p0 || 1);
      return [
        c0[0] + (c1[0] - c0[0]) * u,
        c0[1] + (c1[1] - c0[1]) * u,
        c0[2] + (c1[2] - c0[2]) * u,
      ];
    }
  }
  return stops[stops.length - 1][1];
}

const MAP_PHI = [[0, [22, 31, 46]], [0.35, [38, 92, 120]], [0.7, [60, 190, 170]], [1, [214, 248, 236]]];
const MAP_T = [[0, [13, 18, 26]], [0.25, [30, 50, 78]], [0.5, [120, 96, 60]], [0.75, [242, 163, 60]], [1, [255, 240, 210]]];
const MAP_SIG = [[0, [30, 40, 54]], [0.05, [60, 92, 120]], [0.5, [70, 140, 130]], [1, [120, 190, 170]]];

function valueRange(field, arr) {
  let lo = Infinity, hi = -Infinity;
  for (let i = 0; i < arr.length; i++) {
    const v = arr[i];
    if (v < lo) lo = v;
    if (v > hi) hi = v;
  }
  if (!(hi > lo)) hi = lo + 1;
  return [lo, hi];
}

function paintMain() {
  const cv = $('#cvMain');
  const ctx = cv.getContext('2d');
  const f = state.field;
  const W = cv.width, H = cv.height;
  ctx.clearRect(0, 0, W, H);
  if (!f) return;
  const N = f.grid;
  const img = ctx.createImageData(W, H);

  let arr = f.phi, map = MAP_PHI, caption = '';
  if (state.view === 'temp') { arr = f.T; map = MAP_T; }
  if (state.view === 'sigma') { arr = f.sigma; map = MAP_SIG; }
  const [lo, hi] = valueRange(f, arr);

  for (let py = 0; py < H; py++) {
    const j = Math.min(N - 1, Math.floor((py * N) / H));
    for (let px = 0; px < W; px++) {
      const i = Math.min(N - 1, Math.floor((px * N) / W));
      const v = arr[j * N + i];
      const t = (v - lo) / (hi - lo);
      const [r, g, b] = ramp(t, map);
      const k = (py * W + px) * 4;
      img.data[k] = r; img.data[k + 1] = g; img.data[k + 2] = b; img.data[k + 3] = 255;
    }
  }
  ctx.putImageData(img, 0, 0);

  // band outlines
  ctx.strokeStyle = 'rgba(220,235,250,.55)';
  ctx.lineWidth = Math.max(1, W / 400);
  ctx.setLineDash([5, 4]);
  const rect = (x0, y0, x1, y1) => {
    ctx.strokeRect(x0 * W, y0 * H, (x1 - x0) * W, (y1 - y0) * H);
  };
  ctx.beginPath();
  ctx.strokeStyle = 'rgba(242,163,60,.85)';
  rect(0.25, 0, 0.375, 0.75);
  ctx.strokeStyle = 'rgba(54,194,165,.85)';
  rect(0.625, 0.25, 0.75, 1);
  ctx.setLineDash([]);

  // contacts
  ctx.fillStyle = 'rgba(220,235,250,.85)';
  ctx.fillRect(0, 0, 3, H);
  ctx.fillStyle = 'rgba(120,140,160,.85)';
  ctx.fillRect(W - 3, 0, 3, H);

  // hot spot marker
  if (state.view === 'temp' && f.T) {
    const [tlo, thi] = valueRange(f, f.T);
    let idx = 0;
    for (let i = 1; i < f.T.length; i++) if (f.T[i] > f.T[idx]) idx = i;
    const cx = ((idx % N) + 0.5) / N * W;
    const cy = (Math.floor(idx / N) + 0.5) / N * H;
    ctx.beginPath();
    ctx.arc(cx, cy, Math.max(5, W / 70), 0, Math.PI * 2);
    ctx.strokeStyle = 'rgba(255,255,255,.9)';
    ctx.lineWidth = 1.6;
    ctx.stroke();
    ctx.fillStyle = 'rgba(12,16,22,.75)';
    ctx.font = `${Math.max(10, W / 46)}px ui-monospace, monospace`;
    ctx.fillText(`Tmax ${thi.toFixed(4)}`, Math.min(W - 100, cx + 10), Math.max(16, cy - 10));
  }

  if (state.view === 'phi') caption = `φ ∈ [${lo.toFixed(3)}, ${hi.toFixed(3)}] · R = ${f.R.toFixed(4)}`;
  else if (state.view === 'temp') caption = `T ∈ [${lo.toFixed(4)}, ${hi.toFixed(4)}] · 峰温 ${f.peak.toFixed(4)}`;
  else caption = `σ ∈ {base 1, band1 ${f.sigma1.toFixed(3)}, band2 ${f.sigma2.toFixed(3)}}`;
  $('#capMain').textContent = caption;
}

function paintTrace() {
  const cv = $('#cvTrace');
  const ctx = cv.getContext('2d');
  const W = cv.width, H = cv.height;
  ctx.clearRect(0, 0, W, H);
  const f = state.field;
  if (!f) return;
  const arr = state.view === 'temp' ? f.T : state.view === 'sigma' ? f.sigma : f.phi;
  const N = f.grid;
  const [lo, hi] = valueRange(f, arr);
  const pad = 16;
  const plotW = W - pad * 2, plotH = H - pad * 2;

  // mid-row (y = 0.5) profile
  const j = Math.floor(N / 2);
  ctx.strokeStyle = 'rgba(54,194,165,.95)';
  ctx.lineWidth = 1.8;
  ctx.beginPath();
  for (let i = 0; i < N; i++) {
    const v = arr[j * N + i];
    const x = pad + (i / (N - 1)) * plotW;
    const y = pad + plotH - ((v - lo) / (hi - lo)) * plotH;
    i === 0 ? ctx.moveTo(x, y) : ctx.lineTo(x, y);
  }
  ctx.stroke();

  // vertical profile at the x of band 1 centre
  const i2 = Math.floor(N * 0.3125);
  ctx.strokeStyle = 'rgba(242,163,60,.8)';
  ctx.lineWidth = 1.4;
  ctx.setLineDash([4, 3]);
  ctx.beginPath();
  for (let jj = 0; jj < N; jj++) {
    const v = arr[jj * N + i2];
    const x = pad + (jj / (N - 1)) * plotW;
    const y = pad + plotH - ((v - lo) / (hi - lo)) * plotH;
    jj === 0 ? ctx.moveTo(x, y) : ctx.lineTo(x, y);
  }
  ctx.stroke();
  ctx.setLineDash([]);

  // axes
  ctx.strokeStyle = 'rgba(90,113,134,.55)';
  ctx.lineWidth = 1;
  ctx.strokeRect(pad, pad, plotW, plotH);

  ctx.fillStyle = 'rgba(125,143,163,.95)';
  ctx.font = '10px ui-monospace, monospace';
  ctx.fillText(`y=0.5 中线`, pad + 4, pad + 12);
  ctx.fillStyle = 'rgba(242,163,60,.95)';
  ctx.fillText(`x=0.3125 纵剖`, pad + 4, pad + 26);
  ctx.fillStyle = 'rgba(125,143,163,.8)';
  ctx.fillText(hi.toPrecision(5), pad + 4, pad + plotH - 6);
  ctx.fillText(lo.toPrecision(5), pad + 4, pad + plotH - 20);
}

function draw() { paintMain(); paintTrace(); }

// ---------- actions ----------
async function doTrim() {
  if (state.busy) return;
  const s1 = parseFloat($('#s1').value);
  const s2 = parseFloat($('#s2').value);
  if (!Number.isFinite(s1) || !Number.isFinite(s2)) {
    showAlert('reject', '输入无效', '请填写两条带的电导率。');
    return;
  }
  setBusy(true);
  try {
    const { ok, body } = await api('/api/trim', { method: 'POST', body: JSON.stringify({ sigma1: s1, sigma2: s2 }) });
    if (!body) throw new Error('空响应');
    renderMetrics(body, !body.accepted);
    if (body.accepted) {
      state.state = body.state;
      renderState();
      showAlert('ok', '已落存',
        `σ = (${fmt(body.state.sigma1, 3)}, ${fmt(body.state.sigma2, 3)}) · 细格 R = ${fmt(body.fine.r, 4)}, 峰温 = ${fmt(body.fine.peak, 4)}`);
      await loadField(true);
    } else {
      showAlert(rejectClass(body.code), rejectTitle(body.code), rejectDetail(body));
    }
  } catch (err) {
    showAlert('reject', '请求失败', String(err));
  } finally {
    setBusy(false);
    refreshState();
  }
}

async function doChase() {
  if (state.busy) return;
  const target = parseFloat($('#target').value);
  if (!Number.isFinite(target)) {
    showAlert('reject', '输入无效', '请填写追剪目标 R*。');
    return;
  }
  setBusy(true);
  try {
    const { body } = await api('/api/chase', { method: 'POST', body: JSON.stringify({ targetR: target }) });
    if (!body) throw new Error('空响应');
    renderMetrics(body, !body.accepted);
    if (body.accepted) {
      state.state = body.state;
      renderState();
      showAlert('ok', '追剪完成',
        `R* = ${fmt(target, 4)} → σ = (${fmt(body.state.sigma1, 4)}, ${fmt(body.state.sigma2, 4)}) · 细格 R = ${fmt(body.fine.r, 5)}, 峰温 = ${fmt(body.fine.peak, 4)}`);
      await loadField(true);
    } else {
      let detail = rejectDetail(body);
      if (body.code === 'overtemp' && body.fine) {
        detail = `最优解 σ = (${fmt(body.fine.sigma1, 4)}, ${fmt(body.fine.sigma2, 4)}) 的细格峰温为 ${fmt(body.fine.peak, 4)}，超过 0.5。`;
      }
      showAlert(rejectClass(body.code), rejectTitle(body.code), detail);
    }
  } catch (err) {
    showAlert('reject', '请求失败', String(err));
  } finally {
    setBusy(false);
    refreshState();
  }
}

async function doReset() {
  if (state.busy) return;
  setBusy(true);
  try {
    const { body } = await api('/api/reset', { method: 'POST' });
    if (body && body.accepted) {
      state.state = body.state;
      renderState();
      renderMetrics(body, false);
      showAlert('warn', '已重置', '两条带电导率恢复为 1，未写入态已清除。');
      await loadField(true);
    }
  } catch (err) {
    showAlert('reject', '请求失败', String(err));
  } finally {
    setBusy(false);
    refreshState();
  }
}

function rejectClass(code) {
  if (code === 'overtemp') return 'warn';
  return 'reject';
}
function rejectTitle(code) {
  switch (code) {
    case 'overtemp': return '超温拒收';
    case 'bounds': return '越界拒收';
    case 'no_solution': return '无解拒收';
    case 'timeout': return '超时拒收';
    case 'busy': return '忙';
    default: return '拒收';
  }
}
function rejectDetail(body) {
  const parts = [];
  if (body.message) parts.push(body.message);
  if (body.fine && body.fine.sigma1 > 0 && Number.isFinite(body.fine.r)) {
    parts.push(`细格 R = ${fmt(body.fine.r, 5)}，峰温 = ${fmt(body.fine.peak, 5)}`);
  }
  if (body.maxR) parts.push(`可达上限 R ≈ ${fmt(body.maxR, 4)}`);
  parts.push('原态未改动');
  return parts.join(' · ');
}

// ---------- state polling ----------
async function refreshState() {
  try {
    const { ok, body } = await api('/api/state');
    if (!ok || !body) throw new Error('bad');
    setPill($('#conn'), '已连接', '');
    const changed = body.state.sigma1 !== state.state.sigma1 || body.state.sigma2 !== state.state.sigma2;
    state.state = body.state;
    state.maxR = body.maxR;
    renderState();
    if (changed) {
      // A busy tab that missed a commit should show the committed sheet, not
      // a stale rejected candidate.
      lastRejected = false;
      $('\#mFineTag').classList.add('hidden');
      await loadField(true);
    } else if (!state.field) await loadField(false);
  } catch (_) {
    setPill($('#conn'), '离线', 'pill-muted');
  }
}

// ---------- wiring ----------
function init() {
  $('#btnTrim').addEventListener('click', doTrim);
  $('#btnChase').addEventListener('click', doChase);
  $('#btnReset').addEventListener('click', doReset);
  document.querySelectorAll('.tab').forEach((tab) => {
    tab.addEventListener('click', async () => {
      document.querySelectorAll('.tab').forEach((t) => t.classList.toggle('active', t === tab));
      state.view = tab.dataset.view;
      state.fieldKey = '';
      await loadField(false);
    });
  });
  window.addEventListener('resize', () => { if (state.field) draw(); });
  refreshState();
  setInterval(() => { if (!state.busy) refreshState(); }, 8000);
}

init();
