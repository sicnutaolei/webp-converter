'use strict';

const API = 'api/';
const $ = (id) => document.getElementById(id);

const METHOD_LABELS = ['0 · 最快', '1 · 很快', '2 · 快', '3 · 较快', '4 · 均衡', '5 · 较慢', '6 · 最佳'];

let state = {
  settings: null,
  job: null,
  roots: [],
  cpu: 4,
  version: '',
};

let lastLogKey = '';
let speedEma = 0;
let lastSample = { t: 0, n: 0 };
let lastJobId = 0;
let pickTarget = 'dir';
let pickCurrent = '';

/* ------------------------------ helpers ------------------------------ */

function fmtBytes(n) {
  if (n === null || n === undefined || isNaN(n)) return '—';
  if (n < 1024) return n + ' B';
  const units = ['KB', 'MB', 'GB', 'TB'];
  let v = n / 1024, i = 0;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return (v >= 100 ? v.toFixed(0) : v.toFixed(v >= 10 ? 1 : 2)) + ' ' + units[i];
}

function fmtDur(ms) {
  if (!isFinite(ms) || ms <= 0) return '';
  const s = Math.round(ms / 1000);
  if (s < 60) return s + ' 秒';
  const m = Math.floor(s / 60), rs = s % 60;
  if (m < 60) return m + ' 分' + (rs ? rs + ' 秒' : '');
  const h = Math.floor(m / 60);
  return h + ' 时' + (m % 60) + ' 分';
}

function fmtTime(ms) {
  const d = new Date(ms);
  return d.toTimeString().slice(0, 8);
}

function toast(msg, isErr) {
  const el = $('toast');
  el.textContent = msg;
  el.className = 'toast show' + (isErr ? ' err' : '');
  clearTimeout(toast._t);
  toast._t = setTimeout(() => { el.className = 'toast' + (isErr ? ' err' : ''); }, 3200);
}

async function api(path, opts) {
  const res = await fetch(API + path, Object.assign({
    headers: { 'Content-Type': 'application/json' },
  }, opts || {}));
  let data = null;
  try { data = await res.json(); } catch (e) { /* ignore */ }
  if (!res.ok) {
    throw new Error((data && data.error) || ('请求失败 (' + res.status + ')'));
  }
  return data;
}

/* ------------------------------ settings ------------------------------ */

function readSettings() {
  return {
    dir: $('dir').value.trim(),
    recursive: $('recursive').checked,
    quality: Number($('quality').value),
    method: Number($('method').value),
    lossless: $('lossless').checked,
    threads: Number($('threadsNum').value) || 1,
    sharpYuv: $('sharpYuv').checked,
    keepMetadata: $('keepMetadata').checked,
    overwrite: $('overwrite').checked,
    deleteOriginal: $('deleteOriginal').checked,
    preserveMtime: $('preserveMtime').checked,
    outputMode: document.querySelector('#outputMode button.active').dataset.mode,
    outputDir: $('outputDir').value.trim(),
    maxEdge: Number($('maxEdge').value),
    multiThreadPerImage: $('multiThreadPerImage').checked,
  };
}

function applySettings(s) {
  if (!s) return;
  $('dir').value = s.dir || '';
  $('recursive').checked = !!s.recursive;
  $('quality').value = s.quality;
  $('method').value = s.method;
  $('lossless').checked = !!s.lossless;
  $('threads').value = s.threads;
  $('threadsNum').value = s.threads;
  $('sharpYuv').checked = !!s.sharpYuv;
  $('keepMetadata').checked = !!s.keepMetadata;
  $('overwrite').checked = !!s.overwrite;
  $('deleteOriginal').checked = !!s.deleteOriginal;
  $('preserveMtime').checked = !!s.preserveMtime;
  $('outputDir').value = s.outputDir || '';
  $('maxEdge').value = s.maxEdge;
  setOutputMode(s.outputMode || 'same');
  $('multiThreadPerImage').checked = !!s.multiThreadPerImage;
  refreshLabels();
}

