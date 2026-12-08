// Real-Time Server-Sent Events (/api/events) with automatic reconnect

let es = null;
let retryTimer = null;
let handlers = {};

export function connectSSE(cbMap) {
  handlers = cbMap || {};
  disconnectSSE();
  openStream();
}

function openStream() {
  if (retryTimer) {
    clearTimeout(retryTimer);
    retryTimer = null;
  }
  es = new EventSource('/api/events');

  es.onmessage = (ev) => {
    if (!ev.data) return;
    let msg;
    try {
      msg = JSON.parse(ev.data);
    } catch {
      return;
    }
    const fn = handlers[msg.type];
    if (fn) fn(msg.payload);
  };

  es.onerror = () => {
    if (es) {
      es.close();
      es = null;
    }
    retryTimer = setTimeout(openStream, 2500);
  };
}

export function disconnectSSE() {
  if (retryTimer) {
    clearTimeout(retryTimer);
    retryTimer = null;
  }
  if (es) {
    es.close();
    es = null;
  }
}
