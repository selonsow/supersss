// SuperSSS Main Application (Vercel x Neon, Strict 0px, Responsive)

import { api, esc, formatBytes, formatDate } from './api.js';
import { activeDownloadCount, enqueueURL, handleDownloadDeletedSSE, handleDownloadProgressSSE, refreshDownloads, renderDownloaderView } from './downloader.js';
import { categoryIcon, icon, logoSVG } from './icons.js';
import { closeModal, openAPIKeysModal, openBatchRenameModal, openDeleteModal, openMoveCopyModal, openNewFolderModal, openRenameModal, openShareModal } from './modals.js';
import { closePalette, initPalette, isPaletteOpen, openPalette } from './palette.js';
import { closePreview, openPreview } from './preview.js';
import { connectSSE, disconnectSSE } from './sse.js';
import { activeMountObj, copyText, notify, setViewMode, sortedEntries, state, subscribe, toast, toggleTheme } from './state.js';
import { cancelUpload, clearCompletedUploads, enqueueDataTransfer, enqueueFileList, handleUploadSSE, pauseUpload, renderUploadDock, resumeUpload } from './uploader.js';

let searchDebounce = null;
let dragDepth = 0;

async function boot() {
  subscribe((topic) => {
    if (topic === 'uploads') {
      updateUploadDockOnly();
      return;
    }
    render();
  });

  bindGlobalEvents();

  try {
    const me = await api.me();
    state.primaryMount = me.primaryMount || '';
    if (me.authenticated) {
      state.authenticated = true;
      state.username = me.username || 'admin';
      if (me.chunkSize) state.chunkSize = me.chunkSize;
      await enterApp();
      return;
    }
  } catch {
    // fallback to login
  }
  render();
}

async function enterApp() {
  await loadMounts();
  if (!state.mount || !state.mounts.some((m) => m.id === state.mount)) {
    state.mount = state.mounts[0] ? state.mounts[0].id : '';
  }
  localStorage.setItem('sss_mount', state.mount);

  initPalette({
    onView: (v) => switchView(v),
    onSwitchMount: (id) => switchMount(id),
    onNewFolder: () => openNewFolderModal(() => loadFiles(true)),
    onAPIKeys: () => openAPIKeysModal(),
    onDownloadURL: (url) => {
      switchView('downloads');
      enqueueURL(url, state.mount, state.path, 'auto');
    },
    onOpenEntry: (ent) => {
      state.view = 'files';
      if (ent.isDir) navigateTo(ent.path);
      else openPreview(ent, [ent], { onSaved: () => loadFiles(true) });
    },
  });

  connectSSE({
    'download.progress': (job) => handleDownloadProgressSSE(job),
    'download.deleted': (p) => handleDownloadDeletedSSE(p),
    'download.cleared': () => refreshDownloads(),
    'upload.progress': (sess) => handleUploadSSE(sess),
    'extract.progress': (p) => {
      if (p && p.phase === 'done') toast(`Extracted ${p.filesCount || 0} files`);
    },
    'fs.changed': (p) => {
      if (!p) return;
      if (state.view === 'files' && p.mount === state.mount && (p.path === state.path || p.path === '/')) {
        loadFiles(true);
      }
      if (state.view === 'trash' && p.mount === state.mount) {
        loadTrash();
      }
    },
  });

  await Promise.all([loadFiles(false), refreshDownloads()]);
}

async function loadMounts(refresh = false) {
  try {
    const res = await api.mounts(refresh);
    state.mounts = res.mounts || [];
  } catch (err) {
    toast(err.message, true);
  }
}

async function loadFiles(refresh = false) {
  if (!state.mount) return;
  state.loadingFiles = true;
  state.searchResults = null;
  state.selected.clear();
  notify('files');
  try {
    const res = await api.listFiles(state.mount, state.path, refresh);
    state.mount = res.mount;
    state.path = res.path;
    state.entries = res.items || [];
  } catch (err) {
    toast(err.message, true);
  } finally {
    state.loadingFiles = false;
    notify('files');
  }
}

async function loadShares() {
  try {
    const res = await api.listShares();
    state.shares = res.items || [];
    state.sharesBaseUrl = res.baseUrl || location.origin;
    notify('shares');
  } catch (err) {
    toast(err.message, true);
  }
}

async function loadTrash() {
  try {
    const res = await api.listTrash(state.mount);
    state.trash = res.items || [];
    notify('trash');
  } catch (err) {
    toast(err.message, true);
  }
}

function switchView(v) {
  state.view = v;
  state.sidebarOpen = false;
  state.contextMenu = null;
  state.mobileSheetEntry = null;
  if (v === 'files') loadFiles(false);
  else if (v === 'downloads') refreshDownloads();
  else if (v === 'shares') loadShares();
  else if (v === 'trash') loadTrash();
  else notify('view');
}

function switchMount(id) {
  state.mount = id;
  state.path = '/';
  state.view = 'files';
  state.sidebarOpen = false;
  localStorage.setItem('sss_mount', id);
  loadFiles(false);
}

function navigateTo(p) {
  state.path = p || '/';
  state.searchQuery = '';
  state.searchResults = null;
  state.view = 'files';
  loadFiles(false);
}

