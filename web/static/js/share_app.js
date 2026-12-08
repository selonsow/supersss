// Public Read-Only Share Page (/s/{token})

import { esc, formatBytes, formatDate, req } from './api.js';
import { categoryIcon, icon, logoSVG } from './icons.js';
import { openPreview } from './preview.js';

const token = location.pathname.split('/').filter(Boolean).pop() || '';
let info = null;
let subpath = '/';
let items = [];

async function init() {
  const root = document.getElementById('share-root');
  try {
    info = await req(`/api/public/shares/${encodeURIComponent(token)}/info`);
  } catch (err) {
    root.innerHTML = `<div class="login-screen"><div class="login-card">
      <div class="brand-row">${logoSVG(20)}<span class="brand-name">SuperSSS</span></div>
      <div class="form-error">${esc(err.message || 'Link unavailable')}</div>
    </div></div>`;
    return;
  }

  if (info.hasPassword && !info.unlocked) {
    renderPasscodeGate();
    return;
  }
  await renderContent();
}

function renderPasscodeGate() {
  const root = document.getElementById('share-root');
  root.innerHTML = `<div class="login-screen">
    <div class="login-grid-v1"></div><div class="login-grid-v2"></div><div class="login-aura"></div>
    <form class="login-card" id="gate-form">
      <span class="cross tl">+</span><span class="cross tr">+</span>
      <span class="cross bl">+</span><span class="cross br">+</span>
      <div class="brand-row">${logoSVG(20)}<span class="brand-name">SuperSSS</span></div>
      <div class="mono muted truncate" style="font-size:12px">${esc(info.name)}</div>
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
      await req(`/api/public/shares/${encodeURIComponent(token)}/unlock`, {
        method: 'POST',
        body: { password: root.querySelector('#gate-pass').value },
      });
      info.unlocked = true;
      await renderContent();
    } catch (err) {
      errEl.textContent = err.message || 'Invalid passcode';
      errEl.classList.remove('hidden');
    }
  };
}

async function renderContent() {
  const root = document.getElementById('share-root');
  const dlHref = `/api/public/shares/${encodeURIComponent(token)}/download?subpath=${encodeURIComponent(subpath)}`;

  if (!info.isDir) {
    const rawHref = `/api/public/shares/${encodeURIComponent(token)}/raw`;
    let previewHTML = `<div style="padding:48px;display:flex;flex-direction:column;align-items:center;gap:14px">${categoryIcon(info, 44)}<div>${esc(info.name)}</div></div>`;
    if (info.category === 'video') {
      previewHTML = `<video controls playsinline src="${rawHref}" style="max-width:100%;max-height:70vh;background:#000"></video>`;
    } else if (info.category === 'audio') {
      previewHTML = `<audio controls src="${rawHref}" style="width:100%;max-width:480px"></audio>`;
    } else if (info.category === 'image') {
      previewHTML = `<img src="${rawHref}" alt="${esc(info.name)}" style="max-width:100%;max-height:70vh">`;
    } else if (info.category === 'pdf') {
      previewHTML = `<iframe src="${rawHref}" style="width:100%;height:70vh;border:1px solid var(--border-subtle)"></iframe>`;
    }

    root.innerHTML = `<div class="app-shell">
      <header class="topbar" style="padding:0 20px;justify-content:space-between">
        <div class="brand-row">${logoSVG(18)}<span class="brand-name">SuperSSS</span><span class="bc-sep">/</span><span class="truncate">${esc(info.name)}</span></div>
        <div style="display:flex;align-items:center;gap:12px">
          <span class="mono muted" style="font-size:11px">${formatBytes(info.size)}</span>
          <a class="btn btn-neon" href="${dlHref}" download>${icon('download', 14)} Download</a>
        </div>
      </header>
      <div class="scroll-area" style="display:flex;align-items:center;justify-content:center;padding:24px">${previewHTML}</div>
    </div>`;
    return;
  }

  const res = await req(`/api/public/shares/${encodeURIComponent(token)}/list?subpath=${encodeURIComponent(subpath)}`);
  items = res.items || [];

  const segs = subpath.split('/').filter(Boolean);
  const crumbs = [`<button class="bc-item ${segs.length === 0 ? 'current' : ''}" data-sub="/">${esc(info.name)}</button>`];
  let acc = '';
  segs.forEach((s, idx) => {
    acc += '/' + s;
    crumbs.push(`<span class="bc-sep">/</span><button class="bc-item ${idx === segs.length - 1 ? 'current' : ''}" data-sub="${esc(acc)}">${esc(s)}</button>`);
  });

  root.innerHTML = `<div class="app-shell">
    <header class="topbar" style="padding:0 20px;justify-content:space-between;gap:12px">
      <div style="display:flex;align-items:center;gap:12px;min-width:0">
        <div class="brand-row">${logoSVG(18)}<span class="brand-name hide-mobile">SuperSSS</span></div>
        <div class="breadcrumbs">${crumbs.join('')}</div>
      </div>
      <a class="btn btn-neon" href="${dlHref}" download>${icon('download', 14)} Download ZIP</a>
    </header>
    <div class="scroll-area">
      ${items.length === 0 ? `<div class="empty-state"><span>Empty folder</span></div>` : items.map((it) => `
        <div class="file-row ${it.isDir ? 'is-dir' : ''}" style="grid-template-columns:1fr 100px 120px 36px" data-item-sub="${esc(it.subpath)}">
          <div class="file-name-cell">${categoryIcon(it, 16)}<span class="file-name truncate">${esc(it.name)}</span></div>
          <div class="file-meta-right">${it.isDir ? '—' : formatBytes(it.size)}</div>
          <div class="file-meta-right mod-col">${formatDate(it.modTime)}</div>
          <a class="row-more-btn" href="/api/public/shares/${encodeURIComponent(token)}/download?subpath=${encodeURIComponent(it.subpath)}" download title="Download">${icon('download', 14)}</a>
        </div>`).join('')}
    </div>
  </div>`;

  root.querySelectorAll('[data-sub]').forEach((b) => {
    b.onclick = () => { subpath = b.dataset.sub; renderContent(); };
  });
  root.querySelectorAll('[data-item-sub]').forEach((row) => {
    row.onclick = (ev) => {
      if (ev.target.closest('a')) return;
      const it = items.find((x) => x.subpath === row.dataset.itemSub);
      if (!it) return;
      if (it.isDir) {
        subpath = it.subpath;
        renderContent();
      } else {
        openPreview(it, [it], { publicToken: token });
      }
    };
  });
}

init();
