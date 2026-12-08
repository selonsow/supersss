// SuperSSS Grabber — On-Demand DOM & Resource Scanner
(() => {
  const EXT_HLS = /\.(m3u8|mpd)(\?|#|$)/i;
  const EXT_VIDEO = /\.(mp4|webm|mkv|mov|m4v|avi|flv)(\?|#|$)/i;
  const EXT_AUDIO = /\.(mp3|flac|m4a|wav|ogg|opus|aac)(\?|#|$)/i;
  const EXT_FILE = /\.(zip|rar|7z|tar\.gz|tgz|tar|gz|bz2|xz|iso|dmg|apk|exe|msi|deb|rpm|pdf|epub)(\?|#|$)/i;

  const seen = new Map();

  function classify(url, fallback) {
    if (EXT_HLS.test(url)) return 'hls';
    if (EXT_VIDEO.test(url)) return 'video';
    if (EXT_AUDIO.test(url)) return 'audio';
    if (EXT_FILE.test(url)) return 'file';
    return fallback || null;
  }

  function nameFromUrl(url, cat) {
    try {
      const u = new URL(url);
      const seg = decodeURIComponent(u.pathname.split('/').filter(Boolean).pop() || '');
      if (seg) return seg;
      return u.hostname + (cat === 'hls' ? '.m3u8' : '.bin');
    } catch (_) {
      return 'media';
    }
  }

  function add(rawUrl, fallbackCat, explicitName) {
    if (!rawUrl || rawUrl.startsWith('blob:') || rawUrl.startsWith('data:') || rawUrl.startsWith('javascript:')) return;
    let abs;
    try {
      abs = new URL(rawUrl, location.href).href;
    } catch (_) {
      return;
    }
    if (!/^https?:\/\//i.test(abs)) return;
    const cat = classify(abs, fallbackCat);
    if (!cat) return;
    if (!seen.has(abs)) {
      seen.set(abs, {
        url: abs,
        category: cat,
        filename: (explicitName || '').trim() || nameFromUrl(abs, cat),
        size: 0
      });
    }
  }

  // 1. <video> & <source>
  for (const el of document.querySelectorAll('video')) {
    add(el.currentSrc || el.getAttribute('src'), 'video', el.getAttribute('title'));
    for (const s of el.querySelectorAll('source')) {
      add(s.getAttribute('src'), 'video', el.getAttribute('title'));
    }
  }

  // 2. <audio> & <source>
  for (const el of document.querySelectorAll('audio')) {
    add(el.currentSrc || el.getAttribute('src'), 'audio', el.getAttribute('title'));
    for (const s of el.querySelectorAll('source')) {
      add(s.getAttribute('src'), 'audio', el.getAttribute('title'));
    }
  }

  // 3. Direct downloadable <a href> links
  for (const a of document.querySelectorAll('a[href]')) {
    const href = a.getAttribute('href');
    const dlAttr = a.hasAttribute('download');
    add(href, dlAttr ? 'file' : null, a.getAttribute('download') || '');
  }

  // 4. Performance Resource Timing entries (catches HLS/MP4 fetched before popup opened)
  try {
    for (const entry of performance.getEntriesByType('resource')) {
      if (entry && entry.name) {
        const cat = classify(entry.name, null);
        if (cat) add(entry.name, cat, '');
      }
    }
  } catch (_) {}

  return Array.from(seen.values());
})();