function updateUploadDockOnly() {
  const existing = document.getElementById('upload-dock');
  const html = renderUploadDock();
  if (!html) {
    if (existing) existing.remove();
    return;
  }
  const tmp = document.createElement('div');
  tmp.innerHTML = html;
  const fresh = tmp.firstElementChild;
  if (existing) existing.replaceWith(fresh);
  else document.body.appendChild(fresh);
  bindUploadDockEvents();
}

function bindUploadDockEvents() {
  const dock = document.getElementById('upload-dock');
  if (!dock) return;
  dock.querySelectorAll('[data-up-pause]').forEach((b) => { b.onclick = () => pauseUpload(b.dataset.upPause); });
  dock.querySelectorAll('[data-up-resume]').forEach((b) => { b.onclick = () => resumeUpload(b.dataset.upResume); });
  dock.querySelectorAll('[data-up-cancel]').forEach((b) => { b.onclick = () => cancelUpload(b.dataset.upCancel); });
  const clr = dock.querySelector('[data-up-clear]');
  if (clr) clr.onclick = () => clearCompletedUploads();
  const tog = dock.querySelector('[data-up-toggle]');
  if (tog) tog.onclick = () => { state.uploadDockCollapsed = !state.uploadDockCollapsed; updateUploadDockOnly(); };
}

function render() {
  const root = document.getElementById('root');
  if (!root) return;

  if (!state.authenticated) {
    root.innerHTML = renderLogin();
    bindLoginEvents();
    return;
  }

  root.innerHTML = `<div class="app-shell">
    ${renderTopbar()}
    <div class="app-body">
      ${state.sidebarOpen ? `<div class="drawer-backdrop" id="drawer-bd"></div>` : ''}
      ${renderSidebar()}
      <main class="main-content">
        ${renderMainArea()}
      </main>
    </div>
  </div>
  ${renderContextMenu()}
  ${renderMobileSheet()}`;

  updateUploadDockOnly();
  bindShellEvents();
}

function renderLogin() {
  return `<div class="login-screen">
    <div class="login-grid-v1"></div>
    <div class="login-grid-v2"></div>
    <div class="login-aura"></div>
    <form class="login-card" id="login-form">
      <span class="cross tl">+</span><span class="cross tr">+</span>
      <span class="cross bl">+</span><span class="cross br">+</span>
      <div class="brand-row">${logoSVG(22)}<span class="brand-name">SuperSSS</span></div>
      <div id="login-err" class="form-error hidden"></div>
      <div class="field">
        <label class="field-label">Username</label>
        <input class="input input-lg" id="lg-user" value="admin" autocomplete="username" required>
      </div>
      <div class="field">
        <label class="field-label">Password</label>
        <input class="input input-lg" id="lg-pass" type="password" autocomplete="current-password" required autofocus>
      </div>
      <label style="display:inline-flex;align-items:center;gap:8px;font-size:12px;color:var(--text-secondary);cursor:pointer">
        <input type="checkbox" id="lg-rem" checked> Remember me
      </label>
      <button type="submit" class="btn btn-primary btn-lg" id="lg-btn">Sign in</button>
      <div class="login-footer">
        <span class="dot"></span>
        <span class="truncate">${esc(state.primaryMount || 'ready')}</span>
      </div>
    </form>
  </div>`;
}

function bindLoginEvents() {
  const form = document.getElementById('login-form');
  if (!form) return;
  form.onsubmit = async (e) => {
    e.preventDefault();
    const errEl = document.getElementById('login-err');
    const btn = document.getElementById('lg-btn');
    errEl.classList.add('hidden');
    btn.disabled = true;
    try {
      const res = await api.login(
        document.getElementById('lg-user').value.trim(),
        document.getElementById('lg-pass').value,
        document.getElementById('lg-rem').checked
      );
      state.authenticated = true;
      state.username = res.username || 'admin';
      await enterApp();
    } catch (err) {
      errEl.textContent = err.message || 'Sign in failed';
      errEl.classList.remove('hidden');
      btn.disabled = false;
    }
  };
}

