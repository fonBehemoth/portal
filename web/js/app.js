import * as api from './api.js';
import { setLanguage, guessLanguage, t, LANGS, current, applyTo } from './i18n.js';
import { Call, alertBox } from './call.js';

const $ = (s) => document.querySelector(s);
const state = { me: null, users: new Map(), chats: new Map(), active: null, call: null, stopLive: null };

function errorText(e) {
  return { bad_credentials: t('err_bad_credentials'), locked: t('err_locked'), forbidden: t('err_forbidden'), already_recording: t('err_already_recording') }[e?.code] || t('err_generic');
}

function fillLanguageSelects() {
  const names = { en: 'English', de: 'Deutsch', uk: 'Українська', ru: 'Русский' };
  document.querySelectorAll('.lang-select').forEach(sel => {
    sel.replaceChildren(...LANGS.map(l => new Option(names[l], l, false, l === current)));
    sel.onchange = async () => {
      await setLanguage(sel.value);
      fillLanguageSelects();
      if (state.me) { api.setLanguage(sel.value).catch(() => {}); renderMessagesAgain(); }
    };
  });
}

// ---- login ----
$('#login-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const f = new FormData(e.target);
  $('#login-error').textContent = '';
  try {
    const u = await api.login(f.get('login'), f.get('password'));
    e.target.reset();
    await startApp(u);
  } catch (err) { $('#login-error').textContent = errorText(err); }
});

$('#logout').onclick = async () => { await state.call?.leave(); state.stopLive?.(); await api.logout(); location.reload(); };

async function startApp(user) {
  state.me = user;
  if (user.language && user.language !== current) { await setLanguage(user.language); fillLanguageSelects(); }
  $('#login-view').hidden = true; $('#app-view').hidden = false;
  $('#me-name').textContent = user.name;
  ((await api.users()) || []).forEach(u => state.users.set(u.id, u));
  ((await api.chats()) || []).forEach(c => state.chats.set(c.id, c));
  renderChatList();
  state.stopLive = api.connectLive(onEvent, (online) => { $('#offline').hidden = online; if (online && state.active) openChat(state.active); });
}

// ---- chats ----
function renderChatList() {
  const ul = $('#chat-list');
  ul.replaceChildren(...[...state.chats.values()].map(c => {
    const li = document.createElement('li');
    const b = document.createElement('button');
    b.textContent = c.title; b.className = c.id === state.active ? 'active' : '';
    b.onclick = () => openChat(c.id);
    li.append(b); return li;
  }));
}

async function openChat(id) {
  state.active = id;
  renderChatList();
  $('#empty').hidden = true; $('#chat-pane').hidden = false;
  $('#chat-title').textContent = state.chats.get(id)?.title || '';
  $('#messages').replaceChildren();
  $('#live-banner').hidden = true;
  api.liveState(id).then(st => { if (state.active === id) $('#live-banner').hidden = !st?.on; }).catch(() => {});
  try { ((await api.history(id)) || []).forEach(addMessage); } catch (e) { alertBox(errorText(e)); }
}

function nameOf(id) { return id === state.me.id ? t('you') : (state.users.get(id)?.name || '#' + id); }

function addMessage(m) {
  if (m.chatId !== state.active) return;
  if ($(`#messages [data-id="${m.id}"]`)) return;
  const li = document.createElement('li');
  li.dataset.id = m.id; li.dataset.json = JSON.stringify(m);
  li.className = m.kind === 'system' ? 'system' : (m.senderId === state.me.id ? 'mine' : '');
  const who = document.createElement('span'); who.className = 'who'; who.textContent = nameOf(m.senderId);
  const time = document.createElement('time'); time.textContent = new Date(m.createdAt).toLocaleTimeString(current, { hour: '2-digit', minute: '2-digit' });
  const body = document.createElement('div'); body.className = 'body';
  if (m.kind === 'file') {
    const a = document.createElement('button'); a.className = 'link'; a.textContent = '📄 ' + m.fileName;
    a.onclick = () => api.download(m.fileId, m.fileName).catch(e => alertBox(errorText(e)));
    body.append(a);
  } else if (m.kind === 'system') {
    if (m.text.startsWith('transcript:')) {
      const h = document.createElement('strong'); h.textContent = t('transcript') + ': ';
      const dl = document.createElement('button'); dl.className = 'link small'; dl.textContent = t('download_word');
      dl.onclick = () => api.downloadUrl(`/api/messages/${m.id}/transcript.docx`, 'transcript.docx').catch(e => alertBox(errorText(e)));
      body.append(h, document.createElement('br'), document.createTextNode(m.text.slice('transcript:'.length)), document.createElement('br'), dl);
    } else if (m.text.startsWith('live_protocol:')) {
      const sess = m.text.slice('live_protocol:'.length);
      const h = document.createElement('strong'); h.textContent = t('live_protocol') + ' ';
      const dl = document.createElement('button'); dl.className = 'link small'; dl.textContent = t('download_word');
      // each person gets the protocol in their own language
      dl.onclick = () => api.downloadUrl(`/api/chats/${m.chatId}/live/${encodeURIComponent(sess)}/protocol.docx?lang=${current}`, `protocol-${current}.docx`).catch(e => alertBox(errorText(e)));
      body.append(h, dl);
    } else body.textContent = t(m.text);
  } else body.textContent = m.text;
  li.append(who, time, body);
  $('#messages').append(li);
  li.scrollIntoView({ block: 'end' });
}

