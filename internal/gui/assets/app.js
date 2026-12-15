let allFonts = [];
let localFontsLimit = 100;
let currentToken = '';
let currentCustomDirs = [];
let currentAuditLogs = [];
let currentLocale = 'en';
let catalogFonts = [];
let catalogMirrorBase = 'https://fonts.photodew.com';
let catalogInstalledSet = new Set();
let catalogLoaded = false;
let catalogLoading = false;
let catalogLimit = 30;
let catalogScriptUserChosen = false;
let catalogRenderSeq = 0;
const loadedPreviewFaces = new Map();
let previewObserver = null;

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
  populateCatalogSelects();
  if (catalogLoaded) renderCatalog();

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
      if (target === 'catalog' && !catalogLoaded) {
        void loadCatalog(false);
      }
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
    const tsEl = document.createElement('span');
    tsEl.textContent = String(entry.timestamp || '');
    const originEl = document.createElement('span');
    originEl.textContent = String(entry.origin || 'local');
    const detailEl = document.createElement('span');
    detailEl.textContent = `${entry.method || ''} ${entry.detail || ''}`.trim();
    const statusEl = document.createElement('span');
    statusEl.textContent = String(entry.status ?? '');
    row.append(tsEl, originEl, detailEl, statusEl);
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
  try {
    const res = await fetch('/api/font-dirs', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: trimmed }),
    });
    const data = await res.json();
    if (!res.ok) {
      setDirFeedback(t('errAddDir', { err: data.error || `HTTP ${res.status}` }), true);
      return;
    }
    document.getElementById('custom-dir-input').value = '';
    allFonts = data.fonts || [];
    localFontsLimit = 100;
    document.getElementById('stat-fonts').textContent = String(data.fontCount ?? allFonts.length);
    document.getElementById('font-dirs-hint').textContent = (data.fontDirs || []).join(' · ');
    renderCustomDirs(data.customDirs || []);
    renderFonts(document.getElementById('font-search').value);
    setDirFeedback(t('dirAddedCount', { count: allFonts.length }));
  } catch (err) {
    setDirFeedback(t('errAddDir', { err: err.message || String(err) }), true);
  }
}

async function pickCustomDir() {
  setDirFeedback('');
  try {
    const res = await fetch('/api/font-dirs/pick', { method: 'POST' });
    const data = await res.json();
    if (!res.ok) {
      setDirFeedback(t('errPickDir', { err: data.error || `HTTP ${res.status}` }), true);
      return;
    }
    if (data.cancelled) {
      return;
    }
    allFonts = data.fonts || [];
    localFontsLimit = 100;
    document.getElementById('stat-fonts').textContent = String(data.fontCount ?? allFonts.length);
    document.getElementById('font-dirs-hint').textContent = (data.fontDirs || []).join(' · ');
    renderCustomDirs(data.customDirs || []);
    renderFonts(document.getElementById('font-search').value);
    setDirFeedback(t('dirAddedPathCount', { path: data.added, count: allFonts.length }));
  } catch (err) {
    setDirFeedback(t('errPickDir', { err: err.message || String(err) }), true);
  }
}

async function removeCustomDir(path) {
  try {
    const res = await fetch('/api/font-dirs', {
      method: 'DELETE',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path }),
    });
    const data = await res.json();
    if (!res.ok) {
      setDirFeedback(t('errRemoveDir', { err: data.error || `HTTP ${res.status}` }), true);
      return;
    }
    allFonts = data.fonts || [];
    localFontsLimit = 100;
    document.getElementById('stat-fonts').textContent = String(data.fontCount ?? allFonts.length);
    document.getElementById('font-dirs-hint').textContent = (data.fontDirs || []).join(' · ');
    renderCustomDirs(data.customDirs || []);
    renderFonts(document.getElementById('font-search').value);
    setDirFeedback(t('dirRemovedCount', { count: allFonts.length }));
  } catch (err) {
    setDirFeedback(t('errRemoveDir', { err: err.message || String(err) }), true);
  }
}

let initializedSystemLocale = false;

async function loadStatus() {
  try {
    const res = await fetch('/api/status');
    if (!res.ok) return;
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
  } catch {
    // ignore transient poll errors
  }
}

function createLocalFontRow(f) {
  const row = document.createElement('div');
  row.className = 'pd-font-row';
  const name = document.createElement('span');
  name.className = 'pd-font-row__name';
  name.textContent = f.family;
  name.style.fontFamily = `"${f.family}", sans-serif`;
  const meta = document.createElement('span');
  meta.className = 'pd-font-row__meta';
  meta.textContent = `${f.style} · ${(f.format || '').toUpperCase()}`;
  row.append(name, meta);
  return row;
}

