// Distraction-free #000000 Media Theater Lightbox (Video + Subtitle + VLC, Audio, Image, PDF, Text Editor)

import { api, esc, formatBytes } from './api.js';
import { icon } from './icons.js';
import { copyText, toast } from './state.js';

let currentList = [];
let currentIndex = -1;
let zoomLevel = 1;
let keyHandler = null;
let onSavedCb = null;

export function closePreview() {
  const root = document.getElementById('overlay-root');
  if (root) root.innerHTML = '';
  if (keyHandler) {
    window.removeEventListener('keydown', keyHandler);
    keyHandler = null;
  }
  currentList = [];
  currentIndex = -1;
  zoomLevel = 1;
}

export function openPreview(entry, siblings = [], opts = {}) {
  const filesOnly = siblings.filter((e) => !e.isDir);
  currentList = filesOnly.length ? filesOnly : [entry];
  currentIndex = Math.max(0, currentList.findIndex((e) => e.path === entry.path && e.mount === entry.mount));
  zoomLevel = 1;
  onSavedCb = opts.onSaved || null;

  if (keyHandler) window.removeEventListener('keydown', keyHandler);
  keyHandler = (e) => {
    const isEditor = document.activeElement && document.activeElement.id === 'preview-editor';
    if (e.key === 'Escape') {
      e.preventDefault();
      closePreview();
      return;
    }
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's' && isEditor) {
      e.preventDefault();
      saveEditor();
      return;
    }
    if (isEditor) return;
    if (e.key === 'ArrowLeft' && currentList.length > 1) {
      e.preventDefault();
      step(-1);
    } else if (e.key === 'ArrowRight' && currentList.length > 1) {
      e.preventDefault();
      step(1);
    }
  };
  window.addEventListener('keydown', keyHandler);
  renderCurrent(opts.publicToken || '');
}

function step(delta) {
  if (currentList.length <= 1) return;
  currentIndex = (currentIndex + delta + currentList.length) % currentList.length;
  zoomLevel = 1;
  renderCurrent();
}

