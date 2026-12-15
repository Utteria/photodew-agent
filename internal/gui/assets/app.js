let allFonts = [];
let currentToken = '';
let currentCustomDirs = [];
let currentAuditLogs = [];
let currentLocale = 'en';

const LOCALE_STORAGE_KEY = 'photodew.agent.locale';

function normalizeLocale(raw) {
  if (!raw) return 'en';
  const cleaned = String(raw).trim().replace(/_/g, '-');
  if (!cleaned) return 'en';
  const lower = cleaned.toLowerCase();
  if (lower === 'zh' || lower === 'zh-cn' || lower === 'zh-sg' || lower.startsWith('zh-hans')) return 'zh-CN';
  if (lower === 'zh-tw' || lower === 'zh-hk' || lower === 'zh-mo' || lower.startsWith('zh-hant')) return 'zh-TW';
  if (lower === 'pt' || lower.startsWith('pt-')) return 'pt-BR';
  if (lower === 'no' || lower.startsWith('no-') || lower.startsWith('nb')) return 'nb';
  const list = window.PHOTODEW_LOCALES || [];
  const exact = list.find((l) => l.code.toLowerCase() === lower);
  if (exact) return exact.code;
  const base = lower.split('-')[0];
  const baseMatch = list.find((l) => l.code.toLowerCase() === base);
  return baseMatch ? baseMatch.code : 'en';
}

function t(key, vars) {
  const dicts = window.PHOTODEW_MESSAGES || {};
  const dict = dicts[currentLocale] || dicts.en || {};
  const fallback = dicts.en || {};
  let text = dict[key] ?? fallback[key] ?? key;
  if (vars) {
    for (const [k, v] of Object.entries(vars)) {
      text = text.replace(`{${k}}`, String(v));
    }
  }
  return text;
}

function applyLocale(locale, syncBackend = false) {
  currentLocale = normalizeLocale(locale);
  const def = (window.PHOTODEW_LOCALES || []).find((l) => l.code === currentLocale) || { code: 'en', dir: 'ltr' };
  document.documentElement.lang = def.code;
  document.documentElement.dir = def.dir || 'ltr';

  document.querySelectorAll('[data-i18n]').forEach((el) => {
    const key = el.getAttribute('data-i18n');
    if (key) el.textContent = t(key);
  });
  document.querySelectorAll('[data-i18n-placeholder]').forEach((el) => {
    const key = el.getAttribute('data-i18n-placeholder');
    if (key) el.setAttribute('placeholder', t(key));
  });

  const selectEl = document.getElementById('locale-select');
  if (selectEl && selectEl.value !== currentLocale) {
    selectEl.value = currentLocale;
  }

  renderCustomDirs(currentCustomDirs);
  renderAuditLogs(currentAuditLogs);
  renderFonts(document.getElementById('font-search').value);

  if (syncBackend) {
    try {
      localStorage.setItem(LOCALE_STORAGE_KEY, currentLocale);
    } catch {
      // ignore storage failures
    }
    void fetch('/api/locale', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ locale: currentLocale }),
    });
  }
}

function setupLocalePicker() {
  const selectEl = document.getElementById('locale-select');
  if (!selectEl) return;
  selectEl.innerHTML = '';
  for (const item of window.PHOTODEW_LOCALES || []) {
    const opt = document.createElement('option');
    opt.value = item.code;
    opt.textContent = item.nativeName;
    selectEl.appendChild(opt);
  }
  selectEl.addEventListener('change', (e) => {
    applyLocale(e.target.value, true);
  });

  let saved = '';
  try {
    saved = localStorage.getItem(LOCALE_STORAGE_KEY) || '';
  } catch {
    saved = '';
  }
  const initial = saved ? normalizeLocale(saved) : normalizeLocale(navigator.language || 'en');
  applyLocale(initial, Boolean(saved));
}

function setupTabs() {
  const buttons = document.querySelectorAll('.pd-nav__item');
  buttons.forEach((btn) => {
    btn.addEventListener('click', () => {
      const target = btn.dataset.tab;
      buttons.forEach((b) => b.classList.toggle('is-active', b === btn));
      document.querySelectorAll('.pd-panel').forEach((p) => {
        p.classList.toggle('is-active', p.id === `tab-${target}`);
      });
    });
  });
}

