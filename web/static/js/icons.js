// SuperSSS crisp 1.5px SVG icons & geometric 3-bar staggered logo (strict 0px)

export function logoSVG(size = 20) {
  return `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" aria-hidden="true">
    <rect x="6" y="3" width="15" height="4" fill="#00E599"/>
    <rect x="3" y="10" width="18" height="4" fill="currentColor"/>
    <rect x="3" y="17" width="15" height="4" fill="#00E599"/>
  </svg>`;
}

const ICONS = {
  folder: `<path d="M2 5h7l2 2h11v12H2V5z" stroke="currentColor" stroke-width="1.5" fill="none" stroke-linejoin="miter"/>`,
  file: `<path d="M5 2h9l5 5v15H5V2z" stroke="currentColor" stroke-width="1.5" fill="none"/><path d="M14 2v5h5" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  video: `<rect x="2" y="4" width="20" height="16" stroke="currentColor" stroke-width="1.5" fill="none"/><path d="M10 9l5 3-5 3V9z" fill="currentColor"/>`,
  audio: `<path d="M9 18V5l12-2v13" stroke="currentColor" stroke-width="1.5" fill="none"/><rect x="5" y="16" width="4" height="4" stroke="currentColor" stroke-width="1.5" fill="none"/><rect x="17" y="14" width="4" height="4" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  image: `<rect x="3" y="3" width="18" height="18" stroke="currentColor" stroke-width="1.5" fill="none"/><path d="M3 16l5-5 4 4 3-3 6 6" stroke="currentColor" stroke-width="1.5" fill="none"/><rect x="7" y="7" width="2" height="2" fill="currentColor"/>`,
  archive: `<rect x="3" y="3" width="18" height="18" stroke="currentColor" stroke-width="1.5" fill="none"/><path d="M12 3v18M10 7h4M10 11h4M10 15h4" stroke="currentColor" stroke-width="1.5"/>`,
  text: `<rect x="4" y="2" width="16" height="20" stroke="currentColor" stroke-width="1.5" fill="none"/><path d="M8 7h8M8 11h8M8 15h5" stroke="currentColor" stroke-width="1.5"/>`,
  pdf: `<rect x="4" y="2" width="16" height="20" stroke="currentColor" stroke-width="1.5" fill="none"/><path d="M8 8h8M8 12h8M8 16h4" stroke="#00E599" stroke-width="1.5"/>`,
  upload: `<path d="M12 16V4M7 9l5-5 5 5M4 20h16" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  download: `<path d="M12 4v12M7 11l5 5 5-5M4 20h16" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  share: `<path d="M15 5h4v4M19 5l-9 9M10 5H5v14h14v-5" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  dropbox: `<path d="M4 13v6h16v-6M12 4v10M8 10l4 4 4-4" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  search: `<rect x="4" y="4" width="12" height="12" stroke="currentColor" stroke-width="1.5" fill="none"/><path d="M16 16l5 5" stroke="currentColor" stroke-width="1.5"/>`,
  list: `<path d="M4 6h16M4 12h16M4 18h16" stroke="currentColor" stroke-width="1.5"/>`,
  grid: `<rect x="3" y="3" width="7" height="7" stroke="currentColor" stroke-width="1.5" fill="none"/><rect x="14" y="3" width="7" height="7" stroke="currentColor" stroke-width="1.5" fill="none"/><rect x="3" y="14" width="7" height="7" stroke="currentColor" stroke-width="1.5" fill="none"/><rect x="14" y="14" width="7" height="7" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  refresh: `<path d="M20 4v6h-6M4 20v-6h6" stroke="currentColor" stroke-width="1.5" fill="none"/><path d="M20 10A8 8 0 0 0 6.3 6.3L4 8.5M4 14a8 8 0 0 0 13.7 3.7L20 15.5" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  trash: `<path d="M4 6h16M9 6V3h6v3M6 6v15h12V6M10 10v7M14 10v7" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  restore: `<path d="M4 9V4h5M4 4l4 4a8 8 0 1 1-2.3 5.7" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  key: `<rect x="3" y="8" width="8" height="8" stroke="currentColor" stroke-width="1.5" fill="none"/><path d="M11 12h10M17 12v4M20 12v3" stroke="currentColor" stroke-width="1.5"/>`,
  close: `<path d="M5 5l14 14M19 5L5 19" stroke="currentColor" stroke-width="1.5"/>`,
  menu: `<path d="M3 6h18M3 12h18M3 18h18" stroke="currentColor" stroke-width="1.5"/>`,
  plus: `<path d="M12 4v16M4 12h16" stroke="currentColor" stroke-width="1.5"/>`,
  play: `<path d="M7 5l12 7-12 7V5z" fill="currentColor"/>`,
  pause: `<path d="M7 5h3v14H7zM14 5h3v14h-3z" fill="currentColor"/>`,
  extract: `<rect x="3" y="9" width="18" height="12" stroke="currentColor" stroke-width="1.5" fill="none"/><path d="M12 15V3M8 7l4-4 4 4" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  drive: `<rect x="3" y="5" width="18" height="14" stroke="currentColor" stroke-width="1.5" fill="none"/><path d="M3 14h18" stroke="currentColor" stroke-width="1.5"/><rect x="16" y="16" width="2" height="1.5" fill="#00E599"/>`,
  sun: `<rect x="8" y="8" width="8" height="8" stroke="currentColor" stroke-width="1.5" fill="none"/><path d="M12 2v3M12 19v3M2 12h3M19 12h3M5 5l2 2M17 17l2 2M19 5l-2 2M7 17l-2 2" stroke="currentColor" stroke-width="1.5"/>`,
  moon: `<path d="M19 14.5A7.5 7.5 0 0 1 9.5 5a7.5 7.5 0 1 0 9.5 9.5z" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  logout: `<path d="M10 4H4v16h6M15 8l5 4-5 4M20 12H9" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  copy: `<rect x="8" y="8" width="12" height="12" stroke="currentColor" stroke-width="1.5" fill="none"/><path d="M16 8V4H4v12h4" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  lock: `<rect x="5" y="11" width="14" height="10" stroke="currentColor" stroke-width="1.5" fill="none"/><path d="M8 11V7a4 4 0 0 1 8 0v4" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  vlc: `<path d="M12 3l6 16H6L12 3zM3 19h18" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  chevronRight: `<path d="M9 6l6 6-6 6" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  chevronLeft: `<path d="M15 6l-6 6 6 6" stroke="currentColor" stroke-width="1.5" fill="none"/>`,
  more: `<rect x="4" y="11" width="2.5" height="2.5" fill="currentColor"/><rect x="10.75" y="11" width="2.5" height="2.5" fill="currentColor"/><rect x="17.5" y="11" width="2.5" height="2.5" fill="currentColor"/>`,
};

export function icon(name, size = 15, cls = '') {
  const body = ICONS[name] || ICONS.file;
  return `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" class="${cls}" aria-hidden="true">${body}</svg>`;
}

export function categoryIcon(entry, size = 16) {
  if (entry.isDir) return `<span style="color:var(--accent-neon);display:inline-flex">${icon('folder', size)}</span>`;
  switch (entry.category) {
    case 'video': return `<span style="color:var(--text-primary);display:inline-flex">${icon('video', size)}</span>`;
    case 'audio': return `<span style="color:var(--text-primary);display:inline-flex">${icon('audio', size)}</span>`;
    case 'image': return `<span style="color:var(--text-primary);display:inline-flex">${icon('image', size)}</span>`;
    case 'archive': return `<span style="color:var(--text-primary);display:inline-flex">${icon('archive', size)}</span>`;
    case 'pdf': return `<span style="color:var(--text-primary);display:inline-flex">${icon('pdf', size)}</span>`;
    case 'text': return `<span style="color:var(--text-secondary);display:inline-flex">${icon('text', size)}</span>`;
    default: return `<span style="color:var(--text-secondary);display:inline-flex">${icon('file', size)}</span>`;
  }
}
