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

async function loadStatus() {
  const res = await fetch('/api/status');
  const data = await res.json();
  currentToken = data.token || '';
  document.getElementById('agent-version').textContent = `v${data.agentVersion} · MIT`;
  document.getElementById('stat-endpoint').textContent = data.endpoint;
  document.getElementById('stat-fonts').textContent = String(data.fontCount);
  document.getElementById('pairing-token').textContent = currentToken;
  document.getElementById('font-dirs-hint').textContent = (data.fontDirs || []).join(' · ');

  const originsEl = document.getElementById('origins-list');
  originsEl.innerHTML = '';
  for (const origin of data.allowedOrigins || []) {
    const chip = document.createElement('span');
    chip.className = 'pd-chip';
    chip.textContent = origin;
    originsEl.appendChild(chip);
  }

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

setupTabs();
void loadStatus();
void loadFonts(false);
setInterval(() => void loadStatus(), 4000);
