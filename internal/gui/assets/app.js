let allFonts = [];
let localFontsLimit = 40;
const loadedLocalFaces = new Map();
let localPreviewObserver = null;
let localRenderSeq = 0;
let currentToken = '';
let currentCustomDirs = [];
let currentAuditLogs = [];
let currentLocale = 'en';
let catalogFonts = [];
let officialFonts = [];
let catalogMirrorBase = 'https://fonts.photodew.com';
let catalogInstalledSet = new Set();
let catalogLoaded = false;
let catalogLoading = false;
let catalogLimit = 30;
let catalogScriptUserChosen = false;
let catalogRenderSeq = 0;
const loadedPreviewFaces = new Map();
let previewObserver = null;
let downloadWatchUntil = 0;
let dismissedDownloads = new Set();
let activeDownloadItem = null;
let studioLoaded = false;
let currentWorkspaceRoots = [];
let currentAssetDirs = [];
let currentICCProfiles = [];

const LOCALE_STORAGE_KEY = 'photodew.agent.locale';

function apiErrorMessage(data, status) {
  const err = data?.error;
  if (typeof err === 'string' && err) return err;
  if (err && typeof err.message === 'string' && err.message) return err.message;
  return `HTTP ${status}`;
}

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
  document.querySelectorAll('[data-i18n-aria-label]').forEach((el) => {
    const key = el.getAttribute('data-i18n-aria-label');
    if (key) el.setAttribute('aria-label', t(key));
  });
  if (currentToken) {
    const tokEl = document.getElementById('pairing-token');
    if (tokEl) tokEl.textContent = currentToken;
  }

  const selectEl = document.getElementById('locale-select');
  if (selectEl && selectEl.value !== currentLocale) {
    selectEl.value = currentLocale;
  }

  renderCustomDirs(currentCustomDirs);
  renderAuditLogs(currentAuditLogs);
  renderFonts(document.getElementById('font-search').value);
  populateCatalogSelects();
  if (catalogLoaded) renderCatalog();
  if (studioLoaded) {
    renderWorkspaceRoots(currentWorkspaceRoots);
    renderAssetDirs(currentAssetDirs);
    renderICCProfiles(currentICCProfiles);
    renderModels(currentModels);
  }
  renderUpdateCard(latestUpdateStatus);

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
      if (target === 'studio') {
        void loadStudio();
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
    pathEl.className = 'pd-dir-row__path pd-mono pd-ltr-isolate';
    pathEl.dir = 'ltr';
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

function formatActivityOrigin(origin) {
  const raw = String(origin || '').trim();
  if (!raw || raw === 'local' || raw === 'local-gui') return t('activityLocalOrigin');
  return raw.replace(/^https?:\/\//i, '');
}

function formatActivityAction(method, statusCode) {
  const m = String(method || '');
  if (statusCode >= 403) return t('activityActionBlocked');
  if (m === 'agent.hello' || m === 'agent.ping') return t('activityActionHandshake');
  if (m === 'agent.pair' || m === 'agent.unpair') return t('activityActionPair');
  if (m.startsWith('agent.fonts')) return t('activityActionFonts');
  if (m.startsWith('agent.icc')) return t('activityActionIcc');
  if (m.startsWith('agent.assets')) return t('activityActionAssets');
  if (m === 'workspace.read' || m === 'agent.workspace.read' || m === 'agent.workspace.list' || m === 'agent.workspace.roots') return t('activityActionWsRead');
  if (m === 'workspace.write' || m === 'agent.workspace.write') return t('activityActionWsWrite');
  if (m === 'workspace.restore' || m === 'agent.workspace.restore' || m === 'agent.workspace.versions') return t('activityActionWsRestore');
  if (m === 'models.download' || m === 'agent.models.download') return t('activityActionModelDownload');
  if (m === 'models.remove' || m === 'agent.models.remove') return t('activityActionModelRemove');
  if (m === 'agent.model.infer' || m.startsWith('artifacts.')) return t('activityActionCutout');
  return t('activityActionGeneric');
}

function formatActivityStatus(code) {
  if (code >= 403) return t('activityStatusBlocked');
  if (code >= 400) return t('activityStatusAuth');
  return t('activityStatusOk');
}

function renderAuditLogs(logs = []) {
  currentAuditLogs = logs || [];
  const auditEl = document.getElementById('audit-list');
  if (!auditEl) return;
  auditEl.innerHTML = '';
  if (currentAuditLogs.length === 0) {
    const p = document.createElement('p');
    p.className = 'pd-muted';
    p.style.padding = '16px';
    p.textContent = t('noAuditLogs');
    auditEl.appendChild(p);
    return;
  }
  for (const entry of currentAuditLogs) {
    const row = document.createElement('div');
    row.className = 'pd-audit-row';
    const tsEl = document.createElement('span');
    tsEl.className = 'pd-audit-cell pd-mono pd-ltr-isolate';
    tsEl.dir = 'ltr';
    tsEl.textContent = String(entry.timestamp || '');
    const originEl = document.createElement('span');
    originEl.className = 'pd-audit-cell';
    originEl.textContent = formatActivityOrigin(entry.origin);
    const code = Number(entry.status || 200);
    const methodEl = document.createElement('span');
    methodEl.className = 'pd-audit-cell';
    methodEl.textContent = formatActivityAction(entry.method, code);
    const statusEl = document.createElement('span');
    statusEl.className = `pd-http-badge ${code >= 403 ? 'pd-http-403' : code >= 400 ? 'pd-http-401' : 'pd-http-200'}`;
    statusEl.textContent = formatActivityStatus(code);
    const detailEl = document.createElement('span');
    detailEl.className = 'pd-audit-cell pd-muted';
    detailEl.textContent = String(entry.detail || '');
    row.append(tsEl, originEl, methodEl, statusEl, detailEl);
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
      setDirFeedback(t('errAddDir', { err: apiErrorMessage(data, res.status) }), true);
      return;
    }
    document.getElementById('custom-dir-input').value = '';
    allFonts = data.fonts || [];
    localFontsLimit = 40;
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
      setDirFeedback(t('errPickDir', { err: apiErrorMessage(data, res.status) }), true);
      return;
    }
    if (data.cancelled) {
      return;
    }
    allFonts = data.fonts || [];
    localFontsLimit = 40;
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
      setDirFeedback(t('errRemoveDir', { err: apiErrorMessage(data, res.status) }), true);
      return;
    }
    allFonts = data.fonts || [];
    localFontsLimit = 40;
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
    currentAgentVersion = data.agentVersion || currentAgentVersion;
    document.getElementById('agent-version').textContent = `v${data.agentVersion}`;
    renderUpdateCard(latestUpdateStatus);
    document.getElementById('stat-endpoint').textContent = t('statusConnected');
    document.getElementById('stat-fonts').textContent = String(data.fontCount);
    const statIccEl = document.getElementById('stat-icc');
    if (statIccEl) statIccEl.textContent = String(data.iccCount ?? 0);
    const statStudioEl = document.getElementById('stat-studio');
    if (statStudioEl) statStudioEl.textContent = String((data.workspaceCount ?? 0) + (data.assetCount ?? 0));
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

function getLocalPreviewText() {
  const script = defaultScriptForLocale(currentLocale);
  if (script === 'latin') {
    return 'AaBbCc 0123456789 · The quick brown fox jumps over the lazy dog';
  }
  const opt = SCRIPT_OPTIONS.find((s) => s.id === script);
  return opt ? `AaBb 0123 · ${opt.sample}` : 'AaBbCc 0123456789 · The quick brown fox';
}

async function ensureLocalFaceLoaded(fontRef) {
  if (!fontRef) return null;
  const cached = loadedLocalFaces.get(fontRef);
  if (cached) return cached;
  const faceName = `PDLocal_${fontRef.replace(/[^a-z0-9]/gi, '_')}`;
  try {
    const face = new FontFace(faceName, `url("/fonts/${encodeURIComponent(fontRef)}")`);
    const loaded = await face.load();
    document.fonts.add(loaded);
    loadedLocalFaces.set(fontRef, faceName);
    return faceName;
  } catch {
    return null;
  }
}

function styleSortRank(style = '') {
  const numMatch = String(style).match(/(\d+)/);
  if (numMatch) return Number(numMatch[1]);
  const s = String(style).toLowerCase();
  if (s.includes('thin') || s.includes('hairline')) return 100;
  if (s.includes('extralight') || s.includes('ultralight')) return 200;
  if (s.includes('light')) return 300;
  if (s.includes('regular') || s.includes('normal') || s.includes('plain') || s.includes('book')) return 400;
  if (s.includes('medium')) return 500;
  if (s.includes('semibold') || s.includes('demibold')) return 600;
  if (s.includes('extrabold') || s.includes('ultrabold')) return 800;
  if (s.includes('bold')) return 700;
  if (s.includes('heavy') || s.includes('black')) return 900;
  return 450;
}

function groupLocalFonts(fonts) {
  const map = new Map();
  for (const f of fonts) {
    const key = f.family || t('fontUnknownFamily');
    let group = map.get(key);
    if (!group) {
      group = { family: key, variants: [] };
      map.set(key, group);
    }
    group.variants.push(f);
  }
  for (const group of map.values()) {
    group.variants.sort((a, b) => {
      const ra = styleSortRank(a.style);
      const rb = styleSortRank(b.style);
      if (ra !== rb) return ra - rb;
      return String(a.style || '').localeCompare(String(b.style || ''));
    });
  }
  return [...map.values()];
}

function pickDefaultLocalVariant(variants) {
  return (
    variants.find((v) => /regular|plain|normal|55/i.test(v.style || '')) ||
    variants[0]
  );
}

function createLocalFontCard(group, sampleText, fontSize) {
  const activeVariant = pickDefaultLocalVariant(group.variants);
  const card = document.createElement('article');
  card.className = 'pd-catalog-card pd-local-card pd-font-row';
  card.dataset.fontRef = activeVariant.fontRef;
  card.dataset.family = group.family;

  const head = document.createElement('div');
  head.className = 'pd-catalog-card__head';

  const meta = document.createElement('div');
  meta.className = 'pd-catalog-card__meta';

  const title = document.createElement('span');
  title.className = 'pd-catalog-card__title';
  title.textContent = group.family;

  const fmtTag = document.createElement('span');
  fmtTag.className = 'pd-catalog-tag pd-catalog-tag--license';
  fmtTag.textContent = (activeVariant.format || 'TTF').toUpperCase();

  const countTag = document.createElement('span');
  countTag.className = 'pd-catalog-tag';
  countTag.textContent =
    group.variants.length > 1
      ? t('fontStylesCount', { count: group.variants.length })
      : (activeVariant.style || t('fontStyleRegular'));

  meta.append(title, fmtTag, countTag);
  head.appendChild(meta);

  const preview = document.createElement('div');
  preview.className = 'pd-catalog-card__preview';
  preview.style.fontSize = `${fontSize}px`;
  preview.textContent = sampleText;

  card.append(head, preview);

  if (group.variants.length > 1) {
    const pills = document.createElement('div');
    pills.className = 'pd-style-pills';
    for (const v of group.variants) {
      const pill = document.createElement('button');
      pill.type = 'button';
      pill.className = v.fontRef === activeVariant.fontRef ? 'pd-style-pill is-active' : 'pd-style-pill';
      pill.textContent = v.style || t('fontStyleRegular');
      pill.addEventListener('click', () => {
        pills.querySelectorAll('.pd-style-pill').forEach((p) => p.classList.toggle('is-active', p === pill));
        fmtTag.textContent = (v.format || 'TTF').toUpperCase();
        card.dataset.fontRef = v.fontRef;
        void ensureLocalFaceLoaded(v.fontRef).then((faceName) => {
          if (faceName) {
            preview.style.fontFamily = `"${faceName}", "${group.family}", sans-serif`;
          }
        });
      });
      pills.appendChild(pill);
    }
    card.appendChild(pills);
  }

  return card;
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
  const filteredRaw = q
    ? allFonts.filter((f) => f.family.toLowerCase().includes(q) || (f.style || '').toLowerCase().includes(q))
    : allFonts;
  const groups = groupLocalFonts(filteredRaw);
  const sampleText = getLocalPreviewText();
  const fontSize = Number(document.getElementById('local-size-slider')?.value || 26);

  if (appendFrom === 0) {
    localRenderSeq += 1;
    const seq = localRenderSeq;
    if (localPreviewObserver) localPreviewObserver.disconnect();
    listEl.innerHTML = '';
    if (groups.length === 0) {
      const p = document.createElement('p');
      p.className = 'pd-muted';
      p.style.padding = '16px';
      p.style.textAlign = 'center';
      p.textContent = t('noMatchingFonts');
      listEl.appendChild(p);
      updateLocalFontsMoreButton(0, 0);
      return;
    }
    localPreviewObserver = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          if (!entry.isIntersecting) continue;
          const card = entry.target;
          const ref = card.dataset.fontRef;
          const fam = card.dataset.family;
          if (ref) {
            void ensureLocalFaceLoaded(ref).then((faceName) => {
              if (!faceName || seq !== localRenderSeq) return;
              const previewEl = card.querySelector('.pd-catalog-card__preview');
              if (previewEl) previewEl.style.fontFamily = `"${faceName}", "${fam}", sans-serif`;
            });
          }
          localPreviewObserver.unobserve(card);
        }
      },
      { rootMargin: '220px' },
    );
  }
  const slice = groups.slice(appendFrom, localFontsLimit);
  for (const group of slice) {
    const card = createLocalFontCard(group, sampleText, fontSize);
    listEl.appendChild(card);
    if (localPreviewObserver) localPreviewObserver.observe(card);
  }
  updateLocalFontsMoreButton(Math.min(localFontsLimit, groups.length), groups.length);
}

