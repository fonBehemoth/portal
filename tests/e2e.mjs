// End-to-end check in real Chromium: login, chat in real time, attachment, call with
// fake camera/mic, background blur, recording notice + transcript, language switch, access denial.
// Usage: node tests/e2e.mjs [baseUrl]
import { chromium } from 'playwright';
import { writeFileSync } from 'node:fs';

const BASE = process.argv[2] || 'http://127.0.0.1:8080';
const PW = process.env.PORTAL_TEST_PASSWORD || 'test-password-123';
const results = [];
const check = (name, ok, extra = '') => { results.push({ name, ok }); console.log(`${ok ? 'OK  ' : 'FAIL'} ${name} ${extra}`); };

const browser = await chromium.launch({ args: ['--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream', ...(process.env.FAKE_AUDIO ? ['--use-file-for-fake-audio-capture=' + process.env.FAKE_AUDIO] : [])] });
async function user(login) {
  const ctx = await browser.newContext({ permissions: ['camera', 'microphone'] });
  const page = await ctx.newPage();
  page.on('pageerror', e => console.log(`[${login}] pageerror`, e.message));
  await page.goto(BASE);
  await page.fill('input[name=login]', login);
  await page.fill('input[name=password]', PW);
  await page.click('#login-form button[type=submit]');
  await page.waitForSelector('#app-view:not([hidden])', { timeout: 10000 });
  return page;
}