function renderMessagesAgain() {
  const items = [...document.querySelectorAll('#messages li')].map(li => JSON.parse(li.dataset.json));
  $('#messages').replaceChildren(); items.forEach(addMessage);
}

function onEvent(e) {
  if (e.type === 'live' && e.data.chatId === state.active) {
    $('#live-banner').hidden = e.data.state !== 'on';
    if (state.call) state.call.liveChanged(e.data.state === 'on');
  }
  if (e.type === 'caption' && state.call && e.data.chatId === state.active) state.call.showCaption(e.data, current, nameOf(e.data.speakerId));
  if (e.type === 'message') addMessage(e.message);
  if (e.type === 'chat') { state.chats.set(e.chat.id, e.chat); renderChatList(); }
  if (e.type === 'recording' && e.data.chatId === state.active) {
    $('#rec-banner').hidden = e.data.state !== 'started';
    // only the person who started the recording can stop it; others cannot start a second one
    callEl.querySelector('.rec').disabled = e.data.state === 'started' && e.data.by !== state.me.id;
  }
}

$('#send-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const text = $('#text').value.trim();
  if (!text || !state.active) return;
  try { addMessage(await api.send(state.active, text)); $('#text').value = ''; } catch (err) { alertBox(errorText(err)); }
});

$('#file-input').addEventListener('change', async (e) => {
  const f = e.target.files[0]; e.target.value = '';
  if (f && state.active) { try { addMessage(await api.upload(state.active, f)); } catch (err) { alertBox(errorText(err)); } }
});

// ---- search ----
let searchTimer = null;
$('#search').addEventListener('input', () => {
  clearTimeout(searchTimer);
  const q = $('#search').value.trim();
  const box = $('#search-results');
  if (q.length < 2) { box.hidden = true; box.replaceChildren(); return; }
  searchTimer = setTimeout(async () => {
    let hits = [];
    try { hits = (await api.search(q)) || []; } catch (e) { alertBox(errorText(e)); return; }
    box.hidden = false;
    if (!hits.length) { const li = document.createElement('li'); li.className = 'none'; li.textContent = t('nothing_found'); box.replaceChildren(li); return; }
    box.replaceChildren(...hits.map(h => {
      const li = document.createElement('li'); const b = document.createElement('button');
      const title = document.createElement('strong'); title.textContent = h.chatTitle;
      const snip = document.createElement('span');
      // [word] from the server marks the found word; built with text nodes only (no HTML from the server)
      h.snippet.split(/(\[[^\]]*\])/).forEach(part => {
        if (part.startsWith('[') && part.endsWith(']')) { const m = document.createElement('mark'); m.textContent = part.slice(1, -1); snip.append(m); }
        else snip.append(document.createTextNode(part));
      });
      b.append(title, snip);
      b.onclick = async () => { await openChat(h.chatId); $(`#messages [data-id="${h.id}"]`)?.scrollIntoView({ block: 'center' }); };
      li.append(b); return li;
    }));
  }, 300);
});

// ---- new chat ----
$('#new-chat-btn').onclick = () => {
  const box = $('#user-picks');
  box.replaceChildren(...[...state.users.values()].filter(u => u.id !== state.me.id).map(u => {
    const l = document.createElement('label'); const c = document.createElement('input');
    c.type = 'checkbox'; c.value = u.id; l.append(c, ' ' + u.name); return l;
  }));
  $('#new-chat').showModal();
};
$('#new-chat').addEventListener('close', async () => {
  if ($('#new-chat').returnValue !== 'ok') return;
  const f = $('#new-chat-form');
  const members = [...f.querySelectorAll('input[type=checkbox]:checked')].map(c => +c.value);
  try {
    const c = await api.createChat(f.elements.title.value, members.length === 1 ? 'direct' : 'group', members);
    state.chats.set(c.id, c); renderChatList(); openChat(c.id);
  } catch (err) { alertBox(errorText(err)); }
  f.reset();
});

// ---- calls ----
const callEl = $('#call');
$('#call-btn').onclick = async () => {
  if (state.call) return;
  state.call = new Call(state.active, callEl, () => { callEl.hidden = true; state.call = null; });
  callEl.hidden = false;
  try { await state.call.join(); } catch (err) { alertBox(errorText(err)); state.call?.cleanup(); }
};
callEl.querySelector('.mic').onclick = () => state.call?.toggleMic();
callEl.querySelector('.cam').onclick = () => state.call?.toggleCam();
callEl.querySelector('.blur').onclick = () => state.call?.toggleBlur();
callEl.querySelector('.live').onclick = () => state.call?.toggleLive().catch(e => alertBox(errorText(e)));
callEl.querySelector('.rec').onclick = () => state.call?.toggleRecording().catch(e => alertBox(errorText(e)));
callEl.querySelector('.leave').onclick = () => state.call?.leave();

// ---- start ----
(async () => {
  await setLanguage(guessLanguage());
  fillLanguageSelects();
  if ('serviceWorker' in navigator) navigator.serviceWorker.register('sw.js').catch(() => {});
  if (api.hasToken()) { try { return await startApp(await api.me()); } catch { /* session ended */ } }
  $('#login-view').hidden = false;
})();
