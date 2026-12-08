// Remote URL & Native HLS Downloader view

import { api, esc, formatBytes, formatETA, formatSpeed } from './api.js';
import { icon } from './icons.js';
import { state, notify, toast } from './state.js';

export async function refreshDownloads() {
  try {
    const res = await api.listDownloads();
    state.downloads = res.items || [];
    state.capabilities = res.capabilities || { hasYtDlp: false, hasFfmpeg: false };
    notify('downloads');
  } catch (err) {
    toast(err.message, true);
  }
}

export function handleDownloadProgressSSE(job) {
  if (!job || !job.id) return;
  const idx = state.downloads.findIndex((j) => j.id === job.id);
  if (idx >= 0) {
    state.downloads[idx] = job;
  } else {
    state.downloads.unshift(job);
  }
  notify('downloads');
}

export function handleDownloadDeletedSSE(payload) {
  if (!payload || !payload.id) return;
  state.downloads = state.downloads.filter((j) => j.id !== payload.id);
  notify('downloads');
}

export async function enqueueURL(url, mount, dir, mode = 'auto') {
  const clean = (url || '').trim();
  if (!clean) return;
  try {
    const job = await api.enqueueDownload({ url: clean, mount, dir, mode });
    if (job && job.id) {
      const idx = state.downloads.findIndex((j) => j.id === job.id);
      if (idx === -1) state.downloads.unshift(job);
      notify('downloads');
      toast('Queued');
    }
  } catch (err) {
    toast(err.message, true);
  }
}

function filteredDownloads() {
  const all = state.downloads || [];
  if (state.dlTab === 'active') {
    return all.filter((j) => ['queued', 'downloading', 'syncing', 'paused'].includes(j.status));
  }
  if (state.dlTab === 'done') return all.filter((j) => j.status === 'done');
  if (state.dlTab === 'failed') return all.filter((j) => j.status === 'failed');
  return all;
}

export function activeDownloadCount() {
  return (state.downloads || []).filter((j) => j.status === 'downloading' || j.status === 'syncing' || j.status === 'queued').length;
}

export function renderDownloaderView() {
  const items = filteredDownloads();
  const counts = {
    all: state.downloads.length,
    active: state.downloads.filter((j) => ['queued', 'downloading', 'syncing', 'paused'].includes(j.status)).length,
    done: state.downloads.filter((j) => j.status === 'done').length,
    failed: state.downloads.filter((j) => j.status === 'failed').length,
  };

  const mountOpts = state.mounts
    .map((m) => `<option value="${esc(m.id)}" ${m.id === state.mount ? 'selected' : ''}>${esc(m.name)}</option>`)
    .join('');

  return `
    <form class="dl-url-bar" id="dl-form">
      <input class="input dl-url-input" id="dl-url-input" type="url" placeholder="https://... (direct file, .m3u8, media)" required>
      ${state.mounts.length > 1 ? `<select class="select" id="dl-mount" style="width:120px;height:38px">${mountOpts}</select>` : ''}
      <input class="input mono" id="dl-dir" value="${esc(state.path)}" style="width:160px;height:38px;font-size:12px" title="Destination folder">
      <div class="seg" style="height:38px">
        <button type="button" class="seg-btn ${state.dlMode === 'auto' ? 'active-invert' : ''}" data-dl-mode="auto">Auto</button>
        <button type="button" class="seg-btn ${state.dlMode === 'direct' ? 'active-invert' : ''}" data-dl-mode="direct">Direct</button>
        ${state.capabilities.hasYtDlp ? `<button type="button" class="seg-btn ${state.dlMode === 'media' ? 'active-invert' : ''}" data-dl-mode="media">Media</button>` : ''}
      </div>
      <button type="submit" class="btn btn-neon" style="height:38px;padding:0 16px">${icon('download', 14)} Download</button>
    </form>

    <div class="dl-tabs">
      <div class="tab-list">
        <button class="tab-btn ${state.dlTab === 'all' ? 'active' : ''}" data-dl-tab="all">All (${counts.all})</button>
        <button class="tab-btn ${state.dlTab === 'active' ? 'active' : ''}" data-dl-tab="active">Active (${counts.active})</button>
        <button class="tab-btn ${state.dlTab === 'done' ? 'active' : ''}" data-dl-tab="done">Done (${counts.done})</button>
        <button class="tab-btn ${state.dlTab === 'failed' ? 'active' : ''}" data-dl-tab="failed">Failed (${counts.failed})</button>
      </div>
      <div style="display:flex;gap:8px;align-items:center">
        <button class="btn btn-sm" data-dl-pause-all>Pause all</button>
        <button class="btn btn-sm" data-dl-clear>Clear done</button>
      </div>
    </div>

    <div class="scroll-area">
      ${items.length === 0 ? `<div class="empty-state">${icon('download', 26)}<span>No downloads</span></div>` : items.map(renderDownloadRow).join('')}
    </div>
  `;
}

