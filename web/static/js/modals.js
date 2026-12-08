// Modals: New Folder, Rename, Batch Rename, Move/Copy, Share & Drop-Box, API Keys & Grabber, Delete

import { api, esc, formatDate } from './api.js';
import { icon } from './icons.js';
import { copyText, state, toast } from './state.js';

export function closeModal() {
  const root = document.getElementById('modal-root');
  if (root) root.innerHTML = '';
}

function openShell(title, bodyHTML, footHTML, large = false) {
  const root = document.getElementById('modal-root');
  if (!root) return null;
  root.innerHTML = `<div class="modal-backdrop" id="modal-backdrop">
    <div class="modal ${large ? 'modal-lg' : ''}">
      <div class="modal-hdr">
        <span>${esc(title)}</span>
        <button class="btn btn-icon btn-ghost" id="modal-x">${icon('close', 15)}</button>
      </div>
      <div class="modal-body" id="modal-body">${bodyHTML}</div>
      ${footHTML ? `<div class="modal-foot" id="modal-foot">${footHTML}</div>` : ''}
    </div>
  </div>`;
  const bd = root.querySelector('#modal-backdrop');
  bd.addEventListener('click', (e) => {
    if (e.target === bd) closeModal();
  });
  root.querySelector('#modal-x').onclick = closeModal;
  return root;
}

export function openNewFolderModal(onDone) {
  const root = openShell(
    'New folder',
    `<form id="nf-form" class="field">
      <label class="field-label">Name</label>
      <input class="input" id="nf-input" placeholder="folder-name" required autocomplete="off">
    </form>`,
    `<button class="btn" id="nf-cancel">Cancel</button>
     <button class="btn btn-neon" id="nf-submit">Create</button>`
  );
  const inp = root.querySelector('#nf-input');
  inp.focus();
  root.querySelector('#nf-cancel').onclick = closeModal;
  const submit = async () => {
    const name = inp.value.trim();
    if (!name) return;
    try {
      await api.mkdir(state.mount, state.path, name);
      closeModal();
      toast('Folder created');
      if (onDone) onDone();
    } catch (err) {
      toast(err.message, true);
    }
  };
  root.querySelector('#nf-submit').onclick = submit;
  root.querySelector('#nf-form').onsubmit = (e) => { e.preventDefault(); submit(); };
}

export function openRenameModal(entry, onDone) {
  const root = openShell(
    'Rename',
    `<form id="rn-form" class="field">
      <label class="field-label">New name</label>
      <input class="input" id="rn-input" value="${esc(entry.name)}" required autocomplete="off">
    </form>`,
    `<button class="btn" id="rn-cancel">Cancel</button>
     <button class="btn btn-neon" id="rn-submit">Rename</button>`
  );
  const inp = root.querySelector('#rn-input');
  inp.focus();
  const dot = entry.isDir ? -1 : entry.name.lastIndexOf('.');
  inp.setSelectionRange(0, dot > 0 ? dot : entry.name.length);
  root.querySelector('#rn-cancel').onclick = closeModal;
  const submit = async () => {
    const val = inp.value.trim();
    if (!val || val === entry.name) return closeModal();
    try {
      await api.rename(entry.mount, entry.path, val);
      closeModal();
      toast('Renamed');
      if (onDone) onDone();
    } catch (err) {
      toast(err.message, true);
    }
  };
  root.querySelector('#rn-submit').onclick = submit;
  root.querySelector('#rn-form').onsubmit = (e) => { e.preventDefault(); submit(); };
}