function renderTopbar() {
  const m = activeMountObj();
  let leftHTML = '';
  if (state.view === 'files') {
    const segs = state.path.split('/').filter(Boolean);
    const crumbs = [`<button class="bc-item ${segs.length === 0 ? 'current' : ''}" data-nav="/">${esc(m ? m.name : 'Files')}</button>`];
    let acc = '';
    segs.forEach((seg, idx) => {
      acc += '/' + seg;
      const isLast = idx === segs.length - 1;
      crumbs.push(`<span class="bc-sep">/</span><button class="bc-item ${isLast ? 'current' : ''}" data-nav="${esc(acc)}">${esc(seg)}</button>`);
    });
    leftHTML = `<div class="breadcrumbs">${crumbs.join('')}</div>`;
  } else {
    const titles = { downloads: 'Downloader', shares: 'Shares & Drop-Box', trash: 'Trash' };
    leftHTML = `<span style="font-weight:600;font-size:14px">${titles[state.view] || 'SuperSSS'}</span>`;
  }

  return `<header class="topbar">
    <div class="topbar-brand">
      ${logoSVG(18)}
      <span class="brand-name">SuperSSS</span>
    </div>
    <div class="topbar-main">
      <div class="topbar-left">
        <button class="btn btn-icon mobile-menu-btn" id="btn-menu">${icon('menu', 16)}</button>
        ${leftHTML}
      </div>
      <div class="topbar-right">
        ${state.view === 'files' ? `
          <div class="search-wrap">
            <span class="muted">${icon('search', 13)}</span>
            <input id="search-input" type="text" value="${esc(state.searchQuery)}" placeholder="Search..." autocomplete="off">
            <span class="kbd">/</span>
          </div>
          <div class="seg hide-mobile">
            <button class="seg-btn ${state.viewMode === 'list' ? 'active' : ''}" id="btn-view-list" title="List">${icon('list', 13)}</button>
            <button class="seg-btn ${state.viewMode === 'grid' ? 'active' : ''}" id="btn-view-grid" title="Grid">${icon('grid', 13)}</button>
          </div>
          <button class="btn btn-icon hide-mobile" id="btn-refresh" title="Refresh">${icon('refresh', 14)}</button>
          <button class="btn hide-mobile" id="btn-new-folder">${icon('plus', 13)} New</button>
          <button class="btn btn-primary" id="btn-upload">${icon('upload', 13)} Upload</button>
        ` : ''}
        ${state.view === 'downloads' ? `<button class="btn" id="btn-apikeys-top">${icon('key', 13)} Grabber</button>` : ''}
        ${state.view === 'trash' ? `<button class="btn btn-danger" id="btn-empty-trash">Empty Trash</button>` : ''}
        <button class="btn btn-icon hide-mobile" id="btn-palette" title="Command Palette (Ctrl+K)"><span class="mono" style="font-size:10px">⌘K</span></button>
      </div>
    </div>
  </header>`;
}

function renderSidebar() {
  const activeM = activeMountObj();
  const dlCount = activeDownloadCount();

  const mountLinks = state.mounts
    .map((m) => `<button class="nav-item ${state.view === 'files' && state.mount === m.id ? 'active' : ''}" data-switch-mount="${esc(m.id)}">
      <span class="nav-item-left">${icon('drive', 14)}<span class="truncate">${esc(m.name)}</span></span>
      <span class="dot ${m.healthy ? '' : 'danger'}"></span>
    </button>`)
    .join('');

  return `<aside class="sidebar ${state.sidebarOpen ? 'open' : ''}">
    <div class="sidebar-top">
      <div class="nav-group">
        <div class="nav-label">Mounts</div>
        ${mountLinks}
      </div>
      <div class="nav-group">
        <div class="nav-label">Tools</div>
        <button class="nav-item ${state.view === 'downloads' ? 'active' : ''}" data-view="downloads">
          <span class="nav-item-left">${icon('download', 14)}<span>Downloader</span></span>
          ${dlCount > 0 ? `<span class="nav-badge live">${dlCount}</span>` : ''}
        </button>
        <button class="nav-item ${state.view === 'shares' ? 'active' : ''}" data-view="shares">
          <span class="nav-item-left">${icon('share', 14)}<span>Shares</span></span>
        </button>
        <button class="nav-item ${state.view === 'trash' ? 'active' : ''}" data-view="trash">
          <span class="nav-item-left">${icon('trash', 14)}<span>Trash</span></span>
        </button>
        <button class="nav-item" id="btn-sidebar-apikeys">
          <span class="nav-item-left">${icon('key', 14)}<span>API & Grabber</span></span>
        </button>
      </div>
    </div>
    <div class="sidebar-bottom">
      ${activeM ? `<div class="mount-box">
        <div class="mount-row">
          <span class="dot ${activeM.healthy ? '' : 'danger'}"></span>
          <span class="mount-path truncate" title="${esc(activeM.path)}">${esc(activeM.path)}</span>
        </div>
        <div class="bar-track"><div class="bar-fill" style="width:${activeM.percent || 0}%"></div></div>
        <div class="mount-cap">${formatBytes(activeM.used)} / ${formatBytes(activeM.total)}</div>
      </div>` : ''}
      <div class="sidebar-util">
        <button id="btn-theme" style="display:inline-flex;align-items:center;gap:6px">${icon(state.theme === 'dark' ? 'sun' : 'moon', 13)} ${state.theme === 'dark' ? 'Light' : 'Dark'}</button>
        <button id="btn-logout" style="display:inline-flex;align-items:center;gap:5px">${icon('logout', 13)} Out</button>
      </div>
    </div>
  </aside>`;
}

function renderMainArea() {
  if (state.view === 'downloads') return renderDownloaderView();
  if (state.view === 'shares') return renderSharesView();
  if (state.view === 'trash') return renderTrashView();
  return renderFilesView();
}

