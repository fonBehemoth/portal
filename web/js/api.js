// Talks to the server. All rights are checked on the server; the client trusts nothing it shows.
let token = sessionStorage.getItem('token') || '';

export class ApiError extends Error { constructor(code, status) { super(code); this.code = code; this.status = status; } }

export function hasToken() { return !!token; }

async function call(method, path, body, isForm) {
  const headers = {};
  if (token) headers.Authorization = 'Bearer ' + token;
  if (body && !isForm) headers['Content-Type'] = 'application/json';
  const r = await fetch(path, { method, headers, body: isForm ? body : body ? JSON.stringify(body) : undefined });
  let data = null;
  try { data = await r.json(); } catch { /* empty */ }
  if (!r.ok) {
    if (r.status === 401) { token = ''; sessionStorage.removeItem('token'); }
    throw new ApiError(data?.error || 'generic', r.status);
  }
  return data;
}

export async function login(loginName, password) {
  const d = await call('POST', '/api/login', { login: loginName, password });
  token = d.token; sessionStorage.setItem('token', token);
  return d.user;
}
export async function logout() { try { await call('POST', '/api/logout'); } finally { token = ''; sessionStorage.removeItem('token'); } }
export const me = () => call('GET', '/api/me');
export const setLanguage = (language) => call('PUT', '/api/me/language', { language });
export const users = () => call('GET', '/api/users');
export const chats = () => call('GET', '/api/chats');
export const createChat = (title, kind, members) => call('POST', '/api/chats', { title, kind, members });
export const history = (chatId, before = 0) => call('GET', `/api/chats/${chatId}/messages?before=${before}`);
export const send = (chatId, text) => call('POST', `/api/chats/${chatId}/messages`, { text });
export const search = (q) => call('GET', `/api/search?q=${encodeURIComponent(q)}`);
export const callToken = (chatId) => call('POST', `/api/chats/${chatId}/call-token`);
export const recordingNotice = (chatId, state) => call('POST', `/api/chats/${chatId}/recording`, { state });
export const transcribeCall = (chatId, tracks, language) => call('POST', `/api/chats/${chatId}/transcribe-call`, { tracks, language });
export const transcribe = (chatId, fileId, lang) => call('POST', `/api/chats/${chatId}/transcribe/${fileId}?lang=${lang}`);

export function upload(chatId, file, kind = '') {
  const fd = new FormData();
  fd.append('file', file, file.name || 'file');
  return call('POST', `/api/chats/${chatId}/files${kind ? '?kind=' + kind : ''}`, fd, true);
}

// Download with the token in a header (never in the URL), then hand the blob to the browser.
export function download(fileId, name) { return downloadUrl(`/api/files/${fileId}`, name); }

export async function downloadUrl(path, name) {
  const r = await fetch(path, { headers: { Authorization: 'Bearer ' + token } });
  if (!r.ok) throw new ApiError('forbidden', r.status);
  const url = URL.createObjectURL(await r.blob());
  const a = Object.assign(document.createElement('a'), { href: url, download: name });
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 10000);
}

// Live events with automatic reconnect. onEvent gets {type, message|chat|data}.
export function connectLive(onEvent, onState) {
  let ws, stopped = false, delay = 1000;
  const open = () => {
    const proto = location.protocol === 'https:' ? 'wss' : 'ws';
    ws = new WebSocket(`${proto}://${location.host}/api/ws`);
    ws.onopen = () => { ws.send(JSON.stringify({ token })); delay = 1000; onState(true); };
    ws.onmessage = (e) => { try { onEvent(JSON.parse(e.data)); } catch { /* ignore */ } };
    ws.onclose = () => { onState(false); if (!stopped && token) setTimeout(open, delay = Math.min(delay * 2, 15000)); };
  };
  open();
  return () => { stopped = true; ws?.close(); };
}
export const liveState = (chatId) => call('GET', `/api/chats/${chatId}/live`);
export const setLive = (chatId, on) => call('POST', `/api/chats/${chatId}/live`, { on });
export const liveAudio = (chatId, buffer) => call('POST', `/api/chats/${chatId}/live/audio`, buffer, true);