try {
  // wrong password is refused
  {
    const ctx = await browser.newContext(); const p = await ctx.newPage(); await p.goto(BASE);
    await p.fill('input[name=login]', 'anna'); await p.fill('input[name=password]', 'wrong-password-xx');
    await p.click('#login-form button[type=submit]');
    await p.waitForFunction(() => document.querySelector('#login-error').textContent.length > 0);
    check('wrong password refused', true, await p.textContent('#login-error'));
    await ctx.close();
  }

  const anna = await user('anna');
  const ben = await user('ben');
  check('login anna and ben', true);

  // anna creates a group chat with ben
  await anna.click('#new-chat-btn');
  await anna.fill('#new-chat-form input[name=title]', 'Trial chat ' + Date.now());
  await anna.check('#user-picks input[value="2"]');
  await anna.click('#new-chat-form button[value=ok]');
  await anna.waitForSelector('#chat-pane:not([hidden])');
  await ben.waitForFunction(() => document.querySelectorAll('#chat-list button').length > 0, null, { timeout: 5000 });
  check('new chat appears for ben in real time', true);
  await ben.click('#chat-list li:last-child button');

  // real-time message
  const t0 = Date.now();
  await anna.fill('#text', 'Hello Ben, привіт, привет, grüß dich');
  await anna.click('#send-form button[type=submit]');
  await ben.waitForFunction(() => [...document.querySelectorAll('#messages .body')].some(b => b.textContent.includes('grüß dich')), null, { timeout: 5000 });
  check('message delivered in real time', true, `${Date.now() - t0} ms`);

  // attachment
  writeFileSync('/tmp/portal-attach.txt', 'attachment content');
  await anna.setInputFiles('#file-input', '/tmp/portal-attach.txt');
  await ben.waitForFunction(() => [...document.querySelectorAll('#messages .body')].some(b => b.textContent.includes('portal-attach.txt')), null, { timeout: 5000 });
  const [dl] = await Promise.all([ben.waitForEvent('download'), ben.click('#messages li:last-child .body button')]);
  check('attachment received and downloaded', (await dl.suggestedFilename()) === 'portal-attach.txt');

  // search
  await ben.fill('#search', 'grüß');
  await ben.waitForSelector('#search-results:not([hidden]) li button', { timeout: 5000 });
  check('search finds the message', (await ben.textContent('#search-results li:first-child mark')).toLowerCase().includes('grüß'));
  await ben.fill('#search', '');

  // language switch
  await ben.selectOption('#app-view .lang-select', 'de');
  check('language switch to German', await ben.waitForFunction(() => document.querySelector('#send-form button[type=submit]').textContent === 'Senden', null, { timeout: 5000 }).then(() => true, () => false));
  await ben.selectOption('#app-view .lang-select', 'uk');
  check('language switch to Ukrainian', await ben.waitForFunction(() => document.querySelector('#send-form button[type=submit]').textContent === 'Надіслати', null, { timeout: 5000 }).then(() => true, () => false));
  await ben.selectOption('#app-view .lang-select', 'ru');
  check('language switch to Russian', await ben.waitForFunction(() => document.querySelector('#send-form button[type=submit]').textContent === 'Отправить', null, { timeout: 5000 }).then(() => true, () => false));

  // call
  await anna.click('#call-btn');
  await ben.click('#call-btn');
  await anna.waitForFunction(() => document.querySelectorAll('#call .tile').length >= 2, null, { timeout: 20000 });
  await anna.waitForFunction(() => [...document.querySelectorAll('#call .tile video')].filter(v => v.videoWidth > 0).length >= 2, null, { timeout: 20000 });
  check('call: both see two video tiles', true);
  await anna.click('#call .mic');
  check('call: microphone off', (await anna.textContent('#call .mic')) === 'Microphone on');
  await anna.click('#call .mic');

  await anna.click('#call .blur');
  await anna.waitForTimeout(4000);
  const blurLabel = await anna.textContent('#call .blur');
  const toast = await anna.evaluate(() => document.querySelector('#toast').hidden ? '' : document.querySelector('#toast').textContent);
  check('call: background blur switched on', blurLabel === 'Background sharp', toast);

  // recording
  await anna.click('#call .rec');
  await ben.waitForSelector('#rec-banner:not([hidden])', { timeout: 5000 });
  check('recording: other participant sees banner', true);
  check('recording: second recording blocked for others', await ben.isDisabled('#call .rec'));
  await anna.waitForTimeout(+(process.env.REC_MS || 4000));
  await anna.click('#call .rec');
  await ben.waitForFunction(() => document.querySelector('#rec-banner').hidden, null, { timeout: 10000 });
  await ben.waitForFunction(() => [...document.querySelectorAll('#messages .body')].some(b => /Текст записи|Transcript/.test(b.textContent)), null, { timeout: 60000 });
  const tr = await ben.evaluate(() => [...document.querySelectorAll('#messages .body')].map(b => b.textContent).filter(s => /Текст записи|Transcript/.test(s)).pop());
  check('recording: transcript posted to chat', true, tr.slice(0, 160));
  check('recording: transcript says who spoke', tr.includes('Anna Keller:') && tr.includes('Ben Fischer:'));
  const [doc] = await Promise.all([ben.waitForEvent('download'), ben.click('#messages li:last-child .body button.small')]);
  const docPath = await doc.path();
  const { readFileSync } = await import('node:fs');
  check('transcript downloads as Word file', readFileSync(docPath).subarray(0, 2).toString() === 'PK', await doc.suggestedFilename());

  // live translation: anna speaks (fake mic), ben reads subtitles in his own language (Russian)
  await anna.click('#call .live');
  await ben.waitForSelector('#live-banner:not([hidden])', { timeout: 5000 });
  check('live translation: banner for everyone', true);
  const capOk = await ben.waitForFunction(() => document.querySelectorAll('#call .captions li').length > 0, null, { timeout: 90000 }).then(() => true, () => false);
  const cap = capOk ? await ben.textContent('#call .captions li:last-child') : '';
  check('live translation: subtitle arrives in listener language', capOk && /[а-яё]/i.test(cap), cap.slice(0, 160));
  await anna.click('#call .live');
  await ben.waitForFunction(() => [...document.querySelectorAll('#messages .body')].some(b => /Протокол встречи/.test(b.textContent)), null, { timeout: 90000 });
  const [pd] = await Promise.all([ben.waitForEvent('download'), ben.locator('#messages li', { hasText: 'Протокол встречи' }).last().locator('button.small').click()]);
  check('live translation: protocol downloads in own language', (await pd.suggestedFilename()) === 'protocol-ru.docx', await pd.suggestedFilename());

  await anna.click('#call .leave');
  await ben.click('#call .leave');
  await anna.screenshot({ path: '/tmp/portal-anna.png' });

  // access control: clara is not in the chat
  const clara = await user('clara');
  const chatId = await anna.evaluate(() => [...document.querySelectorAll('#messages li')].length && JSON.parse(document.querySelector('#messages li').dataset.json).chatId);
  const denied = await clara.evaluate(async (id) => {
    const tok = sessionStorage.getItem('token');
    const h = { Authorization: 'Bearer ' + tok, 'Content-Type': 'application/json' };
    const a = await fetch(`/api/chats/${id}/messages`, { headers: h });
    const b = await fetch(`/api/chats/${id}/messages`, { method: 'POST', headers: h, body: '{"text":"hi"}' });
    const c = await fetch(`/api/chats/${id}/call-token`, { method: 'POST', headers: h });
    const d = await fetch(`/api/chats/${id}/messages`);
    return [a.status, b.status, c.status, d.status];
  }, chatId);
  check('access: outsider cannot read, write, join call; no token = 401', JSON.stringify(denied) === '[403,403,403,401]', JSON.stringify(denied));
} catch (e) {
  check('unexpected error', false, e.message);
} finally {
  await browser.close();
  const bad = results.filter(r => !r.ok).length;
  console.log(`\n${results.length - bad}/${results.length} checks passed`);
  process.exit(bad ? 1 : 0);
}