function renderFilesView() {
  const m = activeMountObj();
  const staleBanner = m && !m.healthy
    ? `<div class="stale-banner"><span>Mount offline: ${esc(m.path)} (${esc(m.error || 'unhealthy')})</span><button class="btn btn-sm" id="btn-recheck-mount">Retry</button></div>`
    : '';

  const list = state.searchResults !== null ? state.searchResults : sortedEntries(state.entries);
  const selCount = state.selected.size;
  const bulkBar = selCount > 0
    ? `<div class="bulk-bar">
        <span class="mono accent" style="font-size:12px">${selCount} selected</span>
        <div class="bulk-actions">
          <button class="bulk-btn" id="bulk-dl">Download</button>
          <button class="bulk-btn" id="bulk-move">Move</button>
          <button class="bulk-btn" id="bulk-copy">Copy</button>
          <button class="bulk-btn" id="bulk-rename">Batch rename</button>
          <button class="bulk-btn danger" id="bulk-del">Delete</button>
          <button class="bulk-btn muted" id="bulk-clear">Clear</button>
        </div>
      </div>`
    : '';

  const searchBanner = state.searchResults !== null
    ? `<div class="bulk-bar" style="border-left-color:var(--border-strong)">
        <span class="mono muted" style="font-size:11px">Search "${esc(state.searchQuery)}" · ${list.length}${state.searchTruncated ? '+' : ''} hits</span>
        <button class="bulk-btn" id="btn-clear-search">Clear</button>
      </div>`
    : '';

  if (state.loadingFiles) {
    return `${staleBanner}<div class="empty-state"><span class="mono muted">Loading...</span></div>`;
  }
  if (!list.length) {
    return `${staleBanner}${searchBanner}<div class="empty-state">
      ${icon('folder', 28)}
      <span>Empty folder</span>
      <div style="display:flex;gap:8px">
        <button class="btn" id="empty-new-folder">${icon('plus', 13)} New folder</button>
        <button class="btn btn-neon" id="empty-upload">${icon('upload', 13)} Upload</button>
      </div>
    </div>`;
  }

  if (state.viewMode === 'grid') {
    return `${staleBanner}${bulkBar}${searchBanner}
      <div class="scroll-area">
        <div class="file-grid">
          ${list.map(renderGridCard).join('')}
        </div>
      </div>`;
  }

  const arrow = (col) => (state.sortBy === col ? (state.sortDir === 'asc' ? '↑' : '↓') : '');
  const allChecked = list.length > 0 && list.every((e) => state.selected.has(e.path));

  return `${staleBanner}${bulkBar}${searchBanner}
    <div class="scroll-area">
      <div class="file-table-head">
        <button class="chk ${allChecked ? 'checked' : ''}" id="chk-all">${allChecked ? '✓' : ''}</button>
        <button class="sort-col" data-sort="name">Name <span class="mono">${arrow('name')}</span></button>
        <button class="sort-col right" data-sort="size">Size <span class="mono">${arrow('size')}</span></button>
        <button class="sort-col right" data-sort="modTime">Modified <span class="mono">${arrow('modTime')}</span></button>
        <span></span>
      </div>
      ${list.map(renderFileRow).join('')}
    </div>`;
}

function renderFileRow(e) {
  const sel = state.selected.has(e.path);
  return `<div class="file-row ${sel ? 'selected' : ''} ${e.isDir ? 'is-dir' : ''}" data-path="${esc(e.path)}">
    <button class="chk chk-col ${sel ? 'checked' : ''}" data-chk="${esc(e.path)}">${sel ? '✓' : ''}</button>
    <div class="file-name-cell">
      ${categoryIcon(e, 16)}
      <div style="min-width:0">
        <div class="file-name truncate" title="${esc(e.name)}">${esc(e.name)}</div>
        ${state.searchResults !== null ? `<div class="mono subtle truncate" style="font-size:10px">${esc(e.path)}</div>` : ''}
      </div>
    </div>
    <div class="file-meta-right">${e.isDir ? '—' : formatBytes(e.size)}</div>
    <div class="file-meta-right mod-col">${formatDate(e.modTime)}</div>
    <button class="row-more-btn" data-more="${esc(e.path)}" title="Actions">${icon('more', 15)}</button>
  </div>`;
}

function renderGridCard(e) {
  const sel = state.selected.has(e.path);
  const preview = e.category === 'image'
    ? `<img src="${api.rawURL(e.mount, e.path)}" loading="lazy" alt="">`
    : categoryIcon(e, 34);

  return `<div class="grid-card ${sel ? 'selected' : ''}" data-path="${esc(e.path)}">
    <div class="grid-preview">
      <button class="chk grid-chk ${sel ? 'checked' : ''}" data-chk="${esc(e.path)}">${sel ? '✓' : ''}</button>
      <button class="row-more-btn grid-more" data-more="${esc(e.path)}" style="background:var(--bg-surface);border:1px solid var(--border-subtle)">${icon('more', 14)}</button>
      ${preview}
    </div>
    <div class="grid-foot">
      <span class="grid-name truncate" title="${esc(e.name)}">${esc(e.name)}</span>
      <span class="grid-size">${e.isDir ? 'DIR' : formatBytes(e.size)}</span>
    </div>
  </div>`;
}