let saveTimer = null;
function saveSettings() {
  clearTimeout(saveTimer);
  saveTimer = setTimeout(async () => {
    try {
      const r = await api('settings', { method: 'POST', body: JSON.stringify(readSettings()) });
      if (r && r.settings) state.settings = r.settings;
    } catch (e) { /* 静默失败，下次再存 */ }
  }, 500);
}

function refreshLabels() {
  const q = Number($('quality').value);
  $('qualityVal').textContent = q;
  $('methodVal').textContent = METHOD_LABELS[Number($('method').value)];
  $('threadsVal').textContent = $('threadsNum').value;
  const me = Number($('maxEdge').value);
  $('maxEdgeVal').textContent = me === 0 ? '不缩放' : me + ' px';
  $('outDirField').hidden = document.querySelector('#outputMode button.active').dataset.mode !== 'custom';
}

function setOutputMode(mode) {
  document.querySelectorAll('#outputMode button').forEach((b) => {
    b.classList.toggle('active', b.dataset.mode === mode);
  });
  $('outDirField').hidden = mode !== 'custom';
}

/* ------------------------------ state poll ------------------------------ */

async function poll() {
  try {
    const s = await api('state');
    const first = !state.settings;
    state.settings = s.settings;
    state.job = s.job;
    state.roots = s.roots || [];
    state.cpu = s.cpu || 4;
    state.version = s.version || '';
    if (first) {
      applySettings(s.settings);
      setupCpu();
      renderRoots();
      $('cwebpInfo').textContent = s.cwebp || '';
      $('footVer').textContent = '版本 ' + state.version;
    }
    renderJob(s.job);
    renderLogs(s.job);
    renderStatus(s.job);
    updateButtons(s.job);
  } catch (e) {
    $('statusText').textContent = '连接失败';
  }
}

function setupCpu() {
  const cpu = state.cpu;
  const max = Math.max(1, Math.min(64, cpu * 4));
  $('threads').max = Math.min(32, max);
  $('threadsNum').max = max;
  $('cpuHint').textContent = 'CPU ' + cpu + ' 核';
  $('threadMax').textContent = String(Math.min(32, max));
  if (!$('threadsNum').value) {
    $('threads').value = Math.min(cpu, 32);
    $('threadsNum').value = Math.min(cpu, 32);
  }
}

function renderRoots() {
  const box = $('roots');
  box.innerHTML = '';
  state.roots.slice(0, 8).forEach((r) => {
    const chip = document.createElement('button');
    chip.type = 'button';
    chip.className = 'chip';
    const tagText = r.kind === 'authorized' ? '已授权' : r.kind === 'share' ? '共享' : r.kind === 'volume' ? '存储' : '应用';
    chip.innerHTML = '<span class="p"></span><span class="tag">' + tagText + '</span>';
    chip.querySelector('.p').textContent = r.path;
    chip.title = r.label || r.path;
    chip.addEventListener('click', () => {
      $('dir').value = r.path;
      saveSettings();
      checkDirNote();
    });
    box.appendChild(chip);
  });
  checkDirNote();
}

function checkDirNote() {
  const note = $('dirNote');
  if (!state.roots.length) {
    note.className = 'note err';
    note.textContent = '还没有可访问的目录。请到「应用设置 → 授权目录」中添加要转换的文件夹，然后回到本页刷新。';
    return;
  }
  note.className = 'note';
  note.textContent = '提示：只能访问已授权的目录。若看不到目标文件夹，请先在应用设置中授权。';
}

function renderStatus(job) {
  const pill = $('statusPill');
  const text = $('statusText');
  pill.className = 'status-pill';
  if (!job || job.state === 'idle') { text.textContent = '空闲'; return; }
  if (job.state === 'running') {
    pill.classList.add('running');
    text.textContent = job.phase === 'scanning' ? '扫描中' : job.phase === 'cancelling' ? '正在停止' : '转换中';
  } else if (job.state === 'done') {
    pill.classList.add('done'); text.textContent = '已完成';
  } else if (job.state === 'cancelled') {
    text.textContent = '已停止';
  } else if (job.state === 'failed') {
    pill.classList.add('failed'); text.textContent = '失败';
  }
}

