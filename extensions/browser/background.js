// SuperSSS Browser Grabber — Manifest V3 Background Service Worker

const DEFAULT_SETTINGS = {
  serverUrl: '',
  apiKey: '',
  defaultMount: '',
  defaultDir: '/Downloads',
  forwardCookies: false,
  autoIntercept: false,
  minInterceptMB: 25
};

const EXT_HLS = /\.(m3u8|mpd)(\?|#|$)/i;
const EXT_VIDEO = /\.(mp4|webm|mkv|mov|m4v|avi|flv)(\?|#|$)/i;
const EXT_AUDIO = /\.(mp3|flac|m4a|wav|ogg|opus|aac)(\?|#|$)/i;
const EXT_FILE = /\.(zip|rar|7z|tar\.gz|tgz|tar|gz|bz2|xz|iso|dmg|apk|exe|msi|deb|rpm|pdf|epub)(\?|#|$)/i;
const IGNORE_SEG = /\.(ts|m4s|cmfv|cmfa|vtt|srt|key|png|jpe?g|gif|webp|svg|ico|css|woff2?|ttf|js)(\?|#|$)/i;

// Per-tab captured items: tabId -> Map<url, CapturedItem>
const capturedByTab = new Map();
// Transient request headers keyed by requestId
const reqHeaderCache = new Map();

function normalizeServerUrl(u) {
  return (u || '').trim().replace(/\/+$/, '');
}

async function getSettings() {
  const res = await chrome.storage.local.get('settings');
  return { ...DEFAULT_SETTINGS, ...(res.settings || {}) };
}

async function saveSettings(next) {
  const merged = {
    ...DEFAULT_SETTINGS,
    ...next,
    serverUrl: normalizeServerUrl(next.serverUrl),
    apiKey: (next.apiKey || '').trim(),
    defaultDir: (next.defaultDir || '/Downloads').trim() || '/',
    minInterceptMB: Math.max(1, Number(next.minInterceptMB) || 25)
  };
  await chrome.storage.local.set({ settings: merged });
  return merged;
}

function tabStorageKey(tabId) {
  return `tab_${tabId}`;
}

async function loadTabMap(tabId) {
  if (capturedByTab.has(tabId)) return capturedByTab.get(tabId);
  const map = new Map();
  try {
    if (chrome.storage.session) {
      const res = await chrome.storage.session.get(tabStorageKey(tabId));
      const arr = res[tabStorageKey(tabId)];
      if (Array.isArray(arr)) {
        for (const it of arr) {
          if (it && it.url) map.set(it.url, it);
        }
      }
    }
  } catch (_) {}
  capturedByTab.set(tabId, map);
  return map;
}

async function persistTabMap(tabId, map) {
  try {
    if (chrome.storage.session) {
      await chrome.storage.session.set({
        [tabStorageKey(tabId)]: Array.from(map.values())
      });
    }
  } catch (_) {}
}

function updateBadge(tabId, count) {
  if (tabId < 0) return;
  const text = count > 0 ? (count > 99 ? '99+' : String(count)) : '';
  try {
    chrome.action.setBadgeText({ tabId, text });
    chrome.action.setBadgeBackgroundColor({ tabId, color: '#00E599' });
    if (chrome.action.setBadgeTextColor) {
      chrome.action.setBadgeTextColor({ tabId, color: '#000000' });
    }
  } catch (_) {}
}

function flashBadge(text, color) {
  try {
    chrome.action.setBadgeText({ text });
    chrome.action.setBadgeBackgroundColor({ color });
    if (chrome.action.setBadgeTextColor) {
      chrome.action.setBadgeTextColor({ color: '#000000' });
    }
    setTimeout(() => {
      chrome.action.setBadgeText({ text: '' });
    }, 2200);
  } catch (_) {}
}

function classifyByUrl(url) {
  if (!url || !/^https?:\/\//i.test(url)) return null;
  if (EXT_HLS.test(url)) return 'hls';
  if (EXT_VIDEO.test(url)) return 'video';
  if (EXT_AUDIO.test(url)) return 'audio';
  if (EXT_FILE.test(url)) return 'file';
  return null;
}

function classifyByMime(mime, size, hasAttachment, url) {
  const m = (mime || '').split(';')[0].trim().toLowerCase();
  if (!m) return null;
  if (m === 'application/vnd.apple.mpegurl' || m === 'application/x-mpegurl' || m === 'audio/mpegurl' || m === 'application/dash+xml') {
    return 'hls';
  }
  if (m.startsWith('video/')) {
    if (m === 'video/mp2t' && IGNORE_SEG.test(url)) return null; // skip raw HLS segments
    return 'video';
  }
  if (m.startsWith('audio/')) return 'audio';
  if (
    m === 'application/zip' ||
    m === 'application/x-rar-compressed' ||
    m === 'application/x-7z-compressed' ||
    m === 'application/gzip' ||
    m === 'application/x-tar' ||
    m === 'application/x-iso9660-image' ||
    m === 'application/vnd.android.package-archive'
  ) {
    return 'file';
  }
  if ((m === 'application/octet-stream' || hasAttachment) && (size >= 2 * 1024 * 1024 || hasAttachment)) {
    if (IGNORE_SEG.test(url)) return null;
    return 'file';
  }
  return null;
}

function extractFilename(url, contentDisposition, category) {
  if (contentDisposition) {
    const utf8 = contentDisposition.match(/filename\*\s*=\s*UTF-8''([^;\r\n]+)/i);
    if (utf8 && utf8[1]) {
      try { return decodeURIComponent(utf8[1].replace(/["']/g, '')).trim(); } catch (_) {}
    }
    const plain = contentDisposition.match(/filename\s*=\s*"?([^";\r\n]+)"?/i);
    if (plain && plain[1]) return plain[1].trim();
  }
  try {
    const parsed = new URL(url);
    const seg = decodeURIComponent(parsed.pathname.split('/').filter(Boolean).pop() || '');
    if (seg && seg.length <= 160) return seg;
    return parsed.hostname + (category === 'hls' ? '.m3u8' : '.bin');
  } catch (_) {
    return 'download';
  }
}

function hostOf(url) {
  try {
    return new URL(url).hostname;
  } catch (_) {
    return '';
  }
}

async function recordItem(tabId, item) {
  if (tabId < 0 || !item || !item.url || !/^https?:\/\//i.test(item.url)) return;
  const map = await loadTabMap(tabId);
  const existing = map.get(item.url);
  const merged = {
    url: item.url,
    host: item.host || hostOf(item.url),
    filename: item.filename || existing?.filename || extractFilename(item.url, '', item.category),
    category: item.category || existing?.category || 'file',
    mime: item.mime || existing?.mime || '',
    size: item.size > 0 ? item.size : (existing?.size || 0),
    headers: { ...(existing?.headers || {}), ...(item.headers || {}) },
    ts: existing?.ts || Date.now()
  };
  map.set(item.url, merged);
  // Keep latest 120 items per tab
  if (map.size > 120) {
    const firstKey = map.keys().next().value;
    map.delete(firstKey);
  }
  updateBadge(tabId, map.size);
  await persistTabMap(tabId, map);
}

// 1. Capture outgoing request headers & match obvious media/file URLs
const onBeforeSend = (details) => {
  if (details.tabId < 0 || !/^https?:\/\//i.test(details.url)) return;
  const hdrs = {};
  for (const h of details.requestHeaders || []) {
    const name = h.name.toLowerCase();
    if (name === 'referer') hdrs.Referer = h.value;
    else if (name === 'origin') hdrs.Origin = h.value;
    else if (name === 'user-agent') hdrs['User-Agent'] = h.value;
  }
  if (Object.keys(hdrs).length > 0) {
    reqHeaderCache.set(details.requestId, hdrs);
    if (reqHeaderCache.size > 400) {
      const k = reqHeaderCache.keys().next().value;
      reqHeaderCache.delete(k);
    }
  }
  if (IGNORE_SEG.test(details.url)) return;
  const cat = classifyByUrl(details.url);
  if (cat) {
    recordItem(details.tabId, {
      url: details.url,
      category: cat,
      filename: extractFilename(details.url, '', cat),
      headers: hdrs
    });
  }
};

try {
  chrome.webRequest.onBeforeSendHeaders.addListener(
    onBeforeSend,
    { urls: ['http://*/*', 'https://*/*'] },
    ['requestHeaders', 'extraHeaders']
  );
} catch (_) {
  chrome.webRequest.onBeforeSendHeaders.addListener(
    onBeforeSend,
    { urls: ['http://*/*', 'https://*/*'] },
    ['requestHeaders']
  );
}

// 2. Inspect response headers for MIME type, Content-Length, Content-Disposition
chrome.webRequest.onHeadersReceived.addListener(
  (details) => {
    if (details.tabId < 0 || details.statusCode < 200 || details.statusCode >= 400) return;
    const reqHdrs = reqHeaderCache.get(details.requestId) || {};
    reqHeaderCache.delete(details.requestId);

    let mime = '';
    let size = 0;
    let cd = '';
    for (const h of details.responseHeaders || []) {
      const name = h.name.toLowerCase();
      if (name === 'content-type') mime = h.value || '';
      else if (name === 'content-length') size = parseInt(h.value || '0', 10) || 0;
      else if (name === 'content-disposition') cd = h.value || '';
    }
    const hasAttachment = /attachment/i.test(cd);
    const cat = classifyByMime(mime, size, hasAttachment, details.url) || classifyByUrl(details.url);
    if (!cat) return;

    // Skip tiny audio/video probes (< 128 KB) unless HLS manifest
    if (cat !== 'hls' && size > 0 && size < 128 * 1024 && !hasAttachment) return;

    recordItem(details.tabId, {
      url: details.url,
      category: cat,
      mime: mime.split(';')[0].trim(),
      size,
      filename: extractFilename(details.url, cd, cat),
      headers: reqHdrs
    });
  },
  { urls: ['http://*/*', 'https://*/*'] },
  ['responseHeaders']
);

// 3. Clean up per-tab captures on tab close or top-level navigation
chrome.tabs.onRemoved.addListener((tabId) => {
  capturedByTab.delete(tabId);
  try { chrome.storage.session?.remove(tabStorageKey(tabId)); } catch (_) {}
});

chrome.tabs.onUpdated.addListener((tabId, changeInfo) => {
  if (changeInfo.status === 'loading' && changeInfo.url) {
    capturedByTab.delete(tabId);
    updateBadge(tabId, 0);
    try { chrome.storage.session?.remove(tabStorageKey(tabId)); } catch (_) {}
  }
});

// 4. Context Menu: Right-click "Send to SuperSSS"
chrome.runtime.onInstalled.addListener(() => {
  chrome.contextMenus.removeAll(() => {
    chrome.contextMenus.create({
      id: 'supersss-send',
      title: 'Send to SuperSSS',
      contexts: ['link', 'video', 'audio', 'image']
    });
  });
});

chrome.contextMenus.onClicked.addListener(async (info, tab) => {
  if (info.menuItemId !== 'supersss-send') return;
  const targetUrl = info.linkUrl || info.srcUrl;
  if (!targetUrl || !/^https?:\/\//i.test(targetUrl)) return;
  const settings = await getSettings();
  if (!settings.serverUrl || !settings.apiKey) {
    flashBadge('CFG', '#FF4D4D');
    return;
  }
  const cat = classifyByUrl(targetUrl) || 'file';
  const headers = {};
  if (tab && tab.url && /^https?:\/\//i.test(tab.url)) headers.Referer = tab.url;
  try {
    await sendItemsToServer(settings, [{
      url: targetUrl,
      filename: extractFilename(targetUrl, '', cat),
      category: cat,
      headers
    }], settings.defaultMount, settings.defaultDir);
    flashBadge('OK', '#00E599');
  } catch (_) {
    flashBadge('ERR', '#FF4D4D');
  }
});

// 5. Optional Auto-Intercept for large browser downloads
chrome.downloads.onCreated.addListener(async (dl) => {
  try {
    const settings = await getSettings();
    if (!settings.autoIntercept || !settings.serverUrl || !settings.apiKey) return;
    const targetUrl = dl.finalUrl || dl.url;
    if (!targetUrl || !/^https?:\/\//i.test(targetUrl)) return;
    // Never intercept downloads coming from the SuperSSS server itself
    if (targetUrl.startsWith(settings.serverUrl)) return;
    const minBytes = (settings.minInterceptMB || 25) * 1024 * 1024;
    if (dl.fileSize <= 0 || dl.fileSize < minBytes) return;

    await chrome.downloads.cancel(dl.id);
    try { await chrome.downloads.erase({ id: dl.id }); } catch (_) {}

    const headers = {};
    if (dl.referrer && /^https?:\/\//i.test(dl.referrer)) headers.Referer = dl.referrer;
    await sendItemsToServer(settings, [{
      url: targetUrl,
      filename: dl.filename ? dl.filename.split(/[\\/]/).pop() : extractFilename(targetUrl, '', 'file'),
      category: 'file',
      headers
    }], settings.defaultMount, settings.defaultDir);
    flashBadge('VPS', '#00E599');
  } catch (_) {}
});

// 6. SuperSSS API Client
async function attachCookiesIfEnabled(settings, url, headers) {
  const out = { ...(headers || {}) };
  if (!settings.forwardCookies) return out;
  try {
    const cookies = await chrome.cookies.getAll({ url });
    if (cookies && cookies.length > 0) {
      out.Cookie = cookies.map((c) => `${c.name}=${c.value}`).join('; ');
    }
  } catch (_) {}
  return out;
}

async function apiRequest(settings, path, opts = {}) {
  const base = normalizeServerUrl(settings.serverUrl);
  if (!base) throw new Error('Server URL not configured');
  if (!settings.apiKey) throw new Error('API key not configured');

  const res = await fetch(`${base}${path}`, {
    method: opts.method || 'GET',
    headers: {
      'Authorization': `Bearer ${settings.apiKey}`,
      ...(opts.body ? { 'Content-Type': 'application/json' } : {})
    },
    body: opts.body ? JSON.stringify(opts.body) : undefined
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `HTTP ${res.status}`);
  }
  return data;
}

async function sendItemsToServer(settings, items, mount, dir) {
  const payloadItems = [];
  for (const it of items) {
    const hdrs = await attachCookiesIfEnabled(settings, it.url, it.headers);
    payloadItems.push({
      url: it.url,
      filename: it.filename || '',
      mode: it.category === 'hls' ? 'hls' : 'auto',
      headers: hdrs
    });
  }
  return apiRequest(settings, '/api/downloads', {
    method: 'POST',
    body: {
      mount: mount || settings.defaultMount || '',
      dir: dir || settings.defaultDir || '/Downloads',
      items: payloadItems
    }
  });
}

// 7. Popup Message Router
chrome.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
  (async () => {
    try {
      switch (msg.type) {
        case 'getState': {
          const settings = await getSettings();
          const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
          const tabId = tab ? tab.id : -1;
          const map = tabId >= 0 ? await loadTabMap(tabId) : new Map();
          const items = Array.from(map.values()).sort((a, b) => b.ts - a.ts);
          sendResponse({ ok: true, settings, tabId, tabUrl: tab?.url || '', items });
          return;
        }
        case 'saveSettings': {
          const saved = await saveSettings(msg.settings || {});
          sendResponse({ ok: true, settings: saved });
          return;
        }
        case 'clearTab': {
          const tabId = msg.tabId;
          if (tabId >= 0) {
            capturedByTab.set(tabId, new Map());
            updateBadge(tabId, 0);
            try { await chrome.storage.session?.remove(tabStorageKey(tabId)); } catch (_) {}
          }
          sendResponse({ ok: true });
          return;
        }
        case 'scanTab': {
          const tabId = msg.tabId;
          const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
          const targetTabId = tabId >= 0 ? tabId : (tab ? tab.id : -1);
          if (targetTabId < 0) throw new Error('No active tab');
          const results = await chrome.scripting.executeScript({
            target: { tabId: targetTabId },
            files: ['content_scanner.js']
          });
          const found = (results && results[0] && Array.isArray(results[0].result)) ? results[0].result : [];
          const ref = tab?.url && /^https?:\/\//i.test(tab.url) ? tab.url : '';
          for (const it of found) {
            await recordItem(targetTabId, {
              ...it,
              headers: ref ? { Referer: ref } : {}
            });
          }
          const map = await loadTabMap(targetTabId);
          sendResponse({ ok: true, items: Array.from(map.values()).sort((a, b) => b.ts - a.ts) });
          return;
        }
        case 'sendItems': {
          const settings = await getSettings();
          const data = await sendItemsToServer(settings, msg.items || [], msg.mount, msg.dir);
          sendResponse({ ok: true, data });
          return;
        }
        case 'testConnection': {
          const settings = msg.settings ? { ...(await getSettings()), ...msg.settings } : await getSettings();
          const data = await apiRequest(settings, '/api/mounts');
          sendResponse({ ok: true, mounts: data.mounts || [] });
          return;
        }
        case 'getQueue': {
          const settings = await getSettings();
          const data = await apiRequest(settings, '/api/downloads');
          sendResponse({ ok: true, items: data.items || [], capabilities: data.capabilities || {} });
          return;
        }
        case 'controlJob': {
          const settings = await getSettings();
          if (msg.action === 'clear') {
            await apiRequest(settings, '/api/downloads/clear', { method: 'POST' });
          } else if (msg.action === 'pause') {
            await apiRequest(settings, `/api/downloads/${encodeURIComponent(msg.id)}/pause`, { method: 'POST' });
          } else if (msg.action === 'resume') {
            await apiRequest(settings, `/api/downloads/${encodeURIComponent(msg.id)}/resume`, { method: 'POST' });
          } else if (msg.action === 'delete') {
            await apiRequest(settings, `/api/downloads/${encodeURIComponent(msg.id)}`, { method: 'DELETE' });
          }
          sendResponse({ ok: true });
          return;
        }
        default:
          sendResponse({ ok: false, error: 'unknown message' });
      }
    } catch (err) {
      sendResponse({ ok: false, error: err?.message || String(err) });
    }
  })();
  return true; // keep async response channel open
});