function setDirFeedback(msg, isError = false) {
  const el = document.getElementById('dir-feedback');
  if (!el) return;
  el.textContent = msg || '';
  el.classList.toggle('is-error', Boolean(isError));
}

function renderCustomDirs(dirs = []) {
  currentCustomDirs = dirs || [];
  const listEl = document.getElementById('custom-dirs-list');
  if (!listEl) return;
  listEl.innerHTML = '';
  if (currentCustomDirs.length === 0) {
    const p = document.createElement('p');
    p.className = 'pd-muted';
    p.textContent = t('noCustomDirs');
    listEl.appendChild(p);
    return;
  }
  for (const dir of currentCustomDirs) {
    const row = document.createElement('div');
    row.className = 'pd-dir-row';
    const pathEl = document.createElement('span');
    pathEl.className = 'pd-dir-row__path pd-mono';
    pathEl.textContent = dir;
    pathEl.title = dir;
    const removeBtn = document.createElement('button');
    removeBtn.type = 'button';
    removeBtn.className = 'pd-btn pd-btn--sm pd-btn--ghost';
    removeBtn.textContent = t('removeDir');
    removeBtn.addEventListener('click', () => void removeCustomDir(dir));
    row.append(pathEl, removeBtn);
    listEl.appendChild(row);
  }
}

function renderAuditLogs(logs = []) {
  currentAuditLogs = logs || [];
  const auditEl = document.getElementById('audit-list');
  if (!auditEl) return;
  auditEl.innerHTML = '';
  if (currentAuditLogs.length === 0) {
    const p = document.createElement('p');
    p.className = 'pd-muted';
    p.textContent = t('noAuditLogs');
    auditEl.appendChild(p);
    return;
  }
  for (const entry of currentAuditLogs) {
    const row = document.createElement('div');
    row.className = 'pd-audit-row';
    row.innerHTML = `<span>${entry.timestamp}</span><span>${entry.origin || 'local'}</span><span>${entry.method} ${entry.detail || ''}</span><span>${entry.status}</span>`;
    auditEl.appendChild(row);
  }
}

async function addCustomDir(path) {
  const trimmed = (path || '').trim();
  if (!trimmed) {
    setDirFeedback(t('errEmptyPath'), true);
    return;
  }
  setDirFeedback(t('scanningDir'));
  const res = await fetch('/api/font-dirs', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ path: trimmed }),
  });
  const data = await res.json();
  if (!res.ok) {
    setDirFeedback(t('errAddDir', { err: data.error || '' }), true);
    return;
  }
  document.getElementById('custom-dir-input').value = '';
  allFonts = data.fonts || [];
  document.getElementById('stat-fonts').textContent = String(data.fontCount ?? allFonts.length);
  document.getElementById('font-dirs-hint').textContent = (data.fontDirs || []).join(' · ');
  renderCustomDirs(data.customDirs || []);
  renderFonts(document.getElementById('font-search').value);
  setDirFeedback(t('dirAddedCount', { count: allFonts.length }));
}

async function pickCustomDir() {
  setDirFeedback('');
  const res = await fetch('/api/font-dirs/pick', { method: 'POST' });
  const data = await res.json();
  if (!res.ok) {
    setDirFeedback(t('errPickDir', { err: data.error || '' }), true);
    return;
  }
  if (data.cancelled) {
    return;
  }
  allFonts = data.fonts || [];
  document.getElementById('stat-fonts').textContent = String(data.fontCount ?? allFonts.length);
  document.getElementById('font-dirs-hint').textContent = (data.fontDirs || []).join(' · ');
  renderCustomDirs(data.customDirs || []);
  renderFonts(document.getElementById('font-search').value);
  setDirFeedback(t('dirAddedPathCount', { path: data.added, count: allFonts.length }));
}

