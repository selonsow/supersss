// Public Drop-Box Upload Portal (/drop/{token})

import { esc, formatBytes, req } from './api.js';
import { icon, logoSVG } from './icons.js';
import { toast } from './state.js';

const token = location.pathname.split('/').filter(Boolean).pop() || '';
let info = null;
const tasks = [];

async function init() {
  const root = document.getElementById('drop-root');
  try {
    info = await req(`/api/public/drop/${encodeURIComponent(token)}/info`);
  } catch (err) {
    root.innerHTML = `<div class="login-screen"><div class="login-card">
      <div class="brand-row">${logoSVG(20)}<span class="brand-name">SuperSSS</span></div>
      <div class="form-error">${esc(err.message || 'Drop-Box unavailable')}</div>
    </div></div>`;
    return;
  }

  if (info.hasPassword && !info.unlocked) {
    renderPasscodeGate();
    return;
  }
  renderPortal();
}

function renderPasscodeGate() {
  const root = document.getElementById('drop-root');
  root.innerHTML = `<div class="login-screen">
    <div class="login-grid-v1"></div><div class="login-grid-v2"></div><div class="login-aura"></div>
    <form class="login-card" id="gate-form">
      <span class="cross tl">+</span><span class="cross tr">+</span>
      <span class="cross bl">+</span><span class="cross br">+</span>
      <div class="brand-row">${logoSVG(20)}<span class="brand-name">SuperSSS</span></div>
      <div class="mono muted truncate" style="font-size:12px">Drop-Box · ${esc(info.title)}</div>
      <div id="gate-err" class="form-error hidden"></div>
      <div class="field">
        <label class="field-label">Passcode</label>
        <input class="input input-lg" id="gate-pass" type="password" required autofocus>
      </div>
      <button type="submit" class="btn btn-primary btn-lg">Unlock</button>
    </form>
  </div>`;

  root.querySelector('#gate-form').onsubmit = async (e) => {
    e.preventDefault();
    const errEl = root.querySelector('#gate-err');
    errEl.classList.add('hidden');
    try {
      await req(`/api/public/drop/${encodeURIComponent(token)}/unlock`, {
        method: 'POST',
        body: { password: root.querySelector('#gate-pass').value },
      });
      info.unlocked = true;
      renderPortal();
    } catch (err) {
      errEl.textContent = err.message || 'Invalid passcode';
      errEl.classList.remove('hidden');
    }
  };
}

function renderPortal() {
  const root = document.getElementById('drop-root');
  const limitMeta = [];
  if (info.maxFileSize > 0) limitMeta.push(`Max ${formatBytes(info.maxFileSize)}/file`);
  if (info.maxUploads > 0) limitMeta.push(`${info.uploadCount}/${info.maxUploads} uploads`);

  root.innerHTML = `<div class="login-screen" style="align-items:flex-start;padding-top:10vh">
    <div class="login-grid-v1"></div><div class="login-grid-v2"></div><div class="login-aura"></div>
    <div class="login-card" style="max-width:520px">
      <span class="cross tl">+</span><span class="cross tr">+</span>
      <span class="cross bl">+</span><span class="cross br">+</span>
      <div style="display:flex;align-items:center;justify-content:space-between;gap:10px">
        <div class="brand-row">${logoSVG(20)}<span class="brand-name">SuperSSS</span></div>
        <span class="mono accent" style="font-size:10px;border:1px solid var(--accent-neon-border);padding:2px 6px">DROP-BOX</span>
      </div>
      <div style="display:flex;align-items:center;justify-content:space-between;gap:10px">
        <span style="font-weight:600;font-size:15px" class="truncate">${esc(info.title)}</span>
        <span class="mono muted" style="font-size:11px">${esc(limitMeta.join(' · '))}</span>
      </div>

      <div id="drop-zone" style="padding:40px 20px;border:1px dashed var(--border-strong);background:var(--bg-canvas);text-align:center;cursor:pointer;display:flex;flex-direction:column;align-items:center;gap:10px">
        <span class="accent">${icon('dropbox', 28)}</span>
        <div style="font-weight:500">Drop files here or click to select</div>
      </div>

      <div id="drop-list" style="display:flex;flex-direction:column;gap:8px"></div>
    </div>
  </div>`;

  const inp = document.getElementById('drop-file-input');
  const zone = root.querySelector('#drop-zone');
  zone.onclick = () => inp.click();
  zone.ondragover = (e) => { e.preventDefault(); zone.style.borderColor = 'var(--accent-neon)'; };
  zone.ondragleave = () => { zone.style.borderColor = 'var(--border-strong)'; };
  zone.ondrop = (e) => {
    e.preventDefault();
    zone.style.borderColor = 'var(--border-strong)';
    handleFiles(e.dataTransfer.files);
  };
  inp.onchange = () => {
    if (inp.files && inp.files.length) {
      handleFiles(inp.files);
      inp.value = '';
    }
  };
  renderTasks();
}

