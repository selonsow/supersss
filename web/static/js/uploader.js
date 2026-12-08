// Chunked & resumable uploader with folder drag-and-drop and slim bottom-right dock

import { api, esc, formatBytes } from './api.js';
import { icon } from './icons.js';
import { state, notify, toast } from './state.js';

const CONCURRENCY = 3;
let localSeq = 1;

export function enqueueFileList(files, mount, dir) {
  const list = Array.from(files || []);
  for (const file of list) {
    enqueueOne(file, mount, dir, file.webkitRelativePath || '');
  }
}

export async function enqueueDataTransfer(dt, mount, dir) {
  const items = Array.from(dt.items || []);
  const entries = items
    .map((it) => (typeof it.webkitGetAsEntry === 'function' ? it.webkitGetAsEntry() : null))
    .filter(Boolean);

  if (entries.length === 0) {
    enqueueFileList(dt.files, mount, dir);
    return;
  }

  for (const entry of entries) {
    await walkEntry(entry, '', mount, dir);
  }
}

async function walkEntry(entry, prefix, mount, dir) {
  if (entry.isFile) {
    const file = await new Promise((resolve, reject) => entry.file(resolve, reject));
    const rel = prefix ? `${prefix}/${file.name}` : '';
    enqueueOne(file, mount, dir, rel);
  } else if (entry.isDirectory) {
    const reader = entry.createReader();
    const nextPrefix = prefix ? `${prefix}/${entry.name}` : entry.name;
    let batch = [];
    do {
      batch = await new Promise((resolve, reject) => reader.readEntries(resolve, reject));
      for (const child of batch) {
        await walkEntry(child, nextPrefix, mount, dir);
      }
    } while (batch.length > 0);
  }
}

function enqueueOne(file, mount, dir, relPath) {
  const task = {
    localId: `up_${localSeq++}`,
    sessionId: '',
    file,
    mount,
    dir,
    relPath,
    name: relPath || file.name,
    size: file.size,
    uploadedBytes: 0,
    bytesCopied: 0,
    status: 'uploading', // uploading | paused | committing | done | error
    error: '',
    paused: false,
    cancelled: false,
    controller: null,
  };
  state.uploads.unshift(task);
  state.uploadDockCollapsed = false;
  notify('uploads');
  runUploadTask(task);
}

async function runUploadTask(task) {
  task.paused = false;
  task.status = 'uploading';
  task.error = '';
  notify('uploads');

  try {
    const sess = await api.uploadInit({
      mount: task.mount,
      dir: task.dir,
      filename: task.file.name,
      relPath: task.relPath,
      size: task.size,
      lastModified: task.file.lastModified || 0,
      chunkSize: state.chunkSize,
    });

    task.sessionId = sess.id;
    const chunkSize = sess.chunkSize || state.chunkSize;
    const totalChunks = sess.totalChunks || 1;
    const doneSet = new Set(sess.completedChunks || []);
    const pending = [];

    for (let i = 0; i < totalChunks; i++) {
      if (!doneSet.has(i)) pending.push(i);
    }
    task.uploadedBytes = Math.min(task.size, doneSet.size * chunkSize);
    notify('uploads');

    const controller = new AbortController();
    task.controller = controller;

    let cursor = 0;
    const worker = async () => {
      while (cursor < pending.length) {
        if (task.paused || task.cancelled) return;
        const idx = pending[cursor++];
        const start = idx * chunkSize;
        const end = Math.min(task.size, start + chunkSize);
        const blob = task.file.slice(start, end);

        let attempt = 0;
        while (true) {
          try {
            await api.uploadChunk(task.sessionId, idx, blob, controller.signal);
            doneSet.add(idx);
            task.uploadedBytes = Math.min(task.size, doneSet.size * chunkSize);
            notify('uploads');
            break;
          } catch (err) {
            if (task.paused || task.cancelled || err.name === 'AbortError') return;
            attempt++;
            if (attempt >= 3) throw err;
            await new Promise((r) => setTimeout(r, 700 * attempt));
          }
        }
      }
    };

    const workers = [];
    for (let w = 0; w < Math.min(CONCURRENCY, Math.max(1, pending.length)); w++) {
      workers.push(worker());
    }
    await Promise.all(workers);

    if (task.cancelled || task.paused) return;

    task.uploadedBytes = task.size;
    task.status = 'committing';
    notify('uploads');

    await api.uploadComplete(task.sessionId);
  } catch (err) {
    if (task.cancelled || task.paused) return;
    task.status = 'error';
    task.error = err.message || 'Upload failed';
    notify('uploads');
    toast(`${task.name}: ${task.error}`, true);
  }
}