async function removeCustomDir(path) {
  const res = await fetch('/api/font-dirs', {
    method: 'DELETE',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ path }),
  });
  const data = await res.json();
  if (!res.ok) {
    setDirFeedback(t('errRemoveDir', { err: data.error || '' }), true);
    return;
  }
  allFonts = data.fonts || [];
  document.getElementById('stat-fonts').textContent = String(data.fontCount ?? allFonts.length);
  document.getElementById('font-dirs-hint').textContent = (data.fontDirs || []).join(' · ');
  renderCustomDirs(data.customDirs || []);
  renderFonts(document.getElementById('font-search').value);
  setDirFeedback(t('dirRemovedCount', { count: allFonts.length }));
}

let initializedSystemLocale = false;

async function loadStatus() {
  const res = await fetch('/api/status');
  const data = await res.json();
  currentToken = data.token || '';
  document.getElementById('agent-version').textContent = `v${data.agentVersion} · MIT`;
  document.getElementById('stat-endpoint').textContent = data.endpoint;
  document.getElementById('stat-fonts').textContent = String(data.fontCount);
  document.getElementById('pairing-token').textContent = currentToken;
  document.getElementById('font-dirs-hint').textContent = (data.fontDirs || []).join(' · ');

  if (!initializedSystemLocale) {
    initializedSystemLocale = true;
    let saved = '';
    try {
      saved = localStorage.getItem(LOCALE_STORAGE_KEY) || '';
    } catch {
      saved = '';
    }
    if (!saved && data.locale) {
      applyLocale(data.locale, false);
    }
  }

  renderCustomDirs(data.customDirs || []);
  renderAuditLogs(data.auditLog || []);
}

function renderFonts(query = '') {
  const listEl = document.getElementById('font-list');
  const q = query.trim().toLowerCase();
  const filtered = q
    ? allFonts.filter((f) => f.family.toLowerCase().includes(q))
    : allFonts;
  listEl.innerHTML = '';
  for (const f of filtered.slice(0, 200)) {
    const row = document.createElement('div');
    row.className = 'pd-font-row';
    const name = document.createElement('span');
    name.className = 'pd-font-row__name';
    name.textContent = f.family;
    name.style.fontFamily = `"${f.family}", sans-serif`;
    const meta = document.createElement('span');
    meta.className = 'pd-font-row__meta';
    meta.textContent = `${f.style} · ${f.format.toUpperCase()}`;
    row.append(name, meta);
    listEl.appendChild(row);
  }
  if (filtered.length === 0) {
    const p = document.createElement('p');
    p.className = 'pd-muted';
    p.style.padding = '16px';
    p.style.textAlign = 'center';
    p.textContent = t('noMatchingFonts');
    listEl.appendChild(p);
  }
}

async function loadFonts(refresh = false) {
  const res = await fetch('/api/fonts', { method: refresh ? 'POST' : 'GET' });
  const data = await res.json();
  allFonts = data.fonts || [];
  document.getElementById('stat-fonts').textContent = String(allFonts.length);
  renderFonts(document.getElementById('font-search').value);
}

document.getElementById('copy-token-btn').addEventListener('click', async () => {
  await navigator.clipboard.writeText(currentToken);
  const btn = document.getElementById('copy-token-btn');
  btn.textContent = t('copied');
  setTimeout(() => (btn.textContent = t('copyToken')), 1500);
});

document.getElementById('rescan-fonts-btn').addEventListener('click', () => void loadFonts(true));
document.getElementById('font-search').addEventListener('input', (e) => renderFonts(e.target.value));
document.getElementById('pick-dir-btn').addEventListener('click', () => void pickCustomDir());
document.getElementById('add-dir-btn').addEventListener('click', () => {
  void addCustomDir(document.getElementById('custom-dir-input').value);
});
document.getElementById('custom-dir-input').addEventListener('keydown', (e) => {
  if (e.key === 'Enter') {
    e.preventDefault();
    void addCustomDir(e.target.value);
  }
});

document.getElementById('open-web-link').addEventListener('click', (e) => {
  e.preventDefault();
  void fetch('/api/open-web', { method: 'POST' });
});

setupLocalePicker();
setupTabs();
void loadStatus();
void loadFonts(false);
setInterval(() => void loadStatus(), 4000);