async function loadFonts(refresh = false) {
  try {
    const res = await fetch('/api/fonts', { method: refresh ? 'POST' : 'GET' });
    if (!res.ok) return;
    const data = await res.json();
    allFonts = data.fonts || [];
    localFontsLimit = 40;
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
  localFontsLimit = 40;
  renderFonts(e.target.value);
});
document.getElementById('local-size-slider')?.addEventListener('input', (e) => {
  const val = e.target.value;
  document.getElementById('local-size-val').textContent = `${val}px`;
  document.querySelectorAll('#font-list .pd-catalog-card__preview').forEach((el) => {
    el.style.fontSize = `${val}px`;
  });
});
function loadMoreLocalFonts() {
  const moreBtn = document.getElementById('fonts-load-more');
  if (!moreBtn || moreBtn.hidden) return;
  const prevLimit = localFontsLimit;
  localFontsLimit += 40;
  renderFonts(document.getElementById('font-search').value, prevLimit);
}

function loadMoreCatalogFonts() {
  const moreBtn = document.getElementById('catalog-load-more');
  if (!moreBtn || moreBtn.hidden || !catalogLoaded) return;
  const prevLimit = catalogLimit;
  catalogLimit += 30;
  renderCatalog(prevLimit);
}

document.getElementById('fonts-load-more')?.addEventListener('click', loadMoreLocalFonts);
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
  const sourceEl = document.getElementById('catalog-source-select');
  const scriptEl = document.getElementById('catalog-script-select');
  const catEl = document.getElementById('catalog-cat-select');
  if (sourceEl) {
    const prev = sourceEl.value;
    sourceEl.innerHTML = '';
    for (const s of [
      { id: 'all', key: 'sourceAll' },
      { id: 'direct', key: 'sourceDirect' },
      { id: 'official', key: 'sourceOfficial' },
    ]) {
      const opt = document.createElement('option');
      opt.value = s.id;
      opt.textContent = t(s.key);
      sourceEl.appendChild(opt);
    }
    if (prev) sourceEl.value = prev;
  }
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
  const opt = SCRIPT_OPTIONS.find((s) => s.id === scriptId) || SCRIPT_OPTIONS[0];
  return opt.sample;
}