export function openBatchRenameModal(paths, onDone) {
  const root = openShell(
    `Batch rename (${paths.length})`,
    `<div style="display:grid;grid-template-columns:1fr 1fr;gap:10px">
      <div class="field"><label class="field-label">Find</label><input class="input mono" id="br-find" placeholder="pattern"></div>
      <div class="field"><label class="field-label">Replace</label><input class="input mono" id="br-replace" placeholder="replacement"></div>
      <div class="field"><label class="field-label">Prefix</label><input class="input mono" id="br-prefix" placeholder="prefix_"></div>
      <div class="field"><label class="field-label">Suffix</label><input class="input mono" id="br-suffix" placeholder="_suffix"></div>
    </div>
    <div style="display:flex;flex-wrap:wrap;gap:14px;align-items:center;font-size:12px">
      <label style="display:inline-flex;align-items:center;gap:6px;cursor:pointer"><input type="checkbox" id="br-regex"> Regex</label>
      <label style="display:inline-flex;align-items:center;gap:6px;cursor:pointer"><input type="checkbox" id="br-num"> Numbering</label>
      <label style="display:inline-flex;align-items:center;gap:6px;cursor:pointer"><input type="checkbox" id="br-ext" checked> Keep ext</label>
      <span style="display:inline-flex;align-items:center;gap:6px">Start <input class="input mono" id="br-start" type="number" value="1" style="width:64px;height:28px;padding:0 6px"></span>
      <span style="display:inline-flex;align-items:center;gap:6px">Pad <input class="input mono" id="br-pad" type="number" value="2" min="1" max="8" style="width:52px;height:28px;padding:0 6px"></span>
    </div>
    <div id="br-preview" style="border:1px solid var(--border-subtle);max-height:240px;overflow-y:auto"></div>`,
    `<span class="mono muted" id="br-status" style="font-size:11px">Preview</span>
     <div style="display:flex;gap:8px">
       <button class="btn" id="br-cancel">Cancel</button>
       <button class="btn btn-neon" id="br-apply">Apply</button>
     </div>`,
    true
  );

  root.querySelector('#br-cancel').onclick = closeModal;
  const applyBtn = root.querySelector('#br-apply');
  const prevBox = root.querySelector('#br-preview');
  const statusEl = root.querySelector('#br-status');

  const payload = (dryRun) => ({
    mount: state.mount,
    paths,
    find: root.querySelector('#br-find').value,
    replace: root.querySelector('#br-replace').value,
    useRegex: root.querySelector('#br-regex').checked,
    prefix: root.querySelector('#br-prefix').value,
    suffix: root.querySelector('#br-suffix').value,
    numbering: root.querySelector('#br-num').checked,
    startAt: Number(root.querySelector('#br-start').value) || 0,
    padDigits: Number(root.querySelector('#br-pad').value) || 2,
    keepExt: root.querySelector('#br-ext').checked,
    dryRun,
  });

  let timer = null;
  const runPreview = async () => {
    try {
      const res = await api.batchRename(payload(true));
      const changed = (res.items || []).filter((i) => i.changed).length;
      statusEl.textContent = res.hasConflicts ? 'Conflicts detected' : `${changed} changed`;
      statusEl.className = `mono ${res.hasConflicts ? 'danger' : 'accent'}`;
      applyBtn.disabled = res.hasConflicts || changed === 0;
      prevBox.innerHTML = (res.items || [])
        .map((it) => `<div style="display:grid;grid-template-columns:1fr 20px 1fr;gap:8px;padding:8px 12px;border-bottom:1px solid var(--border-row);font-family:var(--font-mono);font-size:11px;align-items:center">
          <span class="truncate muted">${esc(it.oldName)}</span>
          <span class="subtle">→</span>
          <span class="truncate ${it.conflict ? 'danger' : it.changed ? 'accent' : 'muted'}">${esc(it.newName)}${it.error ? ` (${esc(it.error)})` : ''}</span>
        </div>`)
        .join('');
    } catch (err) {
      statusEl.textContent = err.message;
      statusEl.className = 'mono danger';
      applyBtn.disabled = true;
    }
  };

  const schedule = () => {
    if (timer) clearTimeout(timer);
    timer = setTimeout(runPreview, 160);
  };

  root.querySelectorAll('input').forEach((el) => el.addEventListener('input', schedule));
  root.querySelectorAll('input[type="checkbox"]').forEach((el) => el.addEventListener('change', schedule));
  runPreview();

  applyBtn.onclick = async () => {
    try {
      await api.batchRename(payload(false));
      closeModal();
      toast('Batch renamed');
      if (onDone) onDone();
    } catch (err) {
      toast(err.message, true);
    }
  };
}

