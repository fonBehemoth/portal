// Service worker: makes the app installable ("Add to Home Screen") and keeps the shell for weak networks.
// Messages and files are never cached here (they stay on the company server).
const CACHE = 'portal-shell-v2';
const SHELL = [ 'js/background.js','./', 'index.html', 'app.css', 'js/app.js', 'js/api.js', 'js/i18n.js', 'js/call.js', 'js/recorder.js', 'js/live.js', 'js/pcm-worklet.js',
  'i18n/en.json', 'i18n/de.json', 'i18n/uk.json', 'i18n/ru.json', 'manifest.webmanifest'];
self.addEventListener('install', e => e.waitUntil(caches.open(CACHE).then(c => c.addAll(SHELL)).then(() => self.skipWaiting())));
self.addEventListener('activate', e => e.waitUntil(caches.keys().then(ks => Promise.all(ks.filter(k => k !== CACHE).map(k => caches.delete(k)))).then(() => self.clients.claim())));
self.addEventListener('fetch', e => {
  const url = new URL(e.request.url);
  if (e.request.method !== 'GET' || url.pathname.startsWith('/api/')) return;
  e.respondWith(fetch(e.request).then(r => { const copy = r.clone(); caches.open(CACHE).then(c => c.put(e.request, copy)); return r; }).catch(() => caches.match(e.request)));
});