function renderSharesView() {
  if (!state.shares.length) {
    return `<div class="empty-state">${icon('share', 26)}<span>No active links</span></div>`;
  }
  return `<div class="scroll-area">
    ${state.shares
      .map((s) => {
        const prefix = s.kind === 'dropbox' ? '/drop/' : '/s/';
        const fullUrl = `${state.sharesBaseUrl || location.origin}${prefix}${s.token}`;
        const badge = s.kind === 'dropbox' ? 'DROP-BOX' : 'SHARE';
        const stats = s.kind === 'dropbox'
          ? `${s.uploadCount}${s.maxUploads ? '/' + s.maxUploads : ''} uploads`
          : `${s.downloadCount}${s.maxDownloads ? '/' + s.maxDownloads : ''} dl`;
        return `<div class="dl-row" style="grid-template-columns:1fr 120px 140px auto">
          <div class="dl-file">
            <div style="display:flex;align-items:center;gap:8px;min-width:0">
              <span class="mono accent" style="font-size:10px;border:1px solid var(--accent-neon-border);padding:1px 5px">${badge}</span>
              <span class="truncate" style="font-weight:500">${esc(s.path)}</span>
              ${s.hasPassword ? `<span class="muted">${icon('lock', 12)}</span>` : ''}
            </div>
            <span class="dl-meta truncate">${esc(fullUrl)}</span>
          </div>
          <div class="mono muted" style="font-size:11px">${esc(stats)}</div>
          <div class="mono muted" style="font-size:11px">${s.expiresAt ? formatDate(s.expiresAt) : 'Never'}</div>
          <div class="dl-acts">
            <button class="btn btn-sm" data-copy-share="${esc(fullUrl)}">${icon('copy', 12)} Copy</button>
            <button class="btn btn-danger btn-sm" data-revoke-share="${esc(s.id)}">Revoke</button>
          </div>
        </div>`;
      })
      .join('')}
  </div>`;
}

function renderTrashView() {
  if (!state.trash.length) {
    return `<div class="empty-state">${icon('trash', 26)}<span>Trash is empty</span></div>`;
  }
  return `<div class="scroll-area">
    ${state.trash
      .map((t) => `<div class="dl-row" style="grid-template-columns:1fr 90px 120px auto">
        <div class="dl-file">
          <span class="truncate" style="font-weight:500">${esc(t.name)}</span>
          <span class="dl-meta truncate">${esc(t.originalPath)}</span>
        </div>
        <div class="file-meta-right">${t.isDir ? 'DIR' : formatBytes(t.size)}</div>
        <div class="file-meta-right">${formatDate(t.deletedAt)}</div>
        <div class="dl-acts">
          <button class="btn btn-sm" data-trash-restore="${esc(t.id)}">${icon('restore', 12)} Restore</button>
          <button class="btn btn-danger btn-sm" data-trash-del="${esc(t.id)}">Delete</button>
        </div>
      </div>`)
      .join('')}
  </div>`;
}

function renderContextMenu() {
  const cm = state.contextMenu;
  if (!cm || !cm.entry) return '';
  const e = cm.entry;
  const x = Math.min(cm.x, window.innerWidth - 188);
  const y = Math.min(cm.y, window.innerHeight - 310);

  return `<div class="ctx-menu" id="ctx-menu" style="left:${Math.max(8, x)}px;top:${Math.max(8, y)}px">
    <button class="ctx-item accent" data-act="open">${e.isDir ? 'Open' : 'Preview'}</button>
    <button class="ctx-item" data-act="download">${e.isDir ? 'Download ZIP' : 'Download'}</button>
    ${!e.isDir && (e.category === 'video' || e.category === 'audio') ? `<button class="ctx-item" data-act="vlc">VLC stream URL</button>` : ''}
    ${e.extractable ? `<button class="ctx-item" data-act="extract">Extract here</button>` : ''}
    <div class="ctx-sep"></div>
    <button class="ctx-item" data-act="share">Share link</button>
    ${e.isDir ? `<button class="ctx-item" data-act="dropbox">Create Drop-Box</button>` : ''}
    <div class="ctx-sep"></div>
    <button class="ctx-item" data-act="rename">Rename</button>
    <button class="ctx-item" data-act="move">Move</button>
    <button class="ctx-item" data-act="copy">Copy</button>
    <div class="ctx-sep"></div>
    <button class="ctx-item danger" data-act="delete">Delete</button>
  </div>`;
}

function renderMobileSheet() {
  const e = state.mobileSheetEntry;
  if (!e) return '';
  return `<div class="drawer-backdrop" id="sheet-bd"></div>
  <div class="mobile-sheet" id="mobile-sheet">
    <div class="mobile-sheet-hdr">
      <span class="truncate" style="font-weight:600">${esc(e.name)}</span>
      <button class="btn btn-icon btn-ghost" id="sheet-x">${icon('close', 15)}</button>
    </div>
    <button class="mobile-sheet-item accent" data-act="open">${icon(e.isDir ? 'folder' : 'play', 16)} ${e.isDir ? 'Open' : 'Preview'}</button>
    <button class="mobile-sheet-item" data-act="download">${icon('download', 16)} ${e.isDir ? 'Download ZIP' : 'Download'}</button>
    ${e.extractable ? `<button class="mobile-sheet-item" data-act="extract">${icon('extract', 16)} Extract here</button>` : ''}
    <button class="mobile-sheet-item" data-act="share">${icon('share', 16)} Share link</button>
    ${e.isDir ? `<button class="mobile-sheet-item" data-act="dropbox">${icon('dropbox', 16)} Create Drop-Box</button>` : ''}
    <button class="mobile-sheet-item" data-act="rename">${icon('text', 16)} Rename</button>
    <button class="mobile-sheet-item" data-act="move">${icon('folder', 16)} Move</button>
    <button class="mobile-sheet-item" data-act="copy">${icon('copy', 16)} Copy</button>
    <button class="mobile-sheet-item danger" data-act="delete">${icon('trash', 16)} Delete</button>
  </div>`;
}