export function openMoveCopyModal(mode, paths, onDone) {
  let dstMount = state.mount;
  let dstDir = state.path;

  const title = mode === 'copy' ? `Copy ${paths.length} item(s)` : `Move ${paths.length} item(s)`;
  const mountOpts = state.mounts
    .map((m) => `<option value="${esc(m.id)}" ${m.id === dstMount ? 'selected' : ''}>${esc(m.name)}</option>`)
    .join('');

  const root = openShell(
    title,
    `${state.mounts.length > 1 ? `<div class="field"><label class="field-label">Mount</label><select class="select" id="mc-mount">${mountOpts}</select></div>` : ''}
    <div style="display:flex;align-items:center;justify-content:space-between;padding:8px 10px;background:var(--bg-canvas);border:1px solid var(--border-subtle)">
      <span class="mono truncate" id="mc-path" style="font-size:12px">${esc(dstDir)}</span>
      <button class="btn btn-sm" id="mc-up">Up</button>
    </div>
    <div id="mc-list" style="border:1px solid var(--border-subtle);max-height:240px;overflow-y:auto"></div>`,
    `<button class="btn" id="mc-cancel">Cancel</button>
     <button class="btn btn-neon" id="mc-ok">${mode === 'copy' ? 'Copy here' : 'Move here'}</button>`
  );

  const pathEl = root.querySelector('#mc-path');
  const listEl = root.querySelector('#mc-list');
  const mountSel = root.querySelector('#mc-mount');

  const loadDir = async () => {
    pathEl.textContent = dstDir;
    listEl.innerHTML = `<div class="muted" style="padding:14px;font-size:12px">Loading...</div>`;
    try {
      const res = await api.listFiles(dstMount, dstDir, false);
      const dirs = (res.items || []).filter((e) => e.isDir);
      if (!dirs.length) {
        listEl.innerHTML = `<div class="subtle" style="padding:14px;font-size:12px">No subfolders</div>`;
        return;
      }
      listEl.innerHTML = dirs
        .map((d) => `<button class="palette-item" data-dir="${esc(d.path)}">
          <span style="display:inline-flex;align-items:center;gap:8px;min-width:0">
            <span class="accent">${icon('folder', 14)}</span>
            <span class="truncate">${esc(d.name)}</span>
          </span>
          <span class="subtle">${icon('chevronRight', 13)}</span>
        </button>`)
        .join('');
      listEl.querySelectorAll('[data-dir]').forEach((b) => {
        b.onclick = () => {
          dstDir = b.dataset.dir;
          loadDir();
        };
      });
    } catch (err) {
      listEl.innerHTML = `<div class="danger" style="padding:14px;font-size:12px">${esc(err.message)}</div>`;
    }
  };

  if (mountSel) {
    mountSel.onchange = () => {
      dstMount = mountSel.value;
      dstDir = '/';
      loadDir();
    };
  }
  root.querySelector('#mc-up').onclick = () => {
    if (dstDir === '/') return;
    const parts = dstDir.split('/').filter(Boolean);
    parts.pop();
    dstDir = parts.length ? '/' + parts.join('/') : '/';
    loadDir();
  };
  root.querySelector('#mc-cancel').onclick = closeModal;
  root.querySelector('#mc-ok').onclick = async () => {
    try {
      if (mode === 'copy') await api.copy(state.mount, paths, dstMount, dstDir);
      else await api.move(state.mount, paths, dstMount, dstDir);
      closeModal();
      toast(mode === 'copy' ? 'Copied' : 'Moved');
      if (onDone) onDone();
    } catch (err) {
      toast(err.message, true);
    }
  };
  loadDir();
}