async function ensurePreviewFaceLoaded(font, scriptId) {
  const safeScript = SCRIPT_OPTIONS.some((s) => s.id === scriptId) ? scriptId : 'all';
  const key = `${font.id}::${safeScript}`;
  const cachedFace = loadedPreviewFaces.get(key);
  if (cachedFace) return cachedFace;
  const faceName = `PDPrev_${font.id.replace(/[^a-z0-9]/gi, '_')}_${safeScript.replace(/[^a-z0-9]/gi, '_')}`;
  try {
    const weights = font.weights || [400];
    const prefWeight = weights.includes(400) ? 400 : weights[0] || 400;
    const url = `${catalogMirrorBase}/preview/${encodeURIComponent(font.id)}.woff2?family=${encodeURIComponent(font.family)}&weight=${prefWeight}&script=${encodeURIComponent(safeScript)}`;
    const face = new FontFace(faceName, `url("${url}")`);
    const loaded = await face.load();
    document.fonts.add(loaded);
    loadedPreviewFaces.set(key, faceName);
    return faceName;
  } catch {
    return null;
  }
}

function findMatchingLocalFont(font) {
  const targets = (font.matchFamilies || [font.family]).map((s) => s.toLowerCase());
  return allFonts.find((local) => {
    const fam = (local.family || '').toLowerCase();
    return targets.some((tName) => fam === tName || fam.startsWith(`${tName} `));
  }) || null;
}

function isOfficialFontInstalledLocally(font) {
  return Boolean(findMatchingLocalFont(font));
}

function getFilteredCatalog() {
  const q = (document.getElementById('catalog-search')?.value || '').trim().toLowerCase();
  const source = document.getElementById('catalog-source-select')?.value || 'all';
  const script = document.getElementById('catalog-script-select')?.value || 'all';
  const cat = document.getElementById('catalog-cat-select')?.value || 'all';
  const onlyVar = Boolean(document.getElementById('catalog-only-variable')?.checked);
  const onlyInst = Boolean(document.getElementById('catalog-only-installed')?.checked);

  const combined = [];
  if (source === 'all' || source === 'direct') {
    for (const f of catalogFonts) {
      combined.push(f);
    }
  }
  if (source === 'all' || source === 'official') {
    for (const o of officialFonts) {
      combined.push({ ...o, _isOfficial: true });
    }
  }

  return combined.filter((f) => {
    if (script !== 'all' && !(f.scripts || []).includes(script)) return false;
    if (cat !== 'all' && f.category !== cat) return false;
    if (onlyVar && !f.variable) return false;
    if (onlyInst) {
      const inst = f._isOfficial ? isOfficialFontInstalledLocally(f) : catalogInstalledSet.has(f.id);
      if (!inst) return false;
    }
    if (q) {
      const haystack = `${f.family} ${f.id} ${f.foundry || ''}`.toLowerCase();
      if (!haystack.includes(q)) return false;
    }
    return true;
  });
}