function updateButtons(job) {
  const running = job && job.state === 'running';
  $('startBtn').disabled = running;
  $('startBtn').textContent = running ? '转换中…' : '开始转换';
  $('cancelBtn').hidden = !running;
  $('scanBtn').disabled = running;
  $('browseBtn').disabled = running;
  $('dir').disabled = running;
}

function renderJob(job) {
  const bar = $('barFill').parentElement;
  if (!job || job.state === 'idle') {
    $('progressSub').textContent = '等待开始';
    bar.classList.remove('indeterminate');
    $('barFill').style.width = '0%';
    ['stDone', 'stOk', 'stSkip', 'stFail'].forEach((id) => { $(id).textContent = '0'; });
    $('stTotal').textContent = '/ 0';
    $('stSpeed').textContent = '—';
    $('stEta').textContent = '';
    $('stSize').textContent = '—';
    $('stSaved').textContent = '';
    $('activeFiles').innerHTML = '';
    return;
  }

  const scanning = job.state === 'running' && job.phase === 'scanning';
  if (job.id !== lastJobId) {
    lastJobId = job.id;
    speedEma = 0;
    lastSample = { t: 0, n: 0 };
  }
  bar.classList.toggle('indeterminate', scanning);

  const processed = job.done + job.failed + job.skipped;
  const total = job.total || 0;
  const pct = total > 0 ? Math.min(100, (processed / total) * 100) : 0;
  if (!scanning) $('barFill').style.width = pct.toFixed(1) + '%';

  $('stDone').textContent = processed;
  $('stTotal').textContent = '/ ' + (scanning ? '扫描中' : total);
  $('stOk').textContent = job.done;
  $('stSkip').textContent = job.skipped;
  $('stFail').textContent = job.failed;

  // 速度与剩余时间
  const now = Date.now();
  if (job.state === 'running' && !scanning) {
    if (lastSample.t && now > lastSample.t && processed >= lastSample.n) {
      const inst = (processed - lastSample.n) / ((now - lastSample.t) / 1000);
      speedEma = speedEma ? speedEma * 0.6 + inst * 0.4 : inst;
    }
    lastSample = { t: now, n: processed };
  } else if (!job.state || job.state !== 'running') {
    speedEma = 0;
    lastSample = { t: 0, n: 0 };
  }

  if (job.state === 'running' && speedEma > 0.01) {
    $('stSpeed').textContent = speedEma.toFixed(1) + ' 张/秒';
    const remain = Math.max(0, total - processed);
    $('stEta').textContent = remain > 0 ? '约 ' + fmtDur((remain / speedEma) * 1000) : '';
  } else if (job.state === 'done' || job.state === 'cancelled') {
    const dur = (job.finishedAt || now) - job.startedAt;
    $('stSpeed').textContent = job.done > 0 && dur > 0 ? (job.done / (dur / 1000)).toFixed(1) + ' 张/秒' : '—';
    $('stEta').textContent = '用时 ' + fmtDur(dur);
  } else {
    $('stSpeed').textContent = '—';
    $('stEta').textContent = '';
  }

  $('stSize').textContent = fmtBytes(job.bytesOut);
  if (job.bytesIn > 0) {
    const saved = Math.round((1 - job.bytesOut / job.bytesIn) * 100);
    $('stSaved').textContent = '原 ' + fmtBytes(job.bytesIn) + ' · ' + (saved >= 0 ? '节省 ' + saved + '%' : '增大 ' + (-saved) + '%');
  } else {
    $('stSaved').textContent = '';
  }

  let sub = job.message || '';
  if (job.state === 'running') {
    if (scanning) sub = '正在扫描目录…';
    else sub = '正在转换 ' + processed + ' / ' + total;
  }
  $('progressSub').textContent = sub || '';

  const act = $('activeFiles');
  act.innerHTML = '';
  (job.active || []).slice(0, 6).forEach((f) => {
    const d = document.createElement('span');
    d.className = 'file';
    d.textContent = f;
    act.appendChild(d);
  });
}