export function openShareModal(entry, defaultKind = 'share', onCreated) {
  const isDir = Boolean(entry.isDir);
  let kind = isDir ? defaultKind : 'share';

  const root = openShell(
    kind === 'dropbox' ? 'Create Drop-Box' : 'Share link',
    `${isDir ? `<div class="seg" style="width:100%">
      <button type="button" class="seg-btn ${kind === 'share' ? 'active-invert' : ''}" style="flex:1" data-sh-kind="share">Read-only Share</button>
      <button type="button" class="seg-btn ${kind === 'dropbox' ? 'active-invert' : ''}" style="flex:1" data-sh-kind="dropbox">Upload Drop-Box</button>
    </div>` : ''}
    <div class="mono muted truncate" style="font-size:11px;padding:8px 10px;background:var(--bg-canvas);border:1px solid var(--border-subtle)">${esc(entry.path)}</div>
    <div class="field">
      <label class="field-label">Expires</label>
      <div class="seg" id="sh-exp-seg">
        <button type="button" class="seg-btn" data-exp="1h" style="flex:1">1h</button>
        <button type="button" class="seg-btn" data-exp="24h" style="flex:1">24h</button>
        <button type="button" class="seg-btn active-invert" data-exp="7d" style="flex:1">7d</button>
        <button type="button" class="seg-btn" data-exp="30d" style="flex:1">30d</button>
        <button type="button" class="seg-btn" data-exp="never" style="flex:1">Never</button>
      </div>
    </div>
    <div class="field">
      <label class="field-label">Passcode (optional)</label>
      <input class="input" id="sh-pass" type="password" placeholder="Leave blank for open link">
    </div>
    <div style="display:grid;grid-template-columns:1fr 1fr;gap:10px" id="sh-limits">
      <div class="field">
        <label class="field-label" id="sh-lim-label">${kind === 'dropbox' ? 'Max uploads (0=∞)' : 'Max downloads (0=∞)'}</label>
        <input class="input mono" id="sh-max" type="number" min="0" value="0">
      </div>
      <div class="field ${kind === 'dropbox' ? '' : 'hidden'}" id="sh-size-wrap">
        <label class="field-label">Max file MB (0=∞)</label>
        <input class="input mono" id="sh-maxsize" type="number" min="0" value="0">
      </div>
    </div>
    <div id="sh-result" class="hidden" style="display:flex;gap:8px;align-items:center">
      <input class="input mono" id="sh-url-out" readonly>
      <button class="btn btn-neon" id="sh-copy-btn">${icon('copy', 13)} Copy</button>
    </div>`,
    `<button class="btn" id="sh-close">Close</button>
     <button class="btn btn-neon" id="sh-create">Generate link</button>`
  );

  let expiresIn = '7d';
  root.querySelectorAll('[data-exp]').forEach((b) => {
    b.onclick = () => {
      expiresIn = b.dataset.exp;
      root.querySelectorAll('[data-exp]').forEach((x) => x.classList.toggle('active-invert', x === b));
    };
  });

  root.querySelectorAll('[data-sh-kind]').forEach((b) => {
    b.onclick = () => {
      kind = b.dataset.shKind;
      root.querySelectorAll('[data-sh-kind]').forEach((x) => x.classList.toggle('active-invert', x === b));
      root.querySelector('#sh-lim-label').textContent = kind === 'dropbox' ? 'Max uploads (0=∞)' : 'Max downloads (0=∞)';
      root.querySelector('#sh-size-wrap').classList.toggle('hidden', kind !== 'dropbox');
    };
  });

  root.querySelector('#sh-close').onclick = closeModal;
  root.querySelector('#sh-create').onclick = async () => {
    try {
      const maxVal = Number(root.querySelector('#sh-max').value) || 0;
      const maxMB = Number(root.querySelector('#sh-maxsize').value) || 0;
      const res = await api.createShare({
        kind,
        mount: entry.mount,
        path: entry.path,
        expiresIn,
        password: root.querySelector('#sh-pass').value,
        maxDownloads: kind === 'share' ? maxVal : 0,
        maxUploads: kind === 'dropbox' ? maxVal : 0,
        maxFileSize: kind === 'dropbox' && maxMB > 0 ? maxMB * 1024 * 1024 : 0,
      });
      const outBox = root.querySelector('#sh-result');
      const outInput = root.querySelector('#sh-url-out');
      outBox.classList.remove('hidden');
      outInput.value = res.url;
      root.querySelector('#sh-copy-btn').onclick = () => copyText(res.url);
      copyText(res.url);
      if (onCreated) onCreated();
    } catch (err) {
      toast(err.message, true);
    }
  };
}

export function openDeleteModal(paths, onDone) {
  const root = openShell(
    `Delete ${paths.length} item(s)`,
    `<div class="muted" style="font-size:12px">${paths.length === 1 ? esc(paths[0]) : `${paths.length} selected items`}</div>`,
    `<button class="btn" id="del-cancel">Cancel</button>
     <div style="display:flex;gap:8px">
       <button class="btn" id="del-trash">${icon('trash', 13)} Move to Trash</button>
       <button class="btn btn-danger" id="del-perm">Delete permanently</button>
     </div>`
  );
  root.querySelector('#del-cancel').onclick = closeModal;
  const run = async (permanent) => {
    try {
      await api.deleteFiles(state.mount, paths, permanent);
      closeModal();
      toast(permanent ? 'Deleted' : 'Moved to Trash');
      if (onDone) onDone();
    } catch (err) {
      toast(err.message, true);
    }
  };
  root.querySelector('#del-trash').onclick = () => run(false);
  root.querySelector('#del-perm').onclick = () => run(true);
}