function createCatalogCard(font, sampleText, fontSize) {
  const isOfficial = Boolean(font._isOfficial);
  const installed = isOfficial ? isOfficialFontInstalledLocally(font) : catalogInstalledSet.has(font.id);
  const card = document.createElement('article');
  card.className = 'pd-catalog-card';
  card.dataset.fontId = font.id;
  if (isOfficial) card.dataset.official = '1';

  const head = document.createElement('div');
  head.className = 'pd-catalog-card__head';

  const meta = document.createElement('div');
  meta.className = 'pd-catalog-card__meta';
  const title = document.createElement('span');
  title.className = 'pd-catalog-card__title';
  title.textContent = font.family;
  const lic = document.createElement('span');
  lic.className = isOfficial ? 'pd-catalog-tag pd-catalog-tag--official' : 'pd-catalog-tag pd-catalog-tag--license';
  lic.textContent = font.license;
  const wTag = document.createElement('span');
  wTag.className = 'pd-catalog-tag';
  wTag.textContent = t('fontWeightsCount', { count: (font.weights || [400]).length });
  meta.append(title, lic, wTag);
  if (isOfficial && font.foundry) {
    const fTag = document.createElement('span');
    fTag.className = 'pd-catalog-tag';
    fTag.textContent = font.foundry;
    meta.appendChild(fTag);
  }
  if (font.variable) {
    const vTag = document.createElement('span');
    vTag.className = 'pd-catalog-tag';
    vTag.textContent = t('filterVariable');
    meta.appendChild(vTag);
  }
  if (isOfficial && installed) {
    const iTag = document.createElement('span');
    iTag.className = 'pd-catalog-tag pd-catalog-tag--installed';
    iTag.textContent = t('installedBadge');
    meta.appendChild(iTag);
  }

  const actionBtn = document.createElement('button');
  actionBtn.type = 'button';
  if (isOfficial) {
    actionBtn.className = 'pd-btn pd-btn--sm';
    actionBtn.textContent = t('officialDownloadBtn');
    actionBtn.addEventListener('click', () => {
      void openOfficialFontSite(font);
    });
  } else {
    actionBtn.className = installed ? 'pd-btn pd-btn--sm' : 'pd-btn pd-btn--primary pd-btn--sm';
    actionBtn.textContent = installed ? t('uninstallBtn') : t('installBtn');
    actionBtn.addEventListener('click', () => {
      if (catalogInstalledSet.has(font.id)) {
        void uninstallCatalogFont(font, actionBtn);
      } else {
        void installCatalogFont(font, actionBtn);
      }
    });
  }

  head.append(meta, actionBtn);

  if (isOfficial && !installed) {
    const box = document.createElement('div');
    box.className = 'pd-catalog-card__official-preview';
    const img = document.createElement('img');
    img.className = 'pd-catalog-card__specimen-img';
    img.src = `${catalogMirrorBase}/specimens/${encodeURIComponent(font.id)}.png`;
    img.alt = font.family;
    img.loading = 'lazy';
    img.decoding = 'async';
    img.style.height = `${Math.max(26, Math.round(fontSize * 1.45))}px`;
    const fallback = document.createElement('div');
    fallback.className = 'pd-catalog-card__official-sample';
    fallback.textContent = font.specimenNote || font.family;
    fallback.hidden = true;
    img.addEventListener('error', () => {
      img.hidden = true;
      fallback.hidden = false;
    });
    const note = document.createElement('div');
    note.className = 'pd-catalog-card__official-note';
    note.textContent = font.specimenNote ? `${font.specimenNote} · ${t('dropTitle')}` : t('dropTitle');
    box.append(img, fallback, note);
    card.append(head, box);
  } else {
    const preview = document.createElement('div');
    preview.className = 'pd-catalog-card__preview';
    preview.style.fontSize = `${fontSize}px`;
    if (isOfficial && installed) {
      const localMatch = findMatchingLocalFont(font);
      preview.style.fontFamily = `"${font.family}", sans-serif`;
      if (localMatch && localMatch.fontRef) {
        void ensureLocalFaceLoaded(localMatch.fontRef).then((faceName) => {
          if (faceName) {
            preview.style.fontFamily = `"${faceName}", "${localMatch.family}", "${font.family}", sans-serif`;
          }
        });
      }
    }
    preview.textContent = sampleText;
    card.append(head, preview);
  }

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
            void ensurePreviewFaceLoaded(font, scriptId).then((faceName) => {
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
    if (previewObserver && !font._isOfficial) previewObserver.observe(card);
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
    if (!res.ok) throw new Error(apiErrorMessage(data, res.status));
    catalogFonts = data.fonts || [];
    officialFonts = data.officialFonts || [];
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
    if (!res.ok) throw new Error(apiErrorMessage(data, res.status));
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
    if (!res.ok) throw new Error(apiErrorMessage(data, res.status));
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

['catalog-search'].forEach((id) => {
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
['catalog-source-select', 'catalog-cat-select', 'catalog-only-variable', 'catalog-only-installed'].forEach((id) => {
  document.getElementById(id)?.addEventListener('change', () => {
    catalogLimit = 30;
    if (catalogLoaded) renderCatalog();
  });
});

// --- Official Font Download Watch & Local Drag-and-Drop / File Import ---

async function openOfficialFontSite(font) {
  downloadWatchUntil = Date.now() + 15 * 60 * 1000;
  try {
    await fetch('/api/open-url', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ url: font.officialUrl }),
    });
  } catch {
    // ignore
  }
  void pollRecentDownloads(true);
}

function showDownloadBanner(item) {
  activeDownloadItem = item;
  const banner = document.getElementById('download-banner');
  const titleEl = document.getElementById('download-banner-title');
  const subEl = document.getElementById('download-banner-sub');
  if (!banner || !titleEl || !subEl) return;
  titleEl.textContent = t('downloadDetectedTitle', { name: item.name });
  subEl.textContent = t('downloadDetectedSub');
  banner.hidden = false;
}

function hideDownloadBanner() {
  activeDownloadItem = null;
  const banner = document.getElementById('download-banner');
  if (banner) banner.hidden = true;
}

async function pollRecentDownloads(force = false) {
  const catalogActive = document.getElementById('tab-catalog')?.classList.contains('is-active');
  if (!force && !catalogActive && Date.now() > downloadWatchUntil) return;
  try {
    const res = await fetch('/api/downloads/recent');
    if (!res.ok) return;
    const data = await res.json();
    const items = data.items || [];
    const next = items.find((it) => !dismissedDownloads.has(it.path));
    if (next && (!activeDownloadItem || activeDownloadItem.path !== next.path)) {
      showDownloadBanner(next);
    }
  } catch {
    // ignore
  }
}

async function importFontFiles(fileList) {
  const files = Array.from(fileList || []);
  if (files.length === 0) return;
  setCatalogFeedback(t('importingFonts'));
  setDirFeedback(t('importingFonts'));

  let totalFiles = 0;
  const allFamilies = new Set();
  try {
    for (const file of files) {
      const form = new FormData();
      form.append('file', file, file.name);
      const res = await fetch('/api/fonts/import', { method: 'POST', body: form });
      const data = await res.json();
      if (!res.ok) throw new Error(apiErrorMessage(data, res.status));
      totalFiles += (data.imported?.installedFiles || []).length;
      for (const fam of data.imported?.families || []) allFamilies.add(fam);
      allFonts = data.fonts || allFonts;
      document.getElementById('stat-fonts').textContent = String(data.fontCount ?? allFonts.length);
    }
    renderFonts(document.getElementById('font-search').value);
    if (catalogLoaded) renderCatalog();
    const msg = t('importSuccess', { count: totalFiles, families: [...allFamilies].join(', ') || 'OK' });
    setCatalogFeedback(msg);
    setDirFeedback(msg);
  } catch (err) {
    const errMsg = t('importError', { err: err.message || String(err) });
    setCatalogFeedback(errMsg, true);
    setDirFeedback(errMsg, true);
  }
}

async function importFromDownloadsBanner() {
  if (!activeDownloadItem) return;
  const target = activeDownloadItem;
  const btn = document.getElementById('download-banner-install');
  if (btn) {
    btn.disabled = true;
    btn.textContent = t('installingBtn');
  }
  try {
    const res = await fetch('/api/downloads/import', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: target.path }),
    });
    const data = await res.json();
    if (!res.ok) throw new Error(apiErrorMessage(data, res.status));
    dismissedDownloads.add(target.path);
    hideDownloadBanner();
    allFonts = data.fonts || allFonts;
    document.getElementById('stat-fonts').textContent = String(data.fontCount ?? allFonts.length);
    renderFonts(document.getElementById('font-search').value);
    if (catalogLoaded) renderCatalog();
    const msg = t('importSuccess', {
      count: (data.imported?.installedFiles || []).length,
      families: (data.imported?.families || []).join(', ') || target.name,
    });
    setCatalogFeedback(msg);
    setDirFeedback(msg);
  } catch (err) {
    const errMsg = t('importError', { err: err.message || String(err) });
    setCatalogFeedback(errMsg, true);
    setDirFeedback(errMsg, true);
  } finally {
    if (btn) {
      btn.disabled = false;
      btn.textContent = t('installBtn');
    }
  }
}