function renderLogs(job) {
  const box = $('log');
  const logs = (job && job.logs) || [];
  const key = logs.length ? logs[logs.length - 1].t + ':' + logs.length + ':' + (job ? job.id : 0) : '0';
  if (key === lastLogKey) return;
  lastLogKey = key;

  const atBottom = box.scrollTop + box.clientHeight >= box.scrollHeight - 24;
  if (!logs.length) {
    box.innerHTML = '<div class="empty">暂无日志</div>';
    return;
  }
  const frag = document.createDocumentFragment();
  logs.slice(-200).forEach((l) => {
    const line = document.createElement('div');
    line.className = 'line ' + (l.level || '');
    const t = document.createElement('span');
    t.className = 't';
    t.textContent = fmtTime(l.t);
    line.appendChild(t);
    line.appendChild(document.createTextNode(l.msg));
    frag.appendChild(line);
  });
  box.innerHTML = '';
  box.appendChild(frag);
  if (atBottom) box.scrollTop = box.scrollHeight;
}

/* ------------------------------ actions ------------------------------ */

async function startJob() {
  const s = readSettings();
  if (!s.dir) { toast('请先选择源目录', true); return; }
  if (s.outputMode === 'custom' && !s.outputDir) { toast('请选择输出目录', true); return; }
  if (s.deleteOriginal) {
    const ok = confirm('转换成功后会删除原图，此操作不可撤销。\n确定继续吗？');
    if (!ok) return;
  }
  try {
    await api('start', { method: 'POST', body: JSON.stringify(s) });
    speedEma = 0;
    lastSample = { t: 0, n: 0 };
    toast('已开始转换');
    poll();
  } catch (e) {
    toast(e.message, true);
  }
}

async function cancelJob() {
  try {
    await api('cancel', { method: 'POST' });
    toast('正在停止…');
  } catch (e) { toast(e.message, true); }
}

async function scanDir() {
  const dir = $('dir').value.trim();
  if (!dir) { toast('请先选择源目录', true); return; }
  $('scanBtn').disabled = true;
  $('scanBtn').textContent = '扫描中…';
  try {
    const r = await api('scan', {
      method: 'POST',
      body: JSON.stringify({ dir: dir, recursive: $('recursive').checked }),
    });
    const parts = Object.keys(r.byExt).sort().map((k) => k.replace('.', '').toUpperCase() + ' ' + r.byExt[k]);
    toast('找到 ' + r.count + ' 张图片，共 ' + fmtBytes(r.bytes) + (parts.length ? '（' + parts.join('，') + '）' : ''));
  } catch (e) {
    toast(e.message, true);
  } finally {
    $('scanBtn').disabled = false;
    $('scanBtn').textContent = '扫描';
  }
}

/* ------------------------------ picker ------------------------------ */

const picker = $('picker');

function openPicker(target) {
  pickTarget = target;
  let start = target === 'out' ? $('outputDir').value.trim() : $('dir').value.trim();
  if (!start && state.roots.length) start = state.roots[0].path;
  if (!start) {
    toast('请先在应用设置中授权目录', true);
    return;
  }
  picker.showModal();
  loadPicker(start);
}

