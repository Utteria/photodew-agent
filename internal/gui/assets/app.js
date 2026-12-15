let allFonts = [];
let currentToken = '';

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
  const listEl = document.getElementById('custom-dirs-list');
  if (!listEl) return;
  listEl.innerHTML = '';
  if (!dirs || dirs.length === 0) {
    listEl.innerHTML = '<p class="pd-muted">尚未添加自定义字体目录（当前仅扫描系统默认字体目录）。</p>';
    return;
  }
  for (const dir of dirs) {
    const row = document.createElement('div');
    row.className = 'pd-dir-row';
    const pathEl = document.createElement('span');
    pathEl.className = 'pd-dir-row__path pd-mono';
    pathEl.textContent = dir;
    pathEl.title = dir;
    const removeBtn = document.createElement('button');
    removeBtn.type = 'button';
    removeBtn.className = 'pd-btn pd-btn--sm pd-btn--ghost';
    removeBtn.textContent = '移除';
    removeBtn.addEventListener('click', () => void removeCustomDir(dir));
    row.append(pathEl, removeBtn);
    listEl.appendChild(row);
  }
}

async function addCustomDir(path) {
  const trimmed = (path || '').trim();
  if (!trimmed) {
    setDirFeedback('请输入要扫描的本地文件夹路径。', true);
    return;
  }
  setDirFeedback('正在扫描目录…');
  const res = await fetch('/api/font-dirs', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ path: trimmed }),
  });
  const data = await res.json();
  if (!res.ok) {
    setDirFeedback(`添加失败：${data.error || '目录不存在或无法读取'}`, true);
    return;
  }
  document.getElementById('custom-dir-input').value = '';
  allFonts = data.fonts || [];
  document.getElementById('stat-fonts').textContent = String(data.fontCount ?? allFonts.length);
  document.getElementById('font-dirs-hint').textContent = (data.fontDirs || []).join(' · ');
  renderCustomDirs(data.customDirs || []);
  renderFonts(document.getElementById('font-search').value);
  setDirFeedback(`已添加目录，当前共扫描到 ${allFonts.length} 个字体。`);
}

async function pickCustomDir() {
  setDirFeedback('');
  const res = await fetch('/api/font-dirs/pick', { method: 'POST' });
  const data = await res.json();
  if (!res.ok) {
    setDirFeedback(`无法打开文件夹选择器：${data.error || '请手动输入路径'}`, true);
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
  setDirFeedback(`已添加 ${data.added}，当前共扫描到 ${allFonts.length} 个字体。`);
}

async function removeCustomDir(path) {
  const res = await fetch('/api/font-dirs', {
    method: 'DELETE',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ path }),
  });
  const data = await res.json();
  if (!res.ok) {
    setDirFeedback(`移除失败：${data.error || '未知错误'}`, true);
    return;
  }
  allFonts = data.fonts || [];
  document.getElementById('stat-fonts').textContent = String(data.fontCount ?? allFonts.length);
  document.getElementById('font-dirs-hint').textContent = (data.fontDirs || []).join(' · ');
  renderCustomDirs(data.customDirs || []);
  renderFonts(document.getElementById('font-search').value);
  setDirFeedback(`已移除目录，当前共 ${allFonts.length} 个字体。`);
}

async function loadStatus() {
  const res = await fetch('/api/status');
  const data = await res.json();
  currentToken = data.token || '';
  document.getElementById('agent-version').textContent = `v${data.agentVersion} · MIT`;
  document.getElementById('stat-endpoint').textContent = data.endpoint;
  document.getElementById('stat-fonts').textContent = String(data.fontCount);
  document.getElementById('pairing-token').textContent = currentToken;
  document.getElementById('font-dirs-hint').textContent = (data.fontDirs || []).join(' · ');
  renderCustomDirs(data.customDirs || []);

  const auditEl = document.getElementById('audit-list');
  auditEl.innerHTML = '';
  const logs = data.auditLog || [];
  if (logs.length === 0) {
    auditEl.innerHTML = '<p class="pd-muted">暂无外部连接请求。</p>';
  } else {
    for (const entry of logs) {
      const row = document.createElement('div');
      row.className = 'pd-audit-row';
      row.innerHTML = `<span>${entry.timestamp}</span><span>${entry.origin || 'local'}</span><span>${entry.method} ${entry.detail || ''}</span><span>${entry.status}</span>`;
      auditEl.appendChild(row);
    }
  }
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
    listEl.innerHTML = '<p class="pd-muted" style="padding:16px;text-align:center;">未找到匹配的本机字体</p>';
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
  btn.textContent = '已复制 ✓';
  setTimeout(() => (btn.textContent = '复制密钥'), 1500);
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

setupTabs();
void loadStatus();
void loadFonts(false);
setInterval(() => void loadStatus(), 4000);