async function runEntryAction(act, entry) {
  state.contextMenu = null;
  state.mobileSheetEntry = null;
  render();

  const currentList = state.searchResults !== null ? state.searchResults : sortedEntries(state.entries);
  if (act === 'open') {
    if (entry.isDir) navigateTo(entry.path);
    else openPreview(entry, currentList, { onSaved: () => loadFiles(true) });
  } else if (act === 'download') {
    window.location.href = entry.isDir ? api.zipURL(entry.mount, [entry.path]) : api.downloadURL(entry.mount, entry.path);
  } else if (act === 'vlc') {
    try {
      const res = await api.createStreamURL(entry.mount, entry.path);
      await copyText(res.url);
      toast('Stream URL copied (6h)');
    } catch (err) {
      toast(err.message, true);
    }
  } else if (act === 'extract') {
    toast('Extracting...');
    try {
      const res = await api.extract(entry.mount, entry.path, '');
      toast(`Extracted ${res.filesCount} files`);
      loadFiles(true);
    } catch (err) {
      toast(err.message, true);
    }
  } else if (act === 'share') {
    openShareModal(entry, 'share');
  } else if (act === 'dropbox') {
    openShareModal(entry, 'dropbox');
  } else if (act === 'rename') {
    openRenameModal(entry, () => loadFiles(true));
  } else if (act === 'move') {
    openMoveCopyModal('move', [entry.path], () => loadFiles(true));
  } else if (act === 'copy') {
    openMoveCopyModal('copy', [entry.path], () => loadFiles(true));
  } else if (act === 'delete') {
    openDeleteModal([entry.path], () => loadFiles(true));
  }
}

function findEntryByPath(p) {
  const list = state.searchResults !== null ? state.searchResults : state.entries;
  return list.find((e) => e.path === p);
}