function setupDragDropAndImport() {
  const fileInput = document.getElementById('font-import-input');
  const overlay = document.getElementById('drop-overlay');
  let dragDepth = 0;

  ['import-fonts-local-btn', 'import-fonts-catalog-btn'].forEach((id) => {
    document.getElementById(id)?.addEventListener('click', () => {
      if (fileInput) {
        fileInput.value = '';
        fileInput.click();
      }
    });
  });

  fileInput?.addEventListener('change', (e) => {
    void importFontFiles(e.target.files);
  });

  window.addEventListener('dragenter', (e) => {
    if (!e.dataTransfer || !Array.from(e.dataTransfer.types || []).includes('Files')) return;
    e.preventDefault();
    dragDepth += 1;
    if (overlay) overlay.hidden = false;
  });
  window.addEventListener('dragover', (e) => {
    if (!e.dataTransfer || !Array.from(e.dataTransfer.types || []).includes('Files')) return;
    e.preventDefault();
  });
  window.addEventListener('dragleave', () => {
    dragDepth = Math.max(0, dragDepth - 1);
    if (dragDepth === 0 && overlay) overlay.hidden = true;
  });
  window.addEventListener('drop', (e) => {
    e.preventDefault();
    dragDepth = 0;
    if (overlay) overlay.hidden = true;
    if (e.dataTransfer?.files?.length) {
      void importFontFiles(e.dataTransfer.files);
    }
  });

  document.getElementById('download-banner-install')?.addEventListener('click', () => {
    void importFromDownloadsBanner();
  });
  document.getElementById('download-banner-dismiss')?.addEventListener('click', () => {
    if (activeDownloadItem) dismissedDownloads.add(activeDownloadItem.path);
    hideDownloadBanner();
  });
}

setupDragDropAndImport();
setupStudioTab();
window.addEventListener('focus', () => void pollRecentDownloads(true));
setTimeout(() => void pollRecentDownloads(true), 1200);
setInterval(() => void pollRecentDownloads(false), 3000);

// --- Color Profiles (ICC), Local Assets & Direct-Save Workspaces (Local History) ---

function setFeedback(id, msg, isError = false) {
  const el = document.getElementById(id);
  if (!el) return;
  el.textContent = msg || '';
  el.classList.toggle('is-error', Boolean(isError));
}

function renderWorkspaceRoots(roots = []) {
  currentWorkspaceRoots = roots || [];
  const segWs = document.getElementById('seg-count-ws');
  if (segWs) segWs.textContent = String(currentWorkspaceRoots.length);
  const listEl = document.getElementById('ws-dirs-list');
  if (!listEl) return;
  listEl.innerHTML = '';
  if (currentWorkspaceRoots.length === 0) {
    const p = document.createElement('p');
    p.className = 'pd-muted';
    p.textContent = t('noWorkspaces');
    listEl.appendChild(p);
    return;
  }
  for (const root of currentWorkspaceRoots) {
    const row = document.createElement('div');
    row.className = 'pd-dir-row';
    row.dataset.rootId = root.rootId;
    const pathEl = document.createElement('span');
    pathEl.className = 'pd-dir-row__path pd-mono pd-ltr-isolate';
    pathEl.dir = 'ltr';
    pathEl.textContent = root.path;
    pathEl.title = root.path;
    const actions = document.createElement('div');
    actions.className = 'pd-head__actions';
    const verBtn = document.createElement('button');
    verBtn.type = 'button';
    verBtn.className = 'pd-btn pd-btn--sm';
    verBtn.textContent = t('wsViewVersions');
    verBtn.addEventListener('click', () => void openWorkspaceFiles(root));
    const delBtn = document.createElement('button');
    delBtn.type = 'button';
    delBtn.className = 'pd-btn pd-btn--sm pd-btn--ghost';
    delBtn.textContent = t('removeDir');
    delBtn.addEventListener('click', () => void removeWorkspaceDir(root.rootId));
    actions.append(verBtn, delBtn);
    row.append(pathEl, actions);
    listEl.appendChild(row);
  }
}

async function openWorkspaceFiles(root) {
  const box = document.getElementById('ws-versions-box');
  if (!box) return;
  box.hidden = false;
  box.innerHTML = '';
  try {
    const res = await fetch(`/api/workspace/files?rootId=${encodeURIComponent(root.rootId)}`);
    const data = await res.json();
    const files = data.files || [];
    if (files.length === 0) {
      const p = document.createElement('p');
      p.className = 'pd-muted';
      p.textContent = t('wsNoFiles');
      box.appendChild(p);
      return;
    }
    for (const file of files) {
      const row = document.createElement('div');
      row.className = 'pd-version-row';
      const meta = document.createElement('span');
      meta.className = 'pd-version-row__meta pd-mono pd-ltr-isolate';
      meta.dir = 'ltr';
      meta.textContent = `${file.relPath} · ${t('wsVersionsCount', { count: file.versionCount || 0 })}`;
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'pd-btn pd-btn--sm';
      btn.textContent = t('wsViewVersions');
      btn.addEventListener('click', () => void showFileVersionHistory(root.rootId, file.relPath));
      row.append(meta, btn);
      box.appendChild(row);
    }
  } catch (err) {
    setFeedback('ws-feedback', String(err.message || err), true);
  }
}

function formatVersionKind(kind) {
  if (kind === 'autosave') return t('wsKindAutosave');
  if (kind === 'restore') return t('wsKindRestore');
  return t('wsKindManual');
}

function formatVersionLabel(label) {
  if (!label) return '';
  if (label === 'Before first PhotoDew save') return t('wsInitialBackupLabel');
  return label;
}

async function showFileVersionHistory(rootID, relPath) {
  const box = document.getElementById('ws-versions-box');
  if (!box) return;
  box.hidden = false;
  box.innerHTML = '';
  try {
    const res = await fetch(
      `/api/workspace/versions?rootId=${encodeURIComponent(rootID)}&relPath=${encodeURIComponent(relPath)}`,
    );
    const data = await res.json();
    const versions = data.versions || [];
    for (const v of versions) {
      const row = document.createElement('div');
      row.className = 'pd-version-row';
      const meta = document.createElement('span');
      meta.className = 'pd-version-row__meta pd-mono pd-ltr-isolate';
      meta.dir = 'ltr';
      const localizedLabel = formatVersionLabel(v.label);
      meta.textContent = `${v.savedAt.replace('T', ' ').slice(0, 19)} · ${formatVersionKind(v.kind)}${localizedLabel ? ` · ${localizedLabel}` : ''} (${v.sizeBytes} B)`;
      const restoreBtn = document.createElement('button');
      restoreBtn.type = 'button';
      restoreBtn.className = 'pd-btn pd-btn--sm pd-btn--primary';
      restoreBtn.textContent = t('wsRestoreBtn');
      restoreBtn.addEventListener('click', async () => {
        restoreBtn.disabled = true;
        try {
          const r = await fetch('/api/workspace/restore', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ rootId: rootID, relPath, versionId: v.versionId }),
          });
          if (!r.ok) throw new Error(`HTTP ${r.status}`);
          setFeedback('ws-feedback', t('wsRestored', { file: relPath }));
          await showFileVersionHistory(rootID, relPath);
        } catch (err) {
          setFeedback('ws-feedback', String(err.message || err), true);
          restoreBtn.disabled = false;
        }
      });
      row.append(meta, restoreBtn);
      box.appendChild(row);
    }
  } catch (err) {
    setFeedback('ws-feedback', String(err.message || err), true);
  }
}