export function handleUploadSSE(sess) {
  if (!sess || !sess.id) return;
  const task = state.uploads.find((t) => t.sessionId === sess.id);
  if (!task) return;
  task.bytesCopied = sess.bytesCopied || 0;
  if (sess.state === 'committing') {
    task.status = 'committing';
  } else if (sess.state === 'done') {
    task.status = 'done';
    task.bytesCopied = task.size;
  } else if (sess.state === 'error') {
    task.status = 'error';
    task.error = sess.error || 'Sync failed';
  }
  notify('uploads');
}

export function pauseUpload(localId) {
  const t = state.uploads.find((x) => x.localId === localId);
  if (!t || t.status !== 'uploading') return;
  t.paused = true;
  t.status = 'paused';
  if (t.controller) t.controller.abort();
  notify('uploads');
}

export function resumeUpload(localId) {
  const t = state.uploads.find((x) => x.localId === localId);
  if (!t || (t.status !== 'paused' && t.status !== 'error')) return;
  runUploadTask(t);
}

export async function cancelUpload(localId) {
  const idx = state.uploads.findIndex((x) => x.localId === localId);
  if (idx === -1) return;
  const t = state.uploads[idx];
  t.cancelled = true;
  if (t.controller) t.controller.abort();
  if (t.sessionId && t.status !== 'done') {
    api.uploadCancel(t.sessionId).catch(() => {});
  }
  state.uploads.splice(idx, 1);
  notify('uploads');
}

export function clearCompletedUploads() {
  state.uploads = state.uploads.filter((t) => t.status !== 'done');
  notify('uploads');
}

export function renderUploadDock() {
  if (!state.uploads.length) return '';
  const active = state.uploads.filter((t) => t.status === 'uploading' || t.status === 'committing').length;
  const title = active > 0 ? `Uploading ${active}` : `${state.uploads.length} Uploads`;

  const rows = state.uploadDockCollapsed
    ? ''
    : `<div class="upload-dock-list">
        ${state.uploads
          .map((t) => {
            let pct = 0;
            let meta = '';
            let barCls = '';
            if (t.status === 'uploading') {
              pct = t.size > 0 ? Math.round((t.uploadedBytes / t.size) * 100) : 100;
              meta = `${pct}%`;
            } else if (t.status === 'committing') {
              pct = t.size > 0 ? Math.round((t.bytesCopied / t.size) * 100) : 100;
              meta = `Syncing ${pct}%`;
              barCls = 'sync';
            } else if (t.status === 'paused') {
              pct = t.size > 0 ? Math.round((t.uploadedBytes / t.size) * 100) : 0;
              meta = 'Paused';
              barCls = 'paused';
            } else if (t.status === 'done') {
              pct = 100;
              meta = 'Done';
            } else {
              pct = 0;
              meta = 'Failed';
            }

            return `<div class="upload-item">
              <div class="upload-item-top">
                <span class="truncate" title="${esc(t.name)}">${esc(t.name)}</span>
                <div style="display:flex;align-items:center;gap:6px;flex-shrink:0">
                  <span class="mono" style="font-size:10px;color:${t.status === 'error' ? 'var(--status-danger)' : t.status === 'done' ? 'var(--accent-neon)' : 'var(--text-secondary)'}">${esc(meta)}</span>
                  ${t.status === 'uploading' ? `<button class="btn btn-ghost btn-sm" data-up-pause="${esc(t.localId)}" title="Pause">${icon('pause', 11)}</button>` : ''}
                  ${t.status === 'paused' || t.status === 'error' ? `<button class="btn btn-ghost btn-sm" data-up-resume="${esc(t.localId)}" title="Resume">${icon('play', 11)}</button>` : ''}
                  <button class="btn btn-ghost btn-sm" data-up-cancel="${esc(t.localId)}" title="Remove">${icon('close', 11)}</button>
                </div>
              </div>
              <div class="bar-track"><div class="bar-fill ${barCls}" style="width:${pct}%"></div></div>
              ${t.error ? `<div class="mono danger" style="font-size:10px">${esc(t.error)}</div>` : `<div class="mono subtle" style="font-size:10px">${formatBytes(t.size)}</div>`}
            </div>`;
          })
          .join('')}
      </div>`;

  return `<div class="upload-dock" id="upload-dock">
    <div class="upload-dock-hdr">
      <span>${esc(title)}</span>
      <div style="display:flex;gap:8px;align-items:center">
        <button class="btn btn-ghost btn-sm" data-up-clear>Clear</button>
        <button class="btn btn-ghost btn-sm" data-up-toggle>${state.uploadDockCollapsed ? 'Expand' : 'Hide'}</button>
      </div>
    </div>
    ${rows}
  </div>`;
}