function bindShellEvents() {
  const q = (id) => document.getElementById(id);

  // Mobile drawer
  if (q('btn-menu')) q('btn-menu').onclick = () => { state.sidebarOpen = !state.sidebarOpen; render(); };
  if (q('drawer-bd')) q('drawer-bd').onclick = () => { state.sidebarOpen = false; render(); };

  // Sidebar nav
  document.querySelectorAll('[data-switch-mount]').forEach((b) => { b.onclick = () => switchMount(b.dataset.switchMount); });
  document.querySelectorAll('[data-view]').forEach((b) => { b.onclick = () => switchView(b.dataset.view); });
  if (q('btn-sidebar-apikeys')) q('btn-sidebar-apikeys').onclick = () => { state.sidebarOpen = false; openAPIKeysModal(); };
  if (q('btn-apikeys-top')) q('btn-apikeys-top').onclick = () => openAPIKeysModal();
  if (q('btn-theme')) q('btn-theme').onclick = () => toggleTheme();
  if (q('btn-logout')) q('btn-logout').onclick = async () => {
    disconnectSSE();
    await api.logout().catch(() => {});
    state.authenticated = false;
    render();
  };

  // Topbar controls
  document.querySelectorAll('[data-nav]').forEach((b) => { b.onclick = () => navigateTo(b.dataset.nav); });
  if (q('btn-view-list')) q('btn-view-list').onclick = () => setViewMode('list');
  if (q('btn-view-grid')) q('btn-view-grid').onclick = () => setViewMode('grid');
  if (q('btn-refresh')) q('btn-refresh').onclick = () => { loadMounts(true); loadFiles(true); };
  if (q('btn-new-folder')) q('btn-new-folder').onclick = () => openNewFolderModal(() => loadFiles(true));
  if (q('empty-new-folder')) q('empty-new-folder').onclick = () => openNewFolderModal(() => loadFiles(true));
  if (q('btn-upload')) q('btn-upload').onclick = () => q('file-input').click();
  if (q('empty-upload')) q('empty-upload').onclick = () => q('file-input').click();
  if (q('btn-palette')) q('btn-palette').onclick = () => openPalette();
  if (q('btn-recheck-mount')) q('btn-recheck-mount').onclick = () => { loadMounts(true); loadFiles(true); };

  // Search input
  const si = q('search-input');
  if (si) {
    si.oninput = () => {
      state.searchQuery = si.value;
      if (searchDebounce) clearTimeout(searchDebounce);
      const val = si.value.trim();
      if (!val) {
        state.searchResults = null;
        render();
        return;
      }
      searchDebounce = setTimeout(async () => {
        try {
          const res = await api.search(state.mount, state.path, val);
          state.searchResults = res.items || [];
          state.searchTruncated = Boolean(res.truncated);
          render();
          const fresh = document.getElementById('search-input');
          if (fresh) {
            fresh.focus();
            fresh.setSelectionRange(fresh.value.length, fresh.value.length);
          }
        } catch (err) {
          toast(err.message, true);
        }
      }, 260);
    };
  }
  if (q('btn-clear-search')) q('btn-clear-search').onclick = () => { state.searchQuery = ''; state.searchResults = null; render(); };

  // Sorting & Select All
  document.querySelectorAll('[data-sort]').forEach((b) => {
    b.onclick = () => {
      const col = b.dataset.sort;
      if (state.sortBy === col) state.sortDir = state.sortDir === 'asc' ? 'desc' : 'asc';
      else { state.sortBy = col; state.sortDir = 'asc'; }
      localStorage.setItem('sss_sort_by', state.sortBy);
      localStorage.setItem('sss_sort_dir', state.sortDir);
      render();
    };
  });
  if (q('chk-all')) {
    q('chk-all').onclick = () => {
      const list = state.searchResults !== null ? state.searchResults : state.entries;
      const allSel = list.every((e) => state.selected.has(e.path));
      if (allSel) state.selected.clear();
      else list.forEach((e) => state.selected.add(e.path));
      render();
    };
  }

  // Bulk bar
  const selPaths = () => Array.from(state.selected);
  if (q('bulk-dl')) q('bulk-dl').onclick = () => { window.location.href = api.zipURL(state.mount, selPaths()); };
  if (q('bulk-move')) q('bulk-move').onclick = () => openMoveCopyModal('move', selPaths(), () => loadFiles(true));
  if (q('bulk-copy')) q('bulk-copy').onclick = () => openMoveCopyModal('copy', selPaths(), () => loadFiles(true));
  if (q('bulk-rename')) q('bulk-rename').onclick = () => openBatchRenameModal(selPaths(), () => loadFiles(true));
  if (q('bulk-del')) q('bulk-del').onclick = () => openDeleteModal(selPaths(), () => loadFiles(true));
  if (q('bulk-clear')) q('bulk-clear').onclick = () => { state.selected.clear(); render(); };

  // File rows & grid cards
  document.querySelectorAll('[data-chk]').forEach((btn) => {
    btn.onclick = (ev) => {
      ev.stopPropagation();
      const p = btn.dataset.chk;
      if (state.selected.has(p)) state.selected.delete(p);
      else state.selected.add(p);
      render();
    };
  });

  document.querySelectorAll('[data-more]').forEach((btn) => {
    btn.onclick = (ev) => {
      ev.stopPropagation();
      const entry = findEntryByPath(btn.dataset.more);
      if (!entry) return;
      if (window.innerWidth <= 680) {
        state.mobileSheetEntry = entry;
      } else {
        const rect = btn.getBoundingClientRect();
        state.contextMenu = { x: rect.left - 140, y: rect.bottom + 4, entry };
      }
      render();
    };
  });

  document.querySelectorAll('.file-row, .grid-card').forEach((row) => {
    row.onclick = (ev) => {
      if (ev.target.closest('button')) return;
      const entry = findEntryByPath(row.dataset.path);
      if (!entry) return;
      if (ev.ctrlKey || ev.metaKey) {
        if (state.selected.has(entry.path)) state.selected.delete(entry.path);
        else state.selected.add(entry.path);
        render();
        return;
      }
      runEntryAction('open', entry);
    };
    row.oncontextmenu = (ev) => {
      ev.preventDefault();
      const entry = findEntryByPath(row.dataset.path);
      if (!entry) return;
      state.contextMenu = { x: ev.clientX, y: ev.clientY, entry };
      render();
    };
  });

  // Context menu & mobile sheet actions
  const cm = q('ctx-menu');
  if (cm && state.contextMenu) {
    cm.querySelectorAll('[data-act]').forEach((b) => {
      b.onclick = () => runEntryAction(b.dataset.act, state.contextMenu.entry);
    });
  }
  const sheet = q('mobile-sheet');
  if (sheet && state.mobileSheetEntry) {
    sheet.querySelectorAll('[data-act]').forEach((b) => {
      b.onclick = () => runEntryAction(b.dataset.act, state.mobileSheetEntry);
    });
    if (q('sheet-x')) q('sheet-x').onclick = () => { state.mobileSheetEntry = null; render(); };
    if (q('sheet-bd')) q('sheet-bd').onclick = () => { state.mobileSheetEntry = null; render(); };
  }

  // Downloader view bindings
  const dlForm = q('dl-form');
  if (dlForm) {
    dlForm.onsubmit = (e) => {
      e.preventDefault();
      const url = q('dl-url-input').value;
      const mount = q('dl-mount') ? q('dl-mount').value : state.mount;
      const dir = q('dl-dir').value || '/';
      q('dl-url-input').value = '';
      enqueueURL(url, mount, dir, state.dlMode);
    };
  }
  document.querySelectorAll('[data-dl-mode]').forEach((b) => {
    b.onclick = () => { state.dlMode = b.dataset.dlMode; render(); };
  });
  document.querySelectorAll('[data-dl-tab]').forEach((b) => {
    b.onclick = () => { state.dlTab = b.dataset.dlTab; render(); };
  });
  document.querySelectorAll('[data-dl-pause]').forEach((b) => {
    b.onclick = () => api.pauseDownload(b.dataset.dlPause).catch((err) => toast(err.message, true));
  });
  document.querySelectorAll('[data-dl-resume]').forEach((b) => {
    b.onclick = () => api.resumeDownload(b.dataset.dlResume).catch((err) => toast(err.message, true));
  });
  document.querySelectorAll('[data-dl-delete]').forEach((b) => {
    b.onclick = () => api.deleteDownload(b.dataset.dlDelete).catch((err) => toast(err.message, true));
  });
  document.querySelectorAll('[data-dl-open-dir]').forEach((b) => {
    b.onclick = () => {
      state.mount = b.dataset.dlOpenMount || state.mount;
      navigateTo(b.dataset.dlOpenDir || '/');
    };
  });
  const pauseAll = document.querySelector('[data-dl-pause-all]');
  if (pauseAll) pauseAll.onclick = () => api.pauseAllDownloads().catch((err) => toast(err.message, true));
  const clearDone = document.querySelector('[data-dl-clear]');
  if (clearDone) clearDone.onclick = () => api.clearDownloads().then(() => refreshDownloads()).catch((err) => toast(err.message, true));

  // Shares view bindings
  document.querySelectorAll('[data-copy-share]').forEach((b) => { b.onclick = () => copyText(b.dataset.copyShare); });
  document.querySelectorAll('[data-revoke-share]').forEach((b) => {
    b.onclick = async () => {
      try { await api.revokeShare(b.dataset.revokeShare); toast('Revoked'); loadShares(); }
      catch (err) { toast(err.message, true); }
    };
  });

  // Trash view bindings
  if (q('btn-empty-trash')) {
    q('btn-empty-trash').onclick = async () => {
      try { await api.emptyTrash(state.mount); toast('Trash emptied'); loadTrash(); }
      catch (err) { toast(err.message, true); }
    };
  }
  document.querySelectorAll('[data-trash-restore]').forEach((b) => {
    b.onclick = async () => {
      try { await api.restoreTrash(state.mount, b.dataset.trashRestore); toast('Restored'); loadTrash(); }
      catch (err) { toast(err.message, true); }
    };
  });
  document.querySelectorAll('[data-trash-del]').forEach((b) => {
    b.onclick = async () => {
      try { await api.deleteTrashItem(state.mount, b.dataset.trashDel); toast('Deleted'); loadTrash(); }
      catch (err) { toast(err.message, true); }
    };
  });
}

