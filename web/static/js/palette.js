// Vercel-style Ctrl+K / Cmd+K Command Palette

import { api, esc } from './api.js';
import { icon } from './icons.js';
import { state, toggleTheme } from './state.js';

let isOpen = false;
let activeIdx = 0;
let searchTimer = null;
let currentItems = [];
let callbacks = {};

export function initPalette(cb) {
  callbacks = cb || {};
}

export function openPalette() {
  isOpen = true;
  activeIdx = 0;
  renderPalette('');
  const inp = document.getElementById('palette-input');
  if (inp) inp.focus();
}

export function closePalette() {
  isOpen = false;
  if (searchTimer) clearTimeout(searchTimer);
  const root = document.getElementById('modal-root');
  if (root && root.querySelector('.palette-backdrop')) {
    root.innerHTML = '';
  }
}

export function isPaletteOpen() {
  return isOpen;
}

function buildCommands(query) {
  const q = query.trim();
  const low = q.toLowerCase();
  const list = [];

  if (/^https?:\/\//i.test(q)) {
    list.push({
      label: `Download ${q.slice(0, 56)}`,
      hint: state.path,
      icon: 'download',
      run: () => callbacks.onDownloadURL && callbacks.onDownloadURL(q),
    });
  }

  const builtins = [
    { label: 'Files', hint: 'Go to files', icon: 'folder', run: () => callbacks.onView('files') },
    { label: 'Downloader', hint: 'Remote URL & HLS queue', icon: 'download', run: () => callbacks.onView('downloads') },
    { label: 'Shares & Drop-Box', hint: 'Public links', icon: 'share', run: () => callbacks.onView('shares') },
    { label: 'Trash', hint: 'Deleted items', icon: 'trash', run: () => callbacks.onView('trash') },
    { label: 'New folder', hint: state.path, icon: 'plus', run: () => callbacks.onNewFolder() },
    { label: 'API Keys & Grabber', hint: 'Extension & Aria2 RPC', icon: 'key', run: () => callbacks.onAPIKeys() },
    { label: 'Toggle theme', hint: state.theme === 'dark' ? 'Light' : 'Dark', icon: state.theme === 'dark' ? 'sun' : 'moon', run: () => toggleTheme() },
  ];

  for (const m of state.mounts) {
    builtins.push({
      label: `Switch mount: ${m.name}`,
      hint: m.path,
      icon: 'drive',
      run: () => callbacks.onSwitchMount(m.id),
    });
  }

  for (const item of builtins) {
    if (!low || item.label.toLowerCase().includes(low) || item.hint.toLowerCase().includes(low)) {
      list.push(item);
    }
  }
  return list;
}

function renderPalette(query, fileHits = []) {
  const root = document.getElementById('modal-root');
  if (!root) return;

  const cmds = buildCommands(query);
  const files = fileHits.map((f) => ({
    label: f.name,
    hint: f.path,
    icon: f.isDir ? 'folder' : (f.category === 'video' ? 'video' : 'file'),
    run: () => callbacks.onOpenEntry(f),
  }));

  currentItems = [...cmds, ...files];
  if (activeIdx >= currentItems.length) activeIdx = 0;

  let backdrop = root.querySelector('.palette-backdrop');
  if (!backdrop) {
    root.innerHTML = `<div class="palette-backdrop" id="palette-backdrop">
      <div class="palette">
        <div class="palette-input-row">
          <span class="muted">${icon('search', 15)}</span>
          <input id="palette-input" type="text" placeholder="Jump, search files, or paste URL..." autocomplete="off">
          <span class="mono subtle" style="font-size:10px">ESC</span>
        </div>
        <div class="palette-list" id="palette-list"></div>
      </div>
    </div>`;
    backdrop = root.querySelector('#palette-backdrop');
    backdrop.addEventListener('click', (e) => {
      if (e.target === backdrop) closePalette();
    });
    const inp = root.querySelector('#palette-input');
    inp.addEventListener('input', (e) => {
      activeIdx = 0;
      const val = e.target.value;
      renderPalette(val, []);
      if (searchTimer) clearTimeout(searchTimer);
      if (val.trim().length >= 2 && !/^https?:\/\//i.test(val.trim())) {
        searchTimer = setTimeout(async () => {
          try {
            const res = await api.search(state.mount, '/', val.trim(), 5, 12);
            if (isOpen && inp.value === val) {
              renderPalette(val, res.items || []);
            }
          } catch {
            // ignore
          }
        }, 200);
      }
    });
    inp.addEventListener('keydown', (e) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        closePalette();
      } else if (e.key === 'ArrowDown') {
        e.preventDefault();
        activeIdx = currentItems.length ? (activeIdx + 1) % currentItems.length : 0;
        renderListOnly();
      } else if (e.key === 'ArrowUp') {
        e.preventDefault();
        activeIdx = currentItems.length ? (activeIdx - 1 + currentItems.length) % currentItems.length : 0;
        renderListOnly();
      } else if (e.key === 'Enter' && currentItems[activeIdx]) {
        e.preventDefault();
        const chosen = currentItems[activeIdx];
        closePalette();
        chosen.run();
      }
    });
  }
  renderListOnly();
}

function renderListOnly() {
  const listEl = document.getElementById('palette-list');
  if (!listEl) return;
  if (!currentItems.length) {
    listEl.innerHTML = `<div class="muted" style="padding:20px;text-align:center;font-size:12px">No matches</div>`;
    return;
  }
  listEl.innerHTML = currentItems
    .map((it, idx) => `<button class="palette-item ${idx === activeIdx ? 'active' : ''}" data-pal-idx="${idx}">
      <span style="display:inline-flex;align-items:center;gap:10px;min-width:0">
        <span class="${idx === activeIdx ? 'accent' : 'muted'}">${icon(it.icon, 14)}</span>
        <span class="truncate">${esc(it.label)}</span>
      </span>
      <span class="mono subtle truncate" style="font-size:11px;max-width:42%">${esc(it.hint)}</span>
    </button>`)
    .join('');

  listEl.querySelectorAll('[data-pal-idx]').forEach((btn) => {
    btn.onclick = () => {
      const idx = Number(btn.dataset.palIdx);
      const chosen = currentItems[idx];
      closePalette();
      if (chosen) chosen.run();
    };
  });
}