async function addWorkspaceDir(path) {
  const trimmed = (path || '').trim();
  if (!trimmed) {
    setFeedback('ws-feedback', t('errEmptyPath'), true);
    return;
  }
  try {
    const res = await fetch('/api/workspace-dirs', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: trimmed }),
    });
    const data = await res.json();
    if (!res.ok) throw new Error(apiErrorMessage(data, res.status));
    document.getElementById('ws-dir-input').value = '';
    renderWorkspaceRoots(data.roots || []);
    setFeedback('ws-feedback', '');
    void loadStatus();
  } catch (err) {
    setFeedback('ws-feedback', t('errAddDir', { err: err.message || String(err) }), true);
  }
}

async function removeWorkspaceDir(rootID) {
  try {
    const res = await fetch('/api/workspace-dirs', {
      method: 'DELETE',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ rootId: rootID }),
    });
    const data = await res.json();
    if (!res.ok) throw new Error(apiErrorMessage(data, res.status));
    renderWorkspaceRoots(data.roots || []);
    const box = document.getElementById('ws-versions-box');
    if (box) box.hidden = true;
    void loadStatus();
  } catch (err) {
    setFeedback('ws-feedback', t('errRemoveDir', { err: err.message || String(err) }), true);
  }
}

function renderAssetDirs(dirs = []) {
  currentAssetDirs = dirs || [];
  const listEl = document.getElementById('asset-dirs-list');
  if (!listEl) return;
  listEl.innerHTML = '';
  if (currentAssetDirs.length === 0) {
    const p = document.createElement('p');
    p.className = 'pd-muted';
    p.textContent = t('noAssetDirs');
    listEl.appendChild(p);
    return;
  }
  for (const dir of currentAssetDirs) {
    const row = document.createElement('div');
    row.className = 'pd-dir-row';
    const pathEl = document.createElement('span');
    pathEl.className = 'pd-dir-row__path pd-mono pd-ltr-isolate';
    pathEl.dir = 'ltr';
    pathEl.textContent = dir;
    pathEl.title = dir;
    const delBtn = document.createElement('button');
    delBtn.type = 'button';
    delBtn.className = 'pd-btn pd-btn--sm pd-btn--ghost';
    delBtn.textContent = t('removeDir');
    delBtn.addEventListener('click', () => void removeAssetDir(dir));
    row.append(pathEl, delBtn);
    listEl.appendChild(row);
  }
}

async function addAssetDir(path) {
  const trimmed = (path || '').trim();
  if (!trimmed) {
    setFeedback('asset-feedback', t('errEmptyPath'), true);
    return;
  }
  try {
    const res = await fetch('/api/asset-dirs', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: trimmed }),
    });
    const data = await res.json();
    if (!res.ok) throw new Error(apiErrorMessage(data, res.status));
    document.getElementById('asset-dir-input').value = '';
    renderAssetDirs(data.dirs || []);
    document.getElementById('assets-count-badge').textContent = String(data.assetCount ?? 0);
    const segAssetsAdd = document.getElementById('seg-count-assets');
    if (segAssetsAdd) segAssetsAdd.textContent = String(data.assetCount ?? 0);
    setFeedback('asset-feedback', t('assetsScanned', { count: data.assetCount ?? 0 }));
    void loadStatus();
  } catch (err) {
    setFeedback('asset-feedback', t('errAddDir', { err: err.message || String(err) }), true);
  }
}

async function removeAssetDir(path) {
  try {
    const res = await fetch('/api/asset-dirs', {
      method: 'DELETE',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path }),
    });
    const data = await res.json();
    if (!res.ok) throw new Error(apiErrorMessage(data, res.status));
    renderAssetDirs(data.dirs || []);
    document.getElementById('assets-count-badge').textContent = String(data.assetCount ?? 0);
    const segAssetsAdd = document.getElementById('seg-count-assets');
    if (segAssetsAdd) segAssetsAdd.textContent = String(data.assetCount ?? 0);
    setFeedback('asset-feedback', '');
    void loadStatus();
  } catch (err) {
    setFeedback('asset-feedback', t('errRemoveDir', { err: err.message || String(err) }), true);
  }
}

function renderICCProfiles(profiles = []) {
  currentICCProfiles = profiles || [];
  const badge = document.getElementById('icc-count-badge');
  if (badge) badge.textContent = String(currentICCProfiles.length);
  const segIcc = document.getElementById('seg-count-icc');
  if (segIcc) segIcc.textContent = String(currentICCProfiles.length);
  const listEl = document.getElementById('icc-list');
  if (!listEl) return;
  listEl.innerHTML = '';
  for (const p of currentICCProfiles.slice(0, 80)) {
    const row = document.createElement('div');
    row.className = 'pd-icc-row';
    const name = document.createElement('span');
    name.className = 'pd-icc-row__name';
    name.textContent = p.name;
    name.title = p.name;
    const tags = document.createElement('div');
    tags.className = 'pd-icc-row__tags';
    const csCode = String(p.colorSpace || 'RGB').toUpperCase();
    const cs = document.createElement('span');
    const csClass = csCode === 'CMYK' ? 'pd-icc-cmyk' : csCode === 'GRAY' ? 'pd-icc-gray' : csCode === 'LAB' ? 'pd-icc-lab' : 'pd-icc-rgb';
    cs.className = `pd-icc-space ${csClass}`;
    cs.textContent = csCode;
    const dc = document.createElement('span');
    dc.className = 'pd-catalog-tag';
    dc.textContent = p.deviceClass || t('iccDeviceProfile');
    tags.append(cs, dc);
    row.append(name, tags);
    listEl.appendChild(row);
  }
}

let currentModels = [];
let modelsPollTimer = null;

function formatMB(bytes) {
  return `${(Number(bytes || 0) / (1024 * 1024)).toFixed(1)} MB`;
}