function updateLocalFontsMoreButton(shownCount, totalCount) {
  const moreBtn = document.getElementById('fonts-load-more');
  if (!moreBtn) return;
  if (totalCount <= shownCount) {
    moreBtn.hidden = true;
  } else {
    moreBtn.hidden = false;
    moreBtn.textContent = `${t('loadMore')} (${shownCount} / ${totalCount})`;
  }
}

function renderFonts(query = '', appendFrom = 0) {
  const listEl = document.getElementById('font-list');
  if (!listEl) return;
  const q = query.trim().toLowerCase();
  const filtered = q
    ? allFonts.filter((f) => f.family.toLowerCase().includes(q) || (f.style || '').toLowerCase().includes(q))
    : allFonts;
  if (appendFrom === 0) {
    listEl.innerHTML = '';
    if (filtered.length === 0) {
      const p = document.createElement('p');
      p.className = 'pd-muted';
      p.style.padding = '16px';
      p.style.textAlign = 'center';
      p.textContent = t('noMatchingFonts');
      listEl.appendChild(p);
      updateLocalFontsMoreButton(0, 0);
      return;
    }
  }
  const slice = filtered.slice(appendFrom, localFontsLimit);
  for (const f of slice) {
    listEl.appendChild(createLocalFontRow(f));
  }
  updateLocalFontsMoreButton(Math.min(localFontsLimit, filtered.length), filtered.length);
}

async function loadFonts(refresh = false) {
  try {
    const res = await fetch('/api/fonts', { method: refresh ? 'POST' : 'GET' });
    if (!res.ok) return;
    const data = await res.json();
    allFonts = data.fonts || [];
    localFontsLimit = 100;
    document.getElementById('stat-fonts').textContent = String(allFonts.length);
    renderFonts(document.getElementById('font-search').value);
  } catch {
    // ignore transient errors
  }
}

async function copyText(text) {
  if (!text) return;
  try {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      await navigator.clipboard.writeText(text);
      return;
    }
  } catch {
    // fallback below
  }
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.style.position = 'fixed';
  ta.style.opacity = '0';
  document.body.appendChild(ta);
  ta.select();
  try {
    document.execCommand('copy');
  } finally {
    document.body.removeChild(ta);
  }
}

document.getElementById('copy-token-btn').addEventListener('click', async () => {
  await copyText(currentToken);
  const btn = document.getElementById('copy-token-btn');
  btn.textContent = t('copied');
  setTimeout(() => (btn.textContent = t('copyToken')), 1500);
});

document.getElementById('rescan-fonts-btn').addEventListener('click', () => void loadFonts(true));
document.getElementById('font-search').addEventListener('input', (e) => {
  localFontsLimit = 100;
  renderFonts(e.target.value);
});
document.getElementById('fonts-load-more')?.addEventListener('click', () => {
  const prevLimit = localFontsLimit;
  localFontsLimit += 100;
  renderFonts(document.getElementById('font-search').value, prevLimit);
});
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

// --- Global Free Commercial Font Catalog ---

const SCRIPT_OPTIONS = [
  { id: 'all', labelKey: 'allScripts', sample: 'The quick brown fox jumps over the lazy dog · 0123456789' },
  { id: 'latin', label: 'Latin', sample: 'The quick brown fox jumps over the lazy dog · 0123456789' },
  { id: 'chinese-sc', label: '简体中文', sample: '永字八法 · 本地纯手工精修，创造清晰动人的视觉作品 2026' },
  { id: 'chinese-tc', label: '繁體中文', sample: '永字八法 · 本地純手工精修，創造清晰動人的視覺作品 2026' },
  { id: 'japanese', label: '日本語', sample: 'いろはにほへと ちりぬるを · 美しいタイポグラフィ 2026' },
  { id: 'korean', label: '한국어', sample: '다람쥐 헌 쳇바퀴에 타고파 · 선명하고 아름다운 타이포그래피 2026' },
  { id: 'cyrillic', label: 'Кириллица', sample: 'Съешь же ещё этих мягких французских булок · 0123456789' },
  { id: 'arabic', label: 'العربية', sample: 'أبجد هوز حطي كلمن سعفص قرشت · تصميم احترافي 2026' },
  { id: 'indic', label: 'Devanagari / Indic', sample: 'सभी मनुष्यों को गौरव और अधिकारों के मामले में जन्मजात स्वतंत्रता' },
  { id: 'thai', label: 'ไทย', sample: 'เป็นมนุษย์สุดประเสริฐเลิศคุณค่า · ออกแบบกราฟิก 2026' },
  { id: 'vietnamese', label: 'Tiếng Việt', sample: 'Chỉnh sửa ảnh chuyên nghiệp ngay trên máy tính · 2026' },
  { id: 'greek', label: 'Ελληνικά', sample: 'Ξεσκεπάζω την ψυχοφθόρα βδελυγμία · 0123456789' },
  { id: 'hebrew', label: 'עברית', sample: 'דג סקרן שט בים מאוכזב ולפתע מצא חברה · 2026' },
];