export async function openAPIKeysModal() {
  const root = openShell(
    'API Keys & Grabber',
    `<div style="display:flex;align-items:center;justify-content:space-between;gap:12px;padding:12px;background:var(--bg-canvas);border:1px solid var(--border-subtle)">
      <div style="min-width:0">
        <div style="font-weight:600">Browser Grabber Extension</div>
        <div class="mono muted" style="font-size:11px">Chrome / Edge / Brave / Firefox (MV3)</div>
      </div>
      <a class="btn btn-neon" href="/api/extension/download" download="supersss-grabber-extension.zip">${icon('download', 13)} Download (.zip)</a>
    </div>

    <div id="ak-endpoints" style="display:grid;grid-template-columns:1fr 1fr;gap:8px"></div>

    <form id="ak-form" style="display:flex;gap:8px;flex-wrap:wrap">
      <input class="input" id="ak-name" placeholder="Key label (e.g. Chrome Grabber)" style="flex:1;min-width:160px" required>
      <select class="select" id="ak-scope" style="width:155px">
        <option value="downloads:write">downloads:write</option>
        <option value="full">full</option>
      </select>
      <button type="submit" class="btn btn-primary">${icon('plus', 13)} New key</button>
    </form>

    <div id="ak-new" class="hidden" style="padding:10px;background:var(--accent-neon-dim);border:1px solid var(--accent-neon-border);display:flex;align-items:center;gap:8px">
      <input class="input mono" id="ak-raw" readonly style="height:32px;font-size:11px">
      <button class="btn btn-neon btn-sm" id="ak-copy-raw">${icon('copy', 12)} Copy</button>
    </div>

    <div id="ak-list" style="border:1px solid var(--border-subtle);max-height:220px;overflow-y:auto"></div>`,
    `<button class="btn" id="ak-close">Close</button>`,
    true
  );

  root.querySelector('#ak-close').onclick = closeModal;

  const renderKeys = async () => {
    try {
      const res = await api.listAPIKeys();
      const base = res.baseUrl || location.origin;
      root.querySelector('#ak-endpoints').innerHTML = `
        <div style="padding:8px 10px;background:var(--bg-canvas);border:1px solid var(--border-subtle)">
          <div class="mono subtle" style="font-size:10px">REST DOWNLOAD</div>
          <div class="mono truncate" style="font-size:11px;margin-top:2px">${esc(base)}/api/downloads</div>
        </div>
        <div style="padding:8px 10px;background:var(--bg-canvas);border:1px solid var(--border-subtle)">
          <div class="mono subtle" style="font-size:10px">ARIA2 JSON-RPC</div>
          <div class="mono truncate" style="font-size:11px;margin-top:2px">${esc(base)}/jsonrpc</div>
        </div>`;

      const list = res.keys || [];
      const listEl = root.querySelector('#ak-list');
      if (!list.length) {
        listEl.innerHTML = `<div class="muted" style="padding:16px;text-align:center;font-size:12px">No API keys</div>`;
        return;
      }
      listEl.innerHTML = list
        .map((k) => `<div style="display:flex;align-items:center;justify-content:space-between;gap:10px;padding:10px 12px;border-bottom:1px solid var(--border-row)">
          <div style="min-width:0">
            <div style="font-weight:500" class="truncate">${esc(k.name)}</div>
            <div class="mono muted" style="font-size:10px">${esc(k.prefix)}… · ${esc(k.scope)} · ${formatDate(k.createdAt)}</div>
          </div>
          <button class="btn btn-danger btn-sm" data-ak-del="${esc(k.id)}">Revoke</button>
        </div>`)
        .join('');

      listEl.querySelectorAll('[data-ak-del]').forEach((b) => {
        b.onclick = async () => {
          try {
            await api.revokeAPIKey(b.dataset.akDel);
            toast('Revoked');
            renderKeys();
          } catch (err) {
            toast(err.message, true);
          }
        };
      });
    } catch (err) {
      toast(err.message, true);
    }
  };

  root.querySelector('#ak-form').onsubmit = async (e) => {
    e.preventDefault();
    const name = root.querySelector('#ak-name').value.trim();
    const scope = root.querySelector('#ak-scope').value;
    if (!name) return;
    try {
      const res = await api.createAPIKey(name, scope);
      root.querySelector('#ak-name').value = '';
      const box = root.querySelector('#ak-new');
      const rawInp = root.querySelector('#ak-raw');
      box.classList.remove('hidden');
      rawInp.value = res.key;
      root.querySelector('#ak-copy-raw').onclick = () => copyText(res.key);
      copyText(res.key);
      renderKeys();
    } catch (err) {
      toast(err.message, true);
    }
  };

  renderKeys();
}
