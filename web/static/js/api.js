// SuperSSS REST API client & pure formatting helpers

const CSRF_HEADER = { 'X-Requested-With': 'SuperSSS' };

export function esc(str) {
  return String(str ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

export function formatBytes(bytes) {
  if (bytes == null || isNaN(bytes)) return '—';
  if (bytes === 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let idx = 0;
  let val = Number(bytes);
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val >= 100 || idx === 0 ? Math.round(val) : val.toFixed(1)} ${units[idx]}`;
}

export function formatSpeed(bps) {
  if (!bps || bps <= 0) return '';
  return `${formatBytes(bps)}/s`;
}

export function formatETA(sec) {
  if (!sec || sec <= 0) return '';
  if (sec < 60) return `${sec}s`;
  const m = Math.floor(sec / 60);
  const s = sec % 60;
  if (m < 60) return `${m}m ${s}s`;
  return `${Math.floor(m / 60)}h ${m % 60}m`;
}

export function formatDate(iso) {
  if (!iso) return '—';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return '—';
  const now = Date.now();
  const diff = now - d.getTime();
  if (diff >= 0 && diff < 60_000) return 'now';
  if (diff >= 0 && diff < 3_600_000) return `${Math.floor(diff / 60_000)}m ago`;
  if (diff >= 0 && diff < 86_400_000) return `${Math.floor(diff / 3_600_000)}h ago`;
  return d.toISOString().slice(0, 10);
}

export async function req(url, opts = {}) {
  const headers = { ...CSRF_HEADER, ...(opts.headers || {}) };
  let body = opts.body;
  if (body && typeof body === 'object' && !(body instanceof Blob) && !(body instanceof ArrayBuffer) && !(body instanceof FormData)) {
    headers['Content-Type'] = 'application/json';
    body = JSON.stringify(body);
  }
  const res = await fetch(url, {
    credentials: 'same-origin',
    ...opts,
    headers,
    body,
  });
  const text = await res.text();
  let data = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    data = { raw: text };
  }
  if (!res.ok) {
    const err = new Error((data && data.error) || `HTTP ${res.status}`);
    err.status = res.status;
    err.data = data;
    throw err;
  }
  return data;
}

export function qs(params) {
  const sp = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === null || v === '') continue;
    if (Array.isArray(v)) {
      for (const item of v) sp.append(k, item);
    } else {
      sp.set(k, String(v));
    }
  }
  const s = sp.toString();
  return s ? `?${s}` : '';
}

export const api = {
  // Auth
  me: () => req('/api/auth/me'),
  login: (username, password, remember) => req('/api/auth/login', { method: 'POST', body: { username, password, remember } }),
  logout: () => req('/api/auth/logout', { method: 'POST' }),

  // Mounts
  mounts: (refresh = false) => req(`/api/mounts${qs({ refresh: refresh ? 1 : '' })}`),

  // Files
  listFiles: (mount, path, refresh = false) => req(`/api/files${qs({ mount, path, refresh: refresh ? 1 : '' })}`),
  search: (mount, path, q, depth = 5, limit = 150) => req(`/api/search${qs({ mount, path, q, depth, limit })}`),
  mkdir: (mount, path, name) => req('/api/folders', { method: 'POST', body: { mount, path, name } }),
  rename: (mount, path, newName) => req('/api/files/rename', { method: 'POST', body: { mount, path, newName } }),
  batchRename: (payload) => req('/api/files/batch-rename', { method: 'POST', body: payload }),
  move: (mount, paths, dstMount, dstDir) => req('/api/files/move', { method: 'POST', body: { mount, paths, dstMount, dstDir } }),
  copy: (mount, paths, dstMount, dstDir) => req('/api/files/copy', { method: 'POST', body: { mount, paths, dstMount, dstDir } }),
  deleteFiles: (mount, paths, permanent = false) => req('/api/files/delete', { method: 'POST', body: { mount, paths, permanent } }),
  extract: (mount, path, dstDir = '') => req('/api/files/extract', { method: 'POST', body: { mount, path, dstDir } }),
  saveText: (mount, path, content) => req('/api/file/content', { method: 'PUT', body: { mount, path, content } }),
  checkSubtitle: (mount, path) => req(`/api/file/subtitle${qs({ mount, path, check: 1 })}`),
  createStreamURL: (mount, path) => req('/api/file/stream-url', { method: 'POST', body: { mount, path } }),
  rawURL: (mount, path) => `/api/file/raw${qs({ mount, path })}`,
  downloadURL: (mount, path) => `/api/file/download${qs({ mount, path })}`,
  subtitleURL: (mount, path) => `/api/file/subtitle${qs({ mount, path })}`,
  zipURL: (mount, paths) => `/api/files/zip${qs({ mount, path: paths })}`,

  // Trash
  listTrash: (mount) => req(`/api/trash${qs({ mount })}`),
  restoreTrash: (mount, id) => req('/api/trash/restore', { method: 'POST', body: { mount, id } }),
  deleteTrashItem: (mount, id) => req('/api/trash/delete', { method: 'POST', body: { mount, id } }),
  emptyTrash: (mount) => req('/api/trash/empty', { method: 'POST', body: { mount } }),

  // Uploads
  uploadInit: (payload) => req('/api/uploads/init', { method: 'POST', body: payload }),
  uploadChunk: (id, index, blob, signal) => req(`/api/uploads/${encodeURIComponent(id)}/chunk${qs({ index })}`, {
    method: 'PUT',
    body: blob,
    headers: { 'Content-Type': 'application/octet-stream' },
    signal,
  }),
  uploadComplete: (id) => req(`/api/uploads/${encodeURIComponent(id)}/complete`, { method: 'POST' }),
  uploadCancel: (id) => req(`/api/uploads/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  // Downloads
  listDownloads: () => req('/api/downloads'),
  enqueueDownload: (payload) => req('/api/downloads', { method: 'POST', body: payload }),
  pauseDownload: (id) => req(`/api/downloads/${encodeURIComponent(id)}/pause`, { method: 'POST' }),
  resumeDownload: (id) => req(`/api/downloads/${encodeURIComponent(id)}/resume`, { method: 'POST' }),
  deleteDownload: (id) => req(`/api/downloads/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  pauseAllDownloads: () => req('/api/downloads/pause-all', { method: 'POST' }),
  clearDownloads: () => req('/api/downloads/clear', { method: 'POST' }),

  // Shares & Drop-Box
  listShares: (kind = '') => req(`/api/shares${qs({ kind })}`),
  createShare: (payload) => req('/api/shares', { method: 'POST', body: payload }),
  revokeShare: (id) => req(`/api/shares/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  // API Keys
  listAPIKeys: () => req('/api/apikeys'),
  createAPIKey: (name, scope) => req('/api/apikeys', { method: 'POST', body: { name, scope } }),
  revokeAPIKey: (id) => req(`/api/apikeys/${encodeURIComponent(id)}`, { method: 'DELETE' }),
};