function renderDownloadRow(j) {
  const isActive = j.status === 'downloading' || j.status === 'syncing';
  let statusText = j.status;
  let pct = j.progress || 0;
  let barCls = '';
  let rightMeta = '';

  if (j.status === 'downloading') {
    const sp = formatSpeed(j.speed);
    const eta = formatETA(j.eta);
    statusText = [sp, eta].filter(Boolean).join(' · ') || 'Downloading';
    rightMeta = j.totalSize > 0 ? `${pct}%` : formatBytes(j.downloaded);
  } else if (j.status === 'syncing') {
    pct = j.syncPercent || 100;
    statusText = 'Syncing to mount';
    rightMeta = `${pct}%`;
    barCls = 'sync';
  } else if (j.status === 'paused') {
    statusText = 'Paused';
    rightMeta = `${pct}%`;
    barCls = 'paused';
  } else if (j.status === 'done') {
    pct = 100;
    statusText = 'Done';
    rightMeta = '100%';
  } else if (j.status === 'failed') {
    statusText = j.error || 'Failed';
    rightMeta = 'Error';
  } else {
    statusText = 'Queued';
    rightMeta = '0%';
  }

  const sizeLabel = j.totalSize > 0 ? formatBytes(j.totalSize) : formatBytes(j.downloaded);

  return `<div class="dl-row ${isActive ? 'active' : ''}">
    <div class="dl-file">
      <span class="truncate" style="font-weight:${isActive ? 600 : 500}" title="${esc(j.filename)}">${esc(j.filename)}</span>
      <span class="dl-meta truncate">${esc(j.host || '')} → ${esc(j.dir || '/')}${j.mode === 'hls' ? ' · HLS' : ''}</span>
    </div>
    <div class="file-meta-right dl-size-col">${esc(sizeLabel)}</div>
    <div class="dl-prog">
      <div class="dl-prog-top">
        <span class="truncate ${j.status === 'failed' ? 'danger' : isActive ? 'accent' : 'muted'}" title="${esc(statusText)}">${esc(statusText)}</span>
        <span class="${j.status === 'done' ? 'accent' : 'muted'}">${esc(rightMeta)}</span>
      </div>
      <div class="bar-track"><div class="bar-fill ${barCls}" style="width:${pct}%"></div></div>
    </div>
    <div class="dl-acts">
      ${j.status === 'downloading' || j.status === 'queued' ? `<button class="btn btn-icon btn-sm" data-dl-pause="${esc(j.id)}" title="Pause">${icon('pause', 12)}</button>` : ''}
      ${j.status === 'paused' || j.status === 'failed' ? `<button class="btn btn-icon btn-sm" data-dl-resume="${esc(j.id)}" title="Resume / Retry">${icon('play', 12)}</button>` : ''}
      ${j.status === 'done' ? `<button class="btn btn-icon btn-sm" data-dl-open-mount="${esc(j.mount)}" data-dl-open-dir="${esc(j.dir)}" title="Open folder">${icon('folder', 13)}</button>` : ''}
      <button class="btn btn-icon btn-sm" data-dl-delete="${esc(j.id)}" title="Remove">${icon('close', 12)}</button>
    </div>
  </div>`;
}