function renderTasks() {
  const listEl = document.getElementById('drop-list');
  if (!listEl) return;
  listEl.innerHTML = tasks
    .map((t) => `<div style="padding:10px 12px;background:var(--bg-canvas);border:1px solid var(--border-subtle);display:flex;flex-direction:column;gap:6px">
      <div style="display:flex;justify-content:space-between;gap:8px;font-size:12px">
        <span class="truncate">${esc(t.name)}</span>
        <span class="mono ${t.status === 'error' ? 'danger' : t.status === 'done' ? 'accent' : 'muted'}" style="font-size:11px">${esc(t.label)}</span>
      </div>
      <div class="bar-track"><div class="bar-fill ${t.status === 'committing' ? 'sync' : ''}" style="width:${t.pct}%"></div></div>
    </div>`)
    .join('');
}

function handleFiles(fileList) {
  for (const file of Array.from(fileList || [])) {
    const task = { name: file.name, size: file.size, pct: 0, status: 'uploading', label: '0%' };
    tasks.unshift(task);
    renderTasks();
    uploadOne(file, task);
  }
}

async function uploadOne(file, task) {
  try {
    const chunkSize = info.chunkSize || 8 * 1024 * 1024;
    const sess = await req(`/api/public/drop/${encodeURIComponent(token)}/uploads/init`, {
      method: 'POST',
      body: { filename: file.name, size: file.size, lastModified: file.lastModified || 0, chunkSize },
    });

    const total = sess.totalChunks || 1;
    const doneSet = new Set(sess.completedChunks || []);
    for (let i = 0; i < total; i++) {
      if (doneSet.has(i)) continue;
      const blob = file.slice(i * sess.chunkSize, Math.min(file.size, (i + 1) * sess.chunkSize));
      await req(`/api/public/drop/${encodeURIComponent(token)}/uploads/${encodeURIComponent(sess.id)}/chunk?index=${i}`, {
        method: 'PUT',
        body: blob,
        headers: { 'Content-Type': 'application/octet-stream' },
      });
      doneSet.add(i);
      task.pct = Math.round((doneSet.size / total) * 100);
      task.label = `${task.pct}%`;
      renderTasks();
    }

    task.status = 'committing';
    task.label = 'Saving...';
    renderTasks();
    await req(`/api/public/drop/${encodeURIComponent(token)}/uploads/${encodeURIComponent(sess.id)}/complete`, { method: 'POST' });

    // Poll until server finishes FUSE commit
    for (let tries = 0; tries < 120; tries++) {
      const st = await req(`/api/public/drop/${encodeURIComponent(token)}/uploads/${encodeURIComponent(sess.id)}`);
      if (st.state === 'done') {
        task.status = 'done';
        task.pct = 100;
        task.label = 'Uploaded';
        renderTasks();
        return;
      }
      if (st.state === 'error') {
        throw new Error(st.error || 'Save failed');
      }
      await new Promise((r) => setTimeout(r, 500));
    }
    task.status = 'done';
    task.pct = 100;
    task.label = 'Uploaded';
    renderTasks();
  } catch (err) {
    task.status = 'error';
    task.label = err.message || 'Failed';
    renderTasks();
    toast(task.label, true);
  }
}

init();