async function renderCurrent(publicToken = '') {
  const root = document.getElementById('overlay-root');
  const entry = currentList[currentIndex];
  if (!root || !entry) return;

  const isPublic = Boolean(publicToken);
  const rawUrl = isPublic
    ? `/api/public/shares/${encodeURIComponent(publicToken)}/raw?subpath=${encodeURIComponent(entry.subpath || '/')}`
    : api.rawURL(entry.mount, entry.path);
  const dlUrl = isPublic
    ? `/api/public/shares/${encodeURIComponent(publicToken)}/download?subpath=${encodeURIComponent(entry.subpath || '/')}`
    : api.downloadURL(entry.mount, entry.path);

  const isMedia = entry.category === 'video' || entry.category === 'audio';
  const isText = entry.category === 'text' && entry.size <= 2 * 1024 * 1024;
  const hasNav = currentList.length > 1 && !isPublic;

  root.innerHTML = `<div class="theater" id="theater-root">
    <div class="theater-top">
      <div style="display:flex;align-items:center;gap:12px;min-width:0">
        <button class="btn btn-icon" id="pv-close" title="Close">${icon('close', 15)}</button>
        <span class="truncate" style="font-weight:600">${esc(entry.name)}</span>
        <span class="mono muted" style="font-size:11px;flex-shrink:0">${formatBytes(entry.size)}</span>
      </div>
      <div style="display:flex;align-items:center;gap:8px;flex-shrink:0">
        ${isMedia && !isPublic ? `<button class="btn" id="pv-vlc" title="Open in VLC / Copy signed stream URL">${icon('vlc', 14)} VLC</button>` : ''}
        ${isText && !isPublic ? `<button class="btn btn-neon" id="pv-save">Save</button>` : ''}
        ${entry.category === 'image' ? `<button class="btn btn-icon" id="pv-zoom-out">-</button><button class="btn btn-icon" id="pv-zoom-in">+</button>` : ''}
        <a class="btn btn-primary" href="${dlUrl}" download>${icon('download', 14)} Download</a>
      </div>
    </div>
    <div class="theater-stage" id="pv-stage"></div>
  </div>`;

  root.querySelector('#pv-close').onclick = closePreview;

  const stage = root.querySelector('#pv-stage');

  if (entry.category === 'video') {
    let subTrack = '';
    if (!isPublic) {
      try {
        const sub = await api.checkSubtitle(entry.mount, entry.path);
        if (sub && sub.found) {
          subTrack = `<track kind="subtitles" label="Subtitle" src="${api.subtitleURL(entry.mount, entry.path)}" default>`;
        }
      } catch {
        // ignore
      }
    }
    stage.innerHTML = `<video controls autoplay playsinline preload="metadata" style="max-width:100%;max-height:100%">
      <source src="${rawUrl}" type="${esc(entry.mimeType || 'video/mp4')}">
      ${subTrack}
    </video>`;
  } else if (entry.category === 'audio') {
    stage.innerHTML = `<div style="display:flex;flex-direction:column;align-items:center;gap:20px;width:100%;max-width:520px;padding:32px;background:#0A0A0A;border:1px solid #1F1F1F">
      <div style="color:#00E599">${icon('audio', 40)}</div>
      <div class="truncate" style="max-width:100%;font-weight:600">${esc(entry.name)}</div>
      <audio controls autoplay src="${rawUrl}" style="width:100%"></audio>
    </div>`;
  } else if (entry.category === 'image') {
    stage.innerHTML = `<img id="pv-img" src="${rawUrl}" alt="${esc(entry.name)}" style="transition:transform 120ms">`;
    const img = stage.querySelector('#pv-img');
    const applyZoom = () => { img.style.transform = `scale(${zoomLevel})`; };
    const zi = root.querySelector('#pv-zoom-in');
    const zo = root.querySelector('#pv-zoom-out');
    if (zi) zi.onclick = () => { zoomLevel = Math.min(4, zoomLevel + 0.35); applyZoom(); };
    if (zo) zo.onclick = () => { zoomLevel = Math.max(0.5, zoomLevel - 0.35); applyZoom(); };
  } else if (entry.category === 'pdf') {
    stage.innerHTML = `<iframe src="${rawUrl}" title="${esc(entry.name)}"></iframe>`;
  } else if (isText) {
    stage.innerHTML = `<textarea class="theater-editor" id="preview-editor" ${isPublic ? 'readonly' : ''} spellcheck="false">Loading...</textarea>`;
    try {
      const res = await fetch(rawUrl, { credentials: 'same-origin' });
      const text = await res.text();
      const ed = document.getElementById('preview-editor');
      if (ed) ed.value = text;
    } catch {
      const ed = document.getElementById('preview-editor');
      if (ed) ed.value = 'Unable to load file.';
    }
    const saveBtn = root.querySelector('#pv-save');
    if (saveBtn) saveBtn.onclick = saveEditor;
  } else {
    stage.innerHTML = `<div style="display:flex;flex-direction:column;align-items:center;gap:14px;padding:40px;background:#0A0A0A;border:1px solid #1F1F1F">
      ${icon('file', 36)}
      <div>${esc(entry.name)}</div>
      <a class="btn btn-neon" href="${dlUrl}" download>${icon('download', 14)} Download</a>
    </div>`;
  }

  if (hasNav) {
    const prev = document.createElement('button');
    prev.className = 'btn btn-icon';
    prev.style.cssText = 'position:absolute;left:16px;top:50%;transform:translateY(-50%);width:40px;height:40px;background:#0A0A0A';
    prev.innerHTML = icon('chevronLeft', 18);
    prev.onclick = () => step(-1);
    const next = document.createElement('button');
    next.className = 'btn btn-icon';
    next.style.cssText = 'position:absolute;right:16px;top:50%;transform:translateY(-50%);width:40px;height:40px;background:#0A0A0A';
    next.innerHTML = icon('chevronRight', 18);
    next.onclick = () => step(1);
    stage.appendChild(prev);
    stage.appendChild(next);
  }

  const vlcBtn = root.querySelector('#pv-vlc');
  if (vlcBtn) {
    vlcBtn.onclick = async () => {
      try {
        const res = await api.createStreamURL(entry.mount, entry.path);
        await copyText(res.url);
        toast('Stream URL copied (6h)');
      } catch (err) {
        toast(err.message, true);
      }
    };
  }
}

async function saveEditor() {
  const entry = currentList[currentIndex];
  const ed = document.getElementById('preview-editor');
  if (!entry || !ed) return;
  try {
    await api.saveText(entry.mount, entry.path, ed.value);
    toast('Saved');
    if (onSavedCb) onSavedCb();
  } catch (err) {
    toast(err.message, true);
  }
}