function defaultScriptForLocale(locale) {
  switch (locale) {
    case 'zh-CN': return 'chinese-sc';
    case 'zh-TW': return 'chinese-tc';
    case 'ja': return 'japanese';
    case 'ko': return 'korean';
    case 'ru':
    case 'uk':
    case 'bg': return 'cyrillic';
    case 'ar':
    case 'fa': return 'arabic';
    case 'hi':
    case 'bn': return 'indic';
    case 'th': return 'thai';
    case 'vi': return 'vietnamese';
    case 'el': return 'greek';
    case 'he': return 'hebrew';
    default: return 'latin';
  }
}

function populateCatalogSelects() {
  const scriptEl = document.getElementById('catalog-script-select');
  const catEl = document.getElementById('catalog-cat-select');
  if (scriptEl) {
    const prev = scriptEl.value;
    scriptEl.innerHTML = '';
    for (const s of SCRIPT_OPTIONS) {
      const opt = document.createElement('option');
      opt.value = s.id;
      opt.textContent = s.labelKey ? t(s.labelKey) : s.label;
      scriptEl.appendChild(opt);
    }
    if (catalogScriptUserChosen && prev && SCRIPT_OPTIONS.some((s) => s.id === prev)) {
      scriptEl.value = prev;
    } else {
      scriptEl.value = defaultScriptForLocale(currentLocale);
    }
  }
  if (catEl) {
    const prev = catEl.value;
    catEl.innerHTML = '';
    const cats = [
      { id: 'all', key: 'allCategories' },
      { id: 'sans-serif', key: 'catSans' },
      { id: 'serif', key: 'catSerif' },
      { id: 'display', key: 'catDisplay' },
      { id: 'handwriting', key: 'catHandwriting' },
      { id: 'monospace', key: 'catMonospace' },
    ];
    for (const c of cats) {
      const opt = document.createElement('option');
      opt.value = c.id;
      opt.textContent = t(c.key);
      catEl.appendChild(opt);
    }
    if (prev) catEl.value = prev;
  }
}

function setCatalogFeedback(msg, isError = false) {
  const el = document.getElementById('catalog-feedback');
  if (!el) return;
  el.textContent = msg || '';
  el.classList.toggle('is-error', Boolean(isError));
}

function getPreviewSampleText(scriptId) {
  const typed = (document.getElementById('catalog-preview-text')?.value || '').trim();
  if (typed) return typed;
  const opt = SCRIPT_OPTIONS.find((s) => s.id === scriptId) || SCRIPT_OPTIONS[0];
  return opt.sample;
}

