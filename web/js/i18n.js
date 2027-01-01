// Interface texts come only from i18n/*.json. No texts are hard-coded in the code.
export const LANGS = ['en', 'de', 'uk', 'ru'];
let dict = {};
export let current = 'en';

export async function setLanguage(lang) {
  if (!LANGS.includes(lang)) lang = 'en';
  const r = await fetch(`i18n/${lang}.json`);
  dict = await r.json();
  current = lang;
  document.documentElement.lang = lang;
  localStorage.setItem('lang', lang);
  applyTo(document);
}

export function t(key) { return dict[key] ?? key; }

// Elements with data-i18n="key" get their text; data-i18n-ph="key" gets a placeholder; data-i18n-title a tooltip.
export function applyTo(root) {
  root.querySelectorAll('[data-i18n]').forEach(el => { el.textContent = t(el.dataset.i18n); });
  root.querySelectorAll('[data-i18n-ph]').forEach(el => { el.placeholder = t(el.dataset.i18nPh); });
  root.querySelectorAll('[data-i18n-title]').forEach(el => { el.title = t(el.dataset.i18nTitle); el.setAttribute('aria-label', el.title); });
}

export function guessLanguage() {
  const saved = localStorage.getItem('lang');
  if (LANGS.includes(saved)) return saved;
  const nav = (navigator.language || 'en').slice(0, 2);
  return LANGS.includes(nav) ? nav : 'en';
}
