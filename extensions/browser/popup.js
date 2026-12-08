// SuperSSS Grabber Popup Controller

const state = {
  tabId: -1,
  settings: {},
  mounts: [],
  items: [],
  selected: new Set(),
  filter: 'all',
  activeTab: 'grabber',
  queueTimer: null
};

const $ = (id) => document.getElementById(id);

function sendMsg(payload) {
  return new Promise((resolve) => {
    chrome.runtime.sendMessage(payload, (res) => {
      if (chrome.runtime.lastError) {
        resolve({ ok: false, error: chrome.runtime.lastError.message });
      } else {
        resolve(res || { ok: false, error: 'no response' });
      }
    });
  });
}

function fmtBytes(n) {
  if (!n || n <= 0) return '—';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v >= 10 || i === 0 ? v.toFixed(0) : v.toFixed(1)} ${units[i]}`;
}

function esc(s) {
  return String(s || '').replace(/[&<>"']/g, (c) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
  }[c]));
}

let toastTimer = null;
function showToast(msg, isErr = false) {
  const el = $('toast');
  el.textContent = msg;
  el.className = isErr ? 'toast err' : 'toast';
  el.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { el.hidden = true; }, 2400);
}

function filteredItems() {
  if (state.filter === 'all') return state.items;
  if (state.filter === 'file') return state.items.filter((i) => i.category === 'file' || i.category === 'audio');
  return state.items.filter((i) => i.category === state.filter);
}

function updateSelectionUI() {
  const visible = filteredItems();
  const count = visible.filter((i) => state.selected.has(i.url)).length;
  $('selCount').textContent = `${count} selected`;
  $('btnSendSelected').disabled = count === 0;
  $('chkAll').checked = visible.length > 0 && count === visible.length;
}

function renderGrabList() {
  const list = $('grabList');
  const visible = filteredItems();
  if (visible.length === 0) {
    list.innerHTML = `<div class="empty">No media captured yet. Play video or click Scan.</div>`;
    updateSelectionUI();
    return;
  }

  list.innerHTML = visible.map((it, idx) => {
    const checked = state.selected.has(it.url) ? 'checked' : '';
    const tagLabel = it.category === 'hls' ? 'HLS' : it.category === 'video' ? 'VID' : it.category === 'audio' ? 'AUD' : 'FILE';
    const meta = [it.host, fmtBytes(it.size)].filter(Boolean).join(' · ');
    return `
      <div class="row" data-idx="${idx}">
        <input type="checkbox" class="row-chk" data-url="${esc(it.url)}" ${checked} />
        <div class="row-main">
          <div class="row-top">
            <span class="tag ${esc(it.category)}">${tagLabel}</span>
            <span class="fname" title="${esc(it.url)}">${esc(it.filename)}</span>
          </div>
          <div class="row-meta">${esc(meta)}</div>
        </div>
        <button class="icon-btn btn-one" data-url="${esc(it.url)}" title="Send to VPS">
          <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8">
            <path d="M12 3v12m0 0l-5-5m5 5l5-5M4 20h16"/>
          </svg>
        </button>
      </div>
    `;
  }).join('');

  list.querySelectorAll('.row-chk').forEach((chk) => {
    chk.addEventListener('change', () => {
      const u = chk.dataset.url;
      if (chk.checked) state.selected.add(u);
      else state.selected.delete(u);
      updateSelectionUI();
    });
  });

  list.querySelectorAll('.btn-one').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const item = state.items.find((x) => x.url === btn.dataset.url);
      if (!item) return;
      await sendToVPS([item]);
    });
  });

  updateSelectionUI();
}

async function sendToVPS(items) {
  if (!state.settings.serverUrl || !state.settings.apiKey) {
    switchTab('settings');
    showToast('Configure Server URL & API Key first', true);
    return;
  }
  const res = await sendMsg({
    type: 'sendItems',
    items,
    mount: $('selMount').value,
    dir: $('inpDir').value.trim() || '/Downloads'
  });
  if (!res.ok) {
    showToast(res.error || 'Send failed', true);
    return;
  }
  showToast(`Queued ${items.length} item${items.length > 1 ? 's' : ''} on VPS`);
}

function renderMounts(mounts) {
  state.mounts = mounts || [];
  const sel = $('selMount');
  const current = state.settings.defaultMount || '';
  if (state.mounts.length === 0) {
    sel.innerHTML = `<option value="">Default mount</option>`;
    return;
  }
  sel.innerHTML = state.mounts.map((m) => {
    const selected = m.id === current ? 'selected' : '';
    return `<option value="${esc(m.id)}" ${selected}>${esc(m.name)}</option>`;
  }).join('');
}

async function checkConnection(silent = true) {
  const dot = $('connDot');
  if (!state.settings.serverUrl || !state.settings.apiKey) {
    dot.className = 'conn-dot';
    dot.title = 'Not configured';
    return false;
  }
  const res = await sendMsg({ type: 'testConnection' });
  if (res.ok) {
    dot.className = 'conn-dot online';
    dot.title = `Connected (${(res.mounts || []).length} mounts)`;
    renderMounts(res.mounts || []);
    return true;
  }
  dot.className = 'conn-dot error';
  dot.title = res.error || 'Connection error';
  if (!silent) showToast(res.error || 'Connection failed', true);
  return false;
}

async function loadQueue() {
  const list = $('queueList');
  if (!state.settings.serverUrl || !state.settings.apiKey) {
    list.innerHTML = `<div class="empty">Configure Server URL & API Key in Settings.</div>`;
    return;
  }
  const res = await sendMsg({ type: 'getQueue' });
  if (!res.ok) {
    list.innerHTML = `<div class="empty">${esc(res.error || 'Failed to load queue')}</div>`;
    return;
  }
  const jobs = res.items || [];
  const active = jobs.filter((j) => j.status === 'downloading' || j.status === 'syncing' || j.status === 'queued').length;
  $('queueSummary').textContent = `${active} active · ${jobs.length} total`;

  if (jobs.length === 0) {
    list.innerHTML = `<div class="empty">Queue empty.</div>`;
    return;
  }

  list.innerHTML = jobs.map((j) => {
    const pct = Math.max(0, Math.min(100, j.progress || (j.status === 'done' ? 100 : 0)));
    const stCls = j.status === 'done' ? 'st-done' : j.status === 'failed' ? 'st-failed' : '';
    const speed = j.speed > 0 ? `${fmtBytes(j.speed)}/s` : '';
    const size = j.totalSize > 0 ? `${fmtBytes(j.downloaded)} / ${fmtBytes(j.totalSize)}` : fmtBytes(j.downloaded);
    const canPause = j.status === 'downloading' || j.status === 'queued';
    const canResume = j.status === 'paused' || j.status === 'failed';
    return `
      <div class="q-row">
        <div class="q-top">
          <span class="q-title" title="${esc(j.url)}">${esc(j.filename || j.host)}</span>
          <div class="q-actions">
            ${canPause ? `<button class="icon-btn q-act" data-act="pause" data-id="${esc(j.id)}" title="Pause">❚❚</button>` : ''}
            ${canResume ? `<button class="icon-btn q-act" data-act="resume" data-id="${esc(j.id)}" title="Resume">▶</button>` : ''}
            <button class="icon-btn danger q-act" data-act="delete" data-id="${esc(j.id)}" title="Remove">✕</button>
          </div>
        </div>
        <div class="q-bar"><div class="q-bar-fill ${j.status === 'failed' ? 'failed' : ''}" style="width:${pct}%"></div></div>
        <div class="q-meta">
          <span class="${stCls}">${esc(j.status)} ${pct}%</span>
          <span>${esc([size, speed].filter(Boolean).join(' · '))}</span>
        </div>
      </div>
    `;
  }).join('');

  list.querySelectorAll('.q-act').forEach((btn) => {
    btn.addEventListener('click', async () => {
      await sendMsg({ type: 'controlJob', action: btn.dataset.act, id: btn.dataset.id });
      loadQueue();
    });
  });
}

function switchTab(name) {
  state.activeTab = name;
  document.querySelectorAll('.tab').forEach((t) => {
    const active = t.dataset.tab === name;
    t.classList.toggle('active', active);
    t.setAttribute('aria-selected', String(active));
  });
  document.querySelectorAll('.panel').forEach((p) => {
    p.classList.toggle('active', p.id === `panel-${name}`);
  });
  clearInterval(state.queueTimer);
  if (name === 'queue') {
    loadQueue();
    state.queueTimer = setInterval(loadQueue, 2000);
  }
}

function hydrateSettingsForm() {
  const s = state.settings;
  $('cfgUrl').value = s.serverUrl || '';
  $('cfgKey').value = s.apiKey || '';
  $('cfgMount').value = s.defaultMount || '';
  $('cfgDir').value = s.defaultDir || '/Downloads';
  $('cfgCookies').checked = Boolean(s.forwardCookies);
  $('cfgIntercept').checked = Boolean(s.autoIntercept);
  $('cfgMinMB').value = s.minInterceptMB || 25;
  $('inpDir').value = s.defaultDir || '/Downloads';
}

function collectSettingsForm() {
  return {
    serverUrl: $('cfgUrl').value.trim(),
    apiKey: $('cfgKey').value.trim(),
    defaultMount: $('cfgMount').value.trim(),
    defaultDir: $('cfgDir').value.trim() || '/Downloads',
    forwardCookies: $('cfgCookies').checked,
    autoIntercept: $('cfgIntercept').checked,
    minInterceptMB: Math.max(1, parseInt($('cfgMinMB').value, 10) || 25)
  };
}

function bindEvents() {
  document.querySelectorAll('.tab').forEach((btn) => {
    btn.addEventListener('click', () => switchTab(btn.dataset.tab));
  });

  $('filterBar').querySelectorAll('.chip').forEach((chip) => {
    chip.addEventListener('click', () => {
      state.filter = chip.dataset.filter;
      $('filterBar').querySelectorAll('.chip').forEach((c) => c.classList.toggle('active', c === chip));
      renderGrabList();
    });
  });

  $('chkAll').addEventListener('change', () => {
    const visible = filteredItems();
    if ($('chkAll').checked) visible.forEach((i) => state.selected.add(i.url));
    else visible.forEach((i) => state.selected.delete(i.url));
    renderGrabList();
  });

  $('btnSendSelected').addEventListener('click', async () => {
    const items = filteredItems().filter((i) => state.selected.has(i.url));
    if (items.length === 0) return;
    await sendToVPS(items);
  });

  $('btnScan').addEventListener('click', async () => {
    const res = await sendMsg({ type: 'scanTab', tabId: state.tabId });
    if (!res.ok) {
      showToast(res.error || 'Scan failed', true);
      return;
    }
    state.items = res.items || [];
    renderGrabList();
    showToast(`Found ${state.items.length} item${state.items.length === 1 ? '' : 's'}`);
  });

  $('btnClear').addEventListener('click', async () => {
    await sendMsg({ type: 'clearTab', tabId: state.tabId });
    state.items = [];
    state.selected.clear();
    renderGrabList();
  });

  $('btnRefreshQueue').addEventListener('click', loadQueue);
  $('btnClearDone').addEventListener('click', async () => {
    await sendMsg({ type: 'controlJob', action: 'clear' });
    loadQueue();
  });

  $('btnToggleKey').addEventListener('click', () => {
    const inp = $('cfgKey');
    const hidden = inp.type === 'password';
    inp.type = hidden ? 'text' : 'password';
    $('btnToggleKey').textContent = hidden ? 'Hide' : 'Show';
  });

  $('btnTest').addEventListener('click', async () => {
    const st = $('cfgStatus');
    st.className = 'status-line mono';
    st.textContent = 'Testing...';
    const res = await sendMsg({ type: 'testConnection', settings: collectSettingsForm() });
    if (res.ok) {
      const names = (res.mounts || []).map((m) => m.name).join(', ') || '0 mounts';
      st.className = 'status-line mono ok';
      st.textContent = `Connected: ${names}`;
      renderMounts(res.mounts || []);
    } else {
      st.className = 'status-line mono err';
      st.textContent = res.error || 'Connection failed';
    }
  });

  $('settingsForm').addEventListener('submit', async (e) => {
    e.preventDefault();
    const res = await sendMsg({ type: 'saveSettings', settings: collectSettingsForm() });
    if (res.ok) {
      state.settings = res.settings;
      $('inpDir').value = state.settings.defaultDir || '/Downloads';
      $('cfgStatus').className = 'status-line mono ok';
      $('cfgStatus').textContent = 'Saved.';
      checkConnection(true);
    }
  });
}

async function init() {
  bindEvents();
  const res = await sendMsg({ type: 'getState' });
  if (res.ok) {
    state.tabId = res.tabId;
    state.settings = res.settings || {};
    state.items = res.items || [];
  }
  hydrateSettingsForm();
  renderGrabList();
  checkConnection(true);
}

init();