function shortTextHash(str) {
  let h = 2166136261;
  for (let i = 0; i < str.length; i += 1) {
    h ^= str.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return (h >>> 0).toString(36);
}

async function ensurePreviewFaceLoaded(font, sampleText) {
  const snippet = sampleText.slice(0, 60);
  const key = `${font.id}::${snippet}`;
  const cachedFace = loadedPreviewFaces.get(key);
  if (cachedFace) return cachedFace;
  const faceName = `PDPrev_${font.id.replace(/[^a-z0-9]/gi, '_')}_${shortTextHash(snippet)}`;
  try {
    const weights = font.weights || [400];
    const prefWeight = weights.includes(400) ? 400 : weights[0] || 400;
    const url = `${catalogMirrorBase}/preview/${encodeURIComponent(font.id)}.woff2?family=${encodeURIComponent(font.family)}&weight=${prefWeight}&text=${encodeURIComponent(snippet)}`;
    const face = new FontFace(faceName, `url("${url}") format("woff2")`);
    const loaded = await face.load();
    document.fonts.add(loaded);
    loadedPreviewFaces.set(key, faceName);
    return faceName;
  } catch {
    return null;
  }
}

function getFilteredCatalog() {
  const q = (document.getElementById('catalog-search')?.value || '').trim().toLowerCase();
  const script = document.getElementById('catalog-script-select')?.value || 'all';
  const cat = document.getElementById('catalog-cat-select')?.value || 'all';
  const onlyVar = Boolean(document.getElementById('catalog-only-variable')?.checked);
  const onlyInst = Boolean(document.getElementById('catalog-only-installed')?.checked);

  return catalogFonts.filter((f) => {
    if (script !== 'all' && !(f.scripts || []).includes(script)) return false;
    if (cat !== 'all' && f.category !== cat) return false;
    if (onlyVar && !f.variable) return false;
    if (onlyInst && !catalogInstalledSet.has(f.id)) return false;
    if (q && !f.family.toLowerCase().includes(q) && !f.id.includes(q)) return false;
    return true;
  });
}

function createCatalogCard(font, sampleText, fontSize) {
  const installed = catalogInstalledSet.has(font.id);
  const card = document.createElement('article');
  card.className = 'pd-catalog-card';
  card.dataset.fontId = font.id;

  const head = document.createElement('div');
  head.className = 'pd-catalog-card__head';

  const meta = document.createElement('div');
  meta.className = 'pd-catalog-card__meta';
  const title = document.createElement('span');
  title.className = 'pd-catalog-card__title';
  title.textContent = font.family;
  const lic = document.createElement('span');
  lic.className = 'pd-catalog-tag pd-catalog-tag--license';
  lic.textContent = font.license;
  const wTag = document.createElement('span');
  wTag.className = 'pd-catalog-tag';
  wTag.textContent = `${(font.weights || [400]).length}w`;
  meta.append(title, lic, wTag);
  if (font.variable) {
    const vTag = document.createElement('span');
    vTag.className = 'pd-catalog-tag';
    vTag.textContent = 'Variable';
    meta.appendChild(vTag);
  }

  const actionBtn = document.createElement('button');
  actionBtn.type = 'button';
  actionBtn.className = installed ? 'pd-btn pd-btn--sm' : 'pd-btn pd-btn--primary pd-btn--sm';
  actionBtn.textContent = installed ? t('uninstallBtn') : t('installBtn');
  actionBtn.addEventListener('click', () => {
    if (catalogInstalledSet.has(font.id)) {
      void uninstallCatalogFont(font, actionBtn);
    } else {
      void installCatalogFont(font, actionBtn);
    }
  });

  head.append(meta, actionBtn);

  const preview = document.createElement('div');
  preview.className = 'pd-catalog-card__preview';
  preview.style.fontSize = `${fontSize}px`;
  preview.textContent = sampleText;

  card.append(head, preview);
  return card;
}

function updateLoadMoreButton(shownCount, totalCount) {
  const moreBtn = document.getElementById('catalog-load-more');
  if (!moreBtn) return;
  if (totalCount <= shownCount) {
    moreBtn.hidden = true;
  } else {
    moreBtn.hidden = false;
    moreBtn.textContent = `${t('loadMore')} (${shownCount} / ${totalCount})`;
  }
}

function renderCatalog(appendFrom = 0) {
  const listEl = document.getElementById('catalog-list');
  const badgeEl = document.getElementById('catalog-count-badge');
  if (!listEl) return;

  const scriptId = document.getElementById('catalog-script-select')?.value || 'all';
  const sampleText = getPreviewSampleText(scriptId);
  const fontSize = Number(document.getElementById('catalog-size-slider')?.value || 26);

  const filtered = getFilteredCatalog();
  if (badgeEl) badgeEl.textContent = String(filtered.length);

  if (appendFrom === 0) {
    catalogRenderSeq += 1;
    const seq = catalogRenderSeq;
    if (previewObserver) previewObserver.disconnect();
    listEl.innerHTML = '';
    if (filtered.length === 0) {
      const p = document.createElement('p');
      p.className = 'pd-muted';
      p.style.padding = '24px';
      p.style.textAlign = 'center';
      p.textContent = t('catalogEmpty');
      listEl.appendChild(p);
      updateLoadMoreButton(0, 0);
      return;
    }
    previewObserver = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          if (!entry.isIntersecting) continue;
          const card = entry.target;
          const id = card.dataset.fontId;
          const font = catalogFonts.find((f) => f.id === id);
          if (font) {
            void ensurePreviewFaceLoaded(font, sampleText).then((faceName) => {
              if (!faceName || seq !== catalogRenderSeq) return;
              const previewEl = card.querySelector('.pd-catalog-card__preview');
              if (previewEl) previewEl.style.fontFamily = `"${faceName}", "${font.family}", sans-serif`;
            });
          }
          previewObserver.unobserve(card);
        }
      },
      { rootMargin: '220px' },
    );
  }

  const slice = filtered.slice(appendFrom, catalogLimit);
  for (const font of slice) {
    const card = createCatalogCard(font, sampleText, fontSize);
    listEl.appendChild(card);
    if (previewObserver) previewObserver.observe(card);
  }

  updateLoadMoreButton(Math.min(catalogLimit, filtered.length), filtered.length);
}