async function loadPicker(p) {
  try {
    const r = await api('browse?path=' + encodeURIComponent(p));
    pickCurrent = r.path;
    $('pickPath').textContent = r.path;
    $('pickUp').disabled = !r.parent;
    $('pickUp').dataset.parent = r.parent || '';

    const rootsBox = $('pickRoots');
    rootsBox.innerHTML = '';
    (r.roots || []).forEach((root) => {
      const c = document.createElement('button');
      c.type = 'button';
      c.className = 'chip';
      c.innerHTML = '<span class="p"></span>';
      c.querySelector('.p').textContent = root.path;
      c.addEventListener('click', () => loadPicker(root.path));
      rootsBox.appendChild(c);
    });

    const list = $('pickList');
    list.innerHTML = '';
    if (!r.dirs.length) {
      list.innerHTML = '<div class="empty">该目录下没有子文件夹</div>';
    }
    r.dirs.forEach((d) => {
      const row = document.createElement('div');
      row.className = 'dir';
      row.innerHTML = '<svg viewBox="0 0 24 24" class="ic"><path d="M3 6a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6z"/></svg><span class="nm"></span>';
      row.querySelector('.nm').textContent = d.name;
      if (d.imageHint) {
        const h = document.createElement('span');
        h.className = 'hint';
        h.textContent = '含图片';
        row.appendChild(h);
      }
      row.addEventListener('click', () => loadPicker(d.path));
      list.appendChild(row);
    });
  } catch (e) {
    toast(e.message, true);
  }
}

/* ------------------------------ bind ------------------------------ */

function bind() {
  $('quality').addEventListener('input', () => { refreshLabels(); saveSettings(); });
  $('method').addEventListener('input', () => { refreshLabels(); saveSettings(); });
  $('maxEdge').addEventListener('input', () => { refreshLabels(); saveSettings(); });

  $('threads').addEventListener('input', () => {
    $('threadsNum').value = $('threads').value;
    refreshLabels(); saveSettings();
  });
  $('threadsNum').addEventListener('input', () => {
    let v = Number($('threadsNum').value) || 1;
    v = Math.max(1, Math.min(Number($('threadsNum').max) || 64, v));
    $('threads').value = Math.min(v, Number($('threads').max));
    refreshLabels(); saveSettings();
  });

  document.querySelectorAll('#outputMode button').forEach((b) => {
    b.addEventListener('click', () => {
      setOutputMode(b.dataset.mode);
      saveSettings();
      if (b.dataset.mode === 'custom' && !$('outputDir').value && $('dir').value) {
        $('outputDir').value = $('dir').value.replace(/\/+$/, '') + '-webp';
      }
    });
  });

  ['recursive', 'sharpYuv', 'keepMetadata', 'overwrite', 'deleteOriginal', 'preserveMtime', 'lossless', 'multiThreadPerImage'].forEach((id) => {
    $(id).addEventListener('change', saveSettings);
  });

  $('dir').addEventListener('change', () => { saveSettings(); });
  $('outputDir').addEventListener('change', () => { saveSettings(); });

  $('startBtn').addEventListener('click', startJob);
  $('cancelBtn').addEventListener('click', cancelJob);
  $('scanBtn').addEventListener('click', scanDir);
  $('browseBtn').addEventListener('click', () => openPicker('dir'));
  $('browseOutBtn').addEventListener('click', () => openPicker('out'));

  $('pickClose').addEventListener('click', () => picker.close());
  $('pickCancel').addEventListener('click', () => picker.close());
  $('pickUp').addEventListener('click', () => {
    const p = $('pickUp').dataset.parent;
    if (p) loadPicker(p);
  });
  $('pickChoose').addEventListener('click', () => {
    if (pickTarget === 'out') $('outputDir').value = pickCurrent;
    else $('dir').value = pickCurrent;
    picker.close();
    saveSettings();
    checkDirNote();
  });

  $('clearLog').addEventListener('click', () => {
    lastLogKey = 'cleared';
    $('log').innerHTML = '<div class="empty">暂无日志</div>';
  });

  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && picker.open) picker.close();
  });
}

async function checkUpdate() {
  try {
    const res = await fetch(API + 'update/check', { cache: 'no-store' });
    if (!res.ok) return;
    const d = await res.json();
    if (!d || !d.has_update) return;
    const banner = $('updateBanner');
    if (!banner) return;
    $('updateText').textContent = '发现新版本 ' + d.latest + '，';
    const link = $('updateLink');
    link.href = d.html_url || '#';
    banner.hidden = false;
  } catch (e) {
    /* 更新检查失败时保持提示条隐藏，不打扰用户 */
  }
}

bind();
poll();
setInterval(poll, 900);
checkUpdate();