function renderModels(list = []) {
  currentModels = list || [];
  const installedCount = currentModels.filter((m) => m.installed).length;
  const segModels = document.getElementById('seg-count-models');
  if (segModels) segModels.textContent = `${installedCount}/${currentModels.length}`;
  const listEl = document.getElementById('models-list');
  if (!listEl) return;
  listEl.innerHTML = '';

  let anyDownloading = false;
  for (const m of currentModels) {
    if (m.downloading) anyDownloading = true;
    const row = document.createElement('div');
    row.className = `pd-model-row${m.error ? ' is-error' : ''}`;
    row.dataset.modelId = m.id;

    const top = document.createElement('div');
    top.className = 'pd-model-row__top';

    const info = document.createElement('div');
    info.className = 'pd-model-row__info';

    const titleRow = document.createElement('div');
    titleRow.className = 'pd-model-row__title';
    const nameEl = document.createElement('strong');
    nameEl.textContent = m.tier === 'quality' ? t('modelQualityName') : t('modelFastName');
    const sizeBadge = document.createElement('span');
    sizeBadge.className = 'pd-badge pd-badge--neutral pd-mono';
    sizeBadge.textContent = formatMB(m.bytes);
    titleRow.append(nameEl, sizeBadge);
    if (m.installed) {
      const readyBadge = document.createElement('span');
      readyBadge.className = 'pd-badge pd-badge--success';
      readyBadge.textContent = t('modelInstalled');
      titleRow.appendChild(readyBadge);
    }

    const meta = document.createElement('span');
    meta.className = 'pd-muted';
    meta.textContent = m.tier === 'quality' ? t('modelQualityDesc') : t('modelFastDesc');
    info.append(titleRow, meta);

    const actions = document.createElement('div');
    actions.className = 'pd-model-row__actions';
    if (m.downloading) {
      const pct = Math.round((m.progress || 0) * 100);
      const pctLabel = document.createElement('span');
      pctLabel.className = 'pd-muted';
      pctLabel.textContent = t('modelDownloading', { pct });
      const cancelBtn = document.createElement('button');
      cancelBtn.type = 'button';
      cancelBtn.className = 'pd-btn pd-btn--sm pd-btn--ghost';
      cancelBtn.textContent = t('modelCancelBtn');
      cancelBtn.addEventListener('click', () => void cancelModelDownload(m.jobId));
      actions.append(pctLabel, cancelBtn);
    } else if (m.installed) {
      const delBtn = document.createElement('button');
      delBtn.type = 'button';
      delBtn.className = 'pd-btn pd-btn--sm pd-btn--ghost';
      delBtn.textContent = t('modelRemoveBtn');
      delBtn.addEventListener('click', () => void removeModel(m.id));
      actions.appendChild(delBtn);
    } else {
      const dlBtn = document.createElement('button');
      dlBtn.type = 'button';
      dlBtn.className = 'pd-btn pd-btn--sm pd-btn--primary';
      dlBtn.textContent = t('modelDownloadBtn');
      dlBtn.addEventListener('click', () => void startModelDownload(m.id));
      actions.appendChild(dlBtn);
    }

    top.append(info, actions);
    row.appendChild(top);

    if (m.downloading) {
      const track = document.createElement('div');
      track.className = 'pd-progress-track';
      const fill = document.createElement('div');
      fill.className = 'pd-progress-fill';
      fill.style.width = `${Math.max(4, Math.round((m.progress || 0) * 100))}%`;
      track.appendChild(fill);
      row.appendChild(track);
    }
    if (m.error) {
      const errEl = document.createElement('div');
      errEl.className = 'pd-dir-feedback is-error';
      errEl.textContent = m.error;
      row.appendChild(errEl);
    }
    listEl.appendChild(row);
  }

  if (anyDownloading && !modelsPollTimer) {
    modelsPollTimer = setInterval(() => void refreshModels(), 800);
  } else if (!anyDownloading && modelsPollTimer) {
    clearInterval(modelsPollTimer);
    modelsPollTimer = null;
  }
}

async function refreshModels() {
  try {
    const res = await fetch('/api/models');
    if (res.ok) {
      const data = await res.json();
      renderModels(data.models || []);
    }
  } catch {
    // ignore transient errors
  }
}

async function startModelDownload(modelId) {
  try {
    const res = await fetch('/api/models/download', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ modelId }),
    });
    if (res.ok) {
      const data = await res.json();
      renderModels(data.models || []);
    }
  } catch {
    // ignore
  }
}

async function cancelModelDownload(jobId) {
  if (!jobId) return;
  try {
    const res = await fetch('/api/models/cancel', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ jobId }),
    });
    if (res.ok) {
      const data = await res.json();
      renderModels(data.models || []);
    }
  } catch {
    // ignore
  }
}

async function removeModel(modelId) {
  try {
    const res = await fetch('/api/models', {
      method: 'DELETE',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ modelId }),
    });
    if (res.ok) {
      const data = await res.json();
      renderModels(data.models || []);
    }
  } catch {
    // ignore
  }
}

async function loadStudio(refreshICC = false) {
  try {
    const [wsRes, astRes, iccRes, modRes] = await Promise.all([
      fetch('/api/workspace-dirs'),
      fetch('/api/assets'),
      fetch('/api/icc', { method: refreshICC ? 'POST' : 'GET' }),
      fetch('/api/models'),
    ]);
    if (wsRes.ok) {
      const wsData = await wsRes.json();
      renderWorkspaceRoots(wsData.roots || []);
    }
    if (astRes.ok) {
      const astData = await astRes.json();
      renderAssetDirs(astData.dirs || []);
      const count = String((astData.assets || []).length);
      document.getElementById('assets-count-badge').textContent = count;
      const segAssets = document.getElementById('seg-count-assets');
      if (segAssets) segAssets.textContent = count;
    }
    if (iccRes.ok) {
      const iccData = await iccRes.json();
      renderICCProfiles(iccData.profiles || []);
    }
    if (modRes.ok) {
      const modData = await modRes.json();
      renderModels(modData.models || []);
    }
    studioLoaded = true;
  } catch {
    // ignore transient errors
  }
}

function setupStudioTab() {
  const segButtons = document.querySelectorAll('.pd-seg-tab');
  segButtons.forEach((btn) => {
    btn.addEventListener('click', () => {
      const pane = btn.dataset.studioPane;
      segButtons.forEach((b) => b.classList.toggle('is-active', b === btn));
      document.querySelectorAll('.pd-studio-pane').forEach((p) => {
        p.classList.toggle('is-active', p.id === `studio-pane-${pane}`);
      });
    });
  });
  document.getElementById('add-ws-btn')?.addEventListener('click', () => {
    void addWorkspaceDir(document.getElementById('ws-dir-input').value);
  });
  document.getElementById('ws-dir-input')?.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      void addWorkspaceDir(e.target.value);
    }
  });
  document.getElementById('pick-ws-btn')?.addEventListener('click', async () => {
    try {
      const res = await fetch('/api/workspace-dirs/pick', { method: 'POST' });
      const data = await res.json();
      if (!res.ok) throw new Error(apiErrorMessage(data, res.status));
      if (!data.cancelled) {
        renderWorkspaceRoots(data.roots || []);
        void loadStatus();
      }
    } catch (err) {
      setFeedback('ws-feedback', t('errPickDir', { err: err.message || String(err) }), true);
    }
  });

  document.getElementById('add-asset-btn')?.addEventListener('click', () => {
    void addAssetDir(document.getElementById('asset-dir-input').value);
  });
  document.getElementById('asset-dir-input')?.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      void addAssetDir(e.target.value);
    }
  });
  document.getElementById('pick-asset-btn')?.addEventListener('click', async () => {
    try {
      const res = await fetch('/api/asset-dirs/pick', { method: 'POST' });
      const data = await res.json();
      if (!res.ok) throw new Error(apiErrorMessage(data, res.status));
      if (!data.cancelled) {
        renderAssetDirs(data.dirs || []);
        document.getElementById('assets-count-badge').textContent = String(data.assetCount ?? 0);
    const segAssetsAdd = document.getElementById('seg-count-assets');
    if (segAssetsAdd) segAssetsAdd.textContent = String(data.assetCount ?? 0);
        void loadStatus();
      }
    } catch (err) {
      setFeedback('asset-feedback', t('errPickDir', { err: err.message || String(err) }), true);
    }
  });

  document.getElementById('rescan-icc-btn')?.addEventListener('click', () => void loadStudio(true));
}
document.getElementById('catalog-size-slider')?.addEventListener('input', (e) => {
  const val = Number(e.target.value);
  document.getElementById('catalog-size-val').textContent = `${val}px`;
  document.querySelectorAll('.pd-catalog-card__preview').forEach((el) => {
    el.style.fontSize = `${val}px`;
  });
  document.querySelectorAll('.pd-catalog-card__specimen-img').forEach((img) => {
    img.style.height = `${Math.max(26, Math.round(val * 1.45))}px`;
  });
});
document.getElementById('catalog-load-more')?.addEventListener('click', loadMoreCatalogFonts);

