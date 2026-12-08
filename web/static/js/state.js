// Central client state + lightweight pub/sub & toast notifications

const storedTheme = localStorage.getItem('sss_theme') || 'dark';
document.documentElement.dataset.theme = storedTheme;

export const state = {
  authenticated: false,
  username: '',
  primaryMount: '',
  chunkSize: 8 * 1024 * 1024,
  theme: storedTheme,

  view: 'files', // files | downloads | shares | trash
  viewMode: localStorage.getItem('sss_view_mode') || 'list', // list | grid
  sidebarOpen: false,

  mounts: [],
  mount: localStorage.getItem('sss_mount') || '',
  path: '/',
  entries: [],
  loadingFiles: false,
  searchQuery: '',
  searchResults: null,
  searchTruncated: false,

  sortBy: localStorage.getItem('sss_sort_by') || 'name', // name | size | modTime
  sortDir: localStorage.getItem('sss_sort_dir') || 'asc', // asc | desc
  selected: new Set(),

  downloads: [],
  capabilities: { hasYtDlp: false, hasFfmpeg: false },
  dlTab: 'all', // all | active | done | failed
  dlMode: 'auto', // auto | direct | media

  shares: [],
  sharesBaseUrl: '',
  trash: [],

  uploads: [], // local + server-tracked chunked upload tasks
  uploadDockCollapsed: false,

  contextMenu: null, // { x, y, entry }
  mobileSheetEntry: null,
};

const listeners = new Set();

export function subscribe(fn) {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

export function notify(topic = 'all') {
  for (const fn of listeners) fn(topic);
}

export function setTheme(next) {
  state.theme = next === 'light' ? 'light' : 'dark';
  document.documentElement.dataset.theme = state.theme;
  localStorage.setItem('sss_theme', state.theme);
  notify('theme');
}

export function toggleTheme() {
  setTheme(state.theme === 'dark' ? 'light' : 'dark');
}

export function setViewMode(mode) {
  state.viewMode = mode === 'grid' ? 'grid' : 'list';
  localStorage.setItem('sss_view_mode', state.viewMode);
  notify('files');
}

export function activeMountObj() {
  return state.mounts.find((m) => m.id === state.mount) || state.mounts[0] || null;
}

export function sortedEntries(list = state.entries) {
  const arr = [...list];
  const dir = state.sortDir === 'desc' ? -1 : 1;
  arr.sort((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
    if (state.sortBy === 'size') return (a.size - b.size) * dir;
    if (state.sortBy === 'modTime') return (new Date(a.modTime) - new Date(b.modTime)) * dir;
    return a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: 'base' }) * dir;
  });
  return arr;
}

export function toast(msg, isError = false) {
  const root = document.getElementById('toast-root');
  if (!root) return;
  const el = document.createElement('div');
  el.className = `toast${isError ? ' error' : ''}`;
  el.textContent = msg;
  root.appendChild(el);
  setTimeout(() => el.remove(), isError ? 4200 : 2600);
}

export async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    toast('Copied');
  } catch {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    document.execCommand('copy');
    ta.remove();
    toast('Copied');
  }
}