function bindGlobalEvents() {
  const fileInput = document.getElementById('file-input');
  if (fileInput) {
    fileInput.onchange = () => {
      if (fileInput.files && fileInput.files.length) {
        enqueueFileList(fileInput.files, state.mount, state.path);
        fileInput.value = '';
      }
    };
  }

  document.addEventListener('click', (e) => {
    if (state.contextMenu && !e.target.closest('#ctx-menu') && !e.target.closest('[data-more]')) {
      state.contextMenu = null;
      render();
    }
  });

  // Drag-and-drop files & folders
  let dropOverlay = null;
  const showDrop = (show) => {
    if (show && !dropOverlay) {
      dropOverlay = document.createElement('div');
      dropOverlay.className = 'drop-overlay';
      dropOverlay.innerHTML = `<div class="drop-frame">${icon('upload', 28)}<div style="font-size:15px;font-weight:600">Drop files or folders</div><div class="mono muted" style="font-size:11px">${esc(state.path)}</div></div>`;
      document.body.appendChild(dropOverlay);
    } else if (!show && dropOverlay) {
      dropOverlay.remove();
      dropOverlay = null;
    }
  };

  window.addEventListener('dragenter', (e) => {
    if (!state.authenticated || !e.dataTransfer || !e.dataTransfer.types.includes('Files')) return;
    e.preventDefault();
    dragDepth++;
    showDrop(true);
  });
  window.addEventListener('dragover', (e) => {
    if (!state.authenticated || !e.dataTransfer || !e.dataTransfer.types.includes('Files')) return;
    e.preventDefault();
  });
  window.addEventListener('dragleave', (e) => {
    if (!state.authenticated) return;
    dragDepth = Math.max(0, dragDepth - 1);
    if (dragDepth === 0) showDrop(false);
  });
  window.addEventListener('drop', (e) => {
    if (!state.authenticated || !e.dataTransfer || !e.dataTransfer.types.includes('Files')) return;
    e.preventDefault();
    dragDepth = 0;
    showDrop(false);
    enqueueDataTransfer(e.dataTransfer, state.mount, state.path);
  });

  // Global keyboard shortcuts
  window.addEventListener('keydown', (e) => {
    if (!state.authenticated) return;
    const tag = (document.activeElement && document.activeElement.tagName) || '';
    const typing = tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT';

    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      if (isPaletteOpen()) closePalette();
      else openPalette();
      return;
    }
    if (e.key === 'Escape') {
      if (isPaletteOpen()) closePalette();
      else if (document.getElementById('modal-backdrop')) closeModal();
      else if (state.contextMenu || state.mobileSheetEntry) {
        state.contextMenu = null;
        state.mobileSheetEntry = null;
        render();
      } else {
        closePreview();
      }
      return;
    }
    if (typing) return;

    if (e.key === '/' && state.view === 'files') {
      const si = document.getElementById('search-input');
      if (si) { e.preventDefault(); si.focus(); }
    } else if (e.key === 'F2' && state.selected.size === 1) {
      const ent = findEntryByPath(Array.from(state.selected)[0]);
      if (ent) openRenameModal(ent, () => loadFiles(true));
    } else if (e.key === 'Delete' && state.selected.size > 0 && state.view === 'files') {
      openDeleteModal(Array.from(state.selected), () => loadFiles(true));
    }
  });
}

boot();