function setupInfiniteScroll() {
  const scrollRoot = document.querySelector('.pd-main');
  const localMoreBtn = document.getElementById('fonts-load-more');
  const catalogMoreBtn = document.getElementById('catalog-load-more');
  if (!scrollRoot) return;

  const observer = new IntersectionObserver(
    (entries) => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue;
        if (entry.target === localMoreBtn && document.getElementById('tab-fonts')?.classList.contains('is-active')) {
          loadMoreLocalFonts();
        } else if (
          entry.target === catalogMoreBtn &&
          document.getElementById('tab-catalog')?.classList.contains('is-active')
        ) {
          loadMoreCatalogFonts();
        }
      }
    },
    { root: scrollRoot, rootMargin: '280px 0px' },
  );

  if (localMoreBtn) observer.observe(localMoreBtn);
  if (catalogMoreBtn) observer.observe(catalogMoreBtn);
}

setupInfiniteScroll();

// --- Auto-Update UI ---
let currentAgentVersion = '';
let latestUpdateStatus = null;
let updateDismissedVersion = '';
let updatePollTimer = null;
let updateMessageOverride = '';
let updateMessageIsError = false;

function setUpdateFeedback(msg, isError = false) {
  updateMessageOverride = msg || '';
  updateMessageIsError = Boolean(isError);
  renderUpdateCard(latestUpdateStatus);
}

function renderUpdateCard(st) {
  const card = document.getElementById('update-card');
  const titleEl = document.getElementById('update-card-title');
  const verEl = document.getElementById('update-card-ver');
  const descEl = document.getElementById('update-card-desc');
  const idleActions = document.getElementById('update-actions-idle');
  const availActions = document.getElementById('update-actions-avail');
  const applyBtn = document.getElementById('apply-update-btn');
  const navDot = document.getElementById('overview-update-dot');
  if (!card || !titleEl || !verEl || !descEl || !idleActions || !availActions || !applyBtn) return;

  const hasUpdate = Boolean(st && st.updateAvailable && st.latestVersion !== updateDismissedVersion);
  const curVer = (st && st.currentVersion) || currentAgentVersion;

  if (navDot) navDot.hidden = !hasUpdate;
  card.classList.toggle('is-available', hasUpdate);
  idleActions.hidden = hasUpdate;
  availActions.hidden = !hasUpdate;

  if (hasUpdate) {
    titleEl.textContent = t('updateAvailableTitle');
    verEl.textContent = `v${curVer} → v${st.latestVersion}`;
    const busy = st.state === 'downloading' || st.state === 'verifying' || st.state === 'installing' || st.state === 'restarting';
    applyBtn.disabled = busy;
    descEl.classList.toggle('is-error', st.state === 'error' || updateMessageIsError);
    descEl.classList.toggle('is-accent', busy);
    if (st.state === 'downloading') descEl.textContent = t('updateDownloading');
    else if (st.state === 'verifying') descEl.textContent = t('updateVerifying');
    else if (st.state === 'installing' || st.state === 'restarting') descEl.textContent = t('updateInstalling');
    else if (st.state === 'error') descEl.textContent = t('updateError', { err: st.error || '' });
    else if (updateMessageOverride) descEl.textContent = updateMessageOverride;
    else descEl.textContent = t('updateAvailableDesc');
    return;
  }

  titleEl.textContent = t('versionLabel');
  verEl.textContent = curVer ? `v${curVer}` : '';
  descEl.classList.toggle('is-error', updateMessageIsError);
  descEl.classList.toggle('is-accent', Boolean(updateMessageOverride) && !updateMessageIsError);
  descEl.textContent = updateMessageOverride || t('updateAvailableDesc');
}

async function checkForUpdates(manual = false) {
  const btn = document.getElementById('check-update-btn');
  if (manual) {
    if (btn) btn.disabled = true;
    setUpdateFeedback(t('checkingUpdate'));
  }
  try {
    const res = await fetch(`/api/update/check${manual ? '?force=1' : ''}`);
    const data = await res.json();
    if (!res.ok) throw new Error(apiErrorMessage(data, res.status));
    latestUpdateStatus = data;
    if (manual) updateDismissedVersion = '';
    if (manual) {
      updateMessageOverride = data.updateAvailable ? '' : t('upToDate', { version: data.currentVersion || currentAgentVersion });
      updateMessageIsError = false;
    }
    renderUpdateCard(data);
    if (data.state === 'downloading' || data.state === 'verifying' || data.state === 'installing' || data.state === 'restarting') {
      if (!updatePollTimer) {
        updatePollTimer = setInterval(() => void checkForUpdates(false), 1200);
      }
    } else if (updatePollTimer) {
      clearInterval(updatePollTimer);
      updatePollTimer = null;
    }
  } catch (err) {
    if (manual) {
      setUpdateFeedback(t('updateError', { err: err.message || String(err) }), true);
    }
  } finally {
    if (manual && btn) btn.disabled = false;
  }
}

async function applyUpdateNow() {
  const applyBtn = document.getElementById('apply-update-btn');
  if (applyBtn) applyBtn.disabled = true;
  try {
    const res = await fetch('/api/update/apply', { method: 'POST' });
    const data = await res.json();
    if (!res.ok) throw new Error(apiErrorMessage(data, res.status));
    latestUpdateStatus = data;
    updateMessageOverride = '';
    updateMessageIsError = false;
    renderUpdateCard(data);
    if (!updatePollTimer) {
      updatePollTimer = setInterval(() => void checkForUpdates(false), 1000);
    }
  } catch (err) {
    if (applyBtn) applyBtn.disabled = false;
    setUpdateFeedback(t('updateError', { err: err.message || String(err) }), true);
  }
}

document.getElementById('check-update-btn')?.addEventListener('click', () => void checkForUpdates(true));
document.getElementById('apply-update-btn')?.addEventListener('click', () => void applyUpdateNow());
document.getElementById('dismiss-update-btn')?.addEventListener('click', () => {
  if (latestUpdateStatus?.latestVersion) {
    updateDismissedVersion = latestUpdateStatus.latestVersion;
  }
  updateMessageOverride = '';
  updateMessageIsError = false;
  renderUpdateCard(latestUpdateStatus);
});

setupLocalePicker();
setupTabs();
void loadStatus();
void loadFonts(false);
setTimeout(() => void checkForUpdates(false), 2500);
setInterval(() => void loadStatus(), 4000);