async function loadCatalog(force = false) {
  if (catalogLoading) return;
  catalogLoading = true;
  setCatalogFeedback(t('loadingCatalog'));
  try {
    const res = await fetch(`/api/catalog${force ? '?refresh=1' : ''}`);
    const data = await res.json();
    if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
    catalogFonts = data.fonts || [];
    catalogMirrorBase = data.mirrorBase || 'https://fonts.photodew.com';
    catalogInstalledSet = new Set(data.installedIds || []);
    catalogLoaded = true;
    setCatalogFeedback('');
    renderCatalog();
  } catch (err) {
    setCatalogFeedback(t('catalogError', { err: err.message || String(err) }), true);
  } finally {
    catalogLoading = false;
  }
}

function syncCatalogCardButton(btn, installed) {
  btn.disabled = false;
  btn.className = installed ? 'pd-btn pd-btn--sm' : 'pd-btn pd-btn--primary pd-btn--sm';
  btn.textContent = installed ? t('uninstallBtn') : t('installBtn');
}

async function installCatalogFont(font, btn) {
  btn.disabled = true;
  btn.textContent = t('installingBtn');
  setCatalogFeedback('');
  try {
    const res = await fetch('/api/catalog/install', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id: font.id }),
    });
    const data = await res.json();
    if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
    catalogInstalledSet = new Set(data.installedIds || []);
    allFonts = data.fonts || allFonts;
    document.getElementById('stat-fonts').textContent = String(data.fontCount ?? allFonts.length);
    renderFonts(document.getElementById('font-search').value);
    syncCatalogCardButton(btn, true);
    setCatalogFeedback(t('installSuccess', { family: font.family }));
  } catch (err) {
    syncCatalogCardButton(btn, false);
    setCatalogFeedback(t('installError', { err: err.message || String(err) }), true);
  }
}

async function uninstallCatalogFont(font, btn) {
  btn.disabled = true;
  try {
    const res = await fetch('/api/catalog/uninstall', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id: font.id }),
    });
    const data = await res.json();
    if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
    catalogInstalledSet = new Set(data.installedIds || []);
    allFonts = data.fonts || allFonts;
    document.getElementById('stat-fonts').textContent = String(data.fontCount ?? allFonts.length);
    renderFonts(document.getElementById('font-search').value);
    if (document.getElementById('catalog-only-installed')?.checked) {
      renderCatalog();
    } else {
      syncCatalogCardButton(btn, false);
    }
    setCatalogFeedback(t('uninstallSuccess', { family: font.family }));
  } catch (err) {
    syncCatalogCardButton(btn, true);
    setCatalogFeedback(t('installError', { err: err.message || String(err) }), true);
  }
}

let catalogInputTimer = null;
let catalogComposing = false;
function scheduleCatalogRerender() {
  if (catalogInputTimer) clearTimeout(catalogInputTimer);
  catalogInputTimer = setTimeout(() => {
    catalogLimit = 30;
    if (catalogLoaded) renderCatalog();
  }, 220);
}

['catalog-search', 'catalog-preview-text'].forEach((id) => {
  const el = document.getElementById(id);
  if (!el) return;
  el.addEventListener('compositionstart', () => {
    catalogComposing = true;
  });
  el.addEventListener('compositionend', () => {
    catalogComposing = false;
    scheduleCatalogRerender();
  });
  el.addEventListener('input', () => {
    if (!catalogComposing) scheduleCatalogRerender();
  });
});
document.getElementById('catalog-script-select')?.addEventListener('change', () => {
  catalogScriptUserChosen = true;
  catalogLimit = 30;
  if (catalogLoaded) renderCatalog();
});
['catalog-cat-select', 'catalog-only-variable', 'catalog-only-installed'].forEach((id) => {
  document.getElementById(id)?.addEventListener('change', () => {
    catalogLimit = 30;
    if (catalogLoaded) renderCatalog();
  });
});
document.getElementById('catalog-size-slider')?.addEventListener('input', (e) => {
  const val = e.target.value;
  document.getElementById('catalog-size-val').textContent = `${val}px`;
  document.querySelectorAll('.pd-catalog-card__preview').forEach((el) => {
    el.style.fontSize = `${val}px`;
  });
});
document.getElementById('catalog-load-more')?.addEventListener('click', () => {
  const prevLimit = catalogLimit;
  catalogLimit += 30;
  renderCatalog(prevLimit);
});

setupLocalePicker();
setupTabs();
void loadStatus();
void loadFonts(false);
setInterval(() => void loadStatus(), 4000);
