'use strict';
(() => {
  const $ = s => document.querySelector(s);
  const panel = $('#admin'), content = $('#content'), title = $('#title'), footer = $('.main-footer'), btn = $('#admin-btn');
  let open = false, poll = 0, busy = false, loaded = false, prevTitle = '选择一个会话', adminStatusCache = {};
  const el = (tag, cls, text) => { const n = document.createElement(tag); if (cls) n.className = cls; if (text !== undefined) n.textContent = text; return n };
  const fmt = v => { if (!v) return '—'; const d = new Date(v); return isNaN(d) ? v : d.toLocaleString('zh-CN', { hour12: false }) };
  function note(text, bad) {
    const n = $('#admin-msg'); if (!n) return;
    n.textContent = text || ''; n.classList.toggle('bad', !!bad);
    clearTimeout(note.timer); if (text) note.timer = setTimeout(() => { n.textContent = '' }, 6000);
  }
  async function post(path, body) {
    const r = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
    if (!r.ok) throw new Error((await r.text()).trim() || '操作失败');
    return r.json().catch(() => ({}));
  }
  function field(label, name, type, extra) {
    const wrap = el('label', 'field');
    wrap.append(el('span', '', label));
    let input;
    if (type === 'select') {
      input = el('select'); input.name = name;
      for (const [v, t] of extra) { const o = el('option', '', t); o.value = v; input.append(o) }
    } else {
      input = el('input'); input.name = name; input.type = type; input.required = true;
      if (extra) for (const [k, v] of Object.entries(extra)) input.setAttribute(k, v);
    }
    wrap.append(input); return wrap;
  }
  function build() {
    panel.replaceChildren();
    const box = el('div', 'admin-inner'), head = el('div', 'admin-head'), intro = el('div');
    intro.append(el('div', 'eyebrow', 'LOCAL CONTROL'), el('h1', 'admin-title', '管理'), el('p', 'admin-sub', '管理后台同步与本机配置，全部操作只在本机生效。'));
    head.append(intro, Object.assign(el('div', 'admin-msg'), { id: 'admin-msg' }));
    const grid = el('div', 'admin-grid');

    const statusCard = el('article', 'card'), statusTitle = el('h3', '', '后台状态');
    const statusGrid = el('div', 'status-grid'); statusGrid.id = 'admin-status';
    const phases = el('div', 'phases'); phases.id = 'admin-phases';
    const actions = el('div', 'actions');
    for (const [name, text, cls] of [['start', '启动后台', ''], ['stop', '停止后台', ''], ['sync', '立即同步', 'primary']]) {
      const b = el('button', 'btn' + (cls ? ' ' + cls : ''), text);
      b.dataset.action = name; b.type = 'button';
      b.addEventListener('click', () => act(name));
      actions.append(b);
    }
    statusCard.append(statusTitle, statusGrid, phases, actions);

    const formCard = el('article', 'card'), formTitle = el('h3', '', '设置');
    const form = el('form'); form.id = 'admin-form';
    form.append(
      field('文档路径', 'root', 'text', { placeholder: '例如 C:\\Users\\你\\Documents\\DingKB' }),
      field('钉钉账号目录', 'data_dir', 'text', { placeholder: '选择包含 DBFiles 的账号目录' }),
      field('UID', 'uid', 'text', { placeholder: '钉钉账号 UID' }),
      field('数据库版本', 'version', 'select', [['3', 'V3'], ['2', 'V2']]),
      field('同步间隔（分钟）', 'minutes', 'number', { min: '1', max: '1440' })
    );
    const save = el('button', 'btn primary', '保存设置'); save.type = 'submit';
    form.append(save);
    form.addEventListener('submit', async e => {
      e.preventDefault(); if (busy) return;
      busy = true; save.disabled = true;
      try {
        const f = form.elements;
        const saved = await post('/api/admin/config', { root: f.root.value, data_dir: f.data_dir.value, uid: f.uid.value, version: f.version.value, minutes: Number(f.minutes.value) });
        fillForm(saved);
        note('设置已保存；后台运行中需重启后生效');
      } catch (err) { note(err.message, true) }
      finally { busy = false; save.disabled = false }
    });
    formCard.append(formTitle, form);

    grid.append(statusCard, formCard);
    box.append(head, grid, el('p', 'admin-note', '提示：停止后台会在当前同步完成后退出；修改文档路径或账号后，需要重启网页与后台才会生效。网页仅监听 127.0.0.1，不接受外部访问。'));
    panel.append(box);
  }
  function statusItem(label, value, cls) {
    const item = el('div', 'status-item');
    item.append(el('span', '', label), el('strong', cls || '', value));
    return item;
  }
  function renderStatus(s) {
    adminStatusCache = s || {};
    const grid = $('#admin-status'); if (!grid) return;
    grid.replaceChildren(
      statusItem('后台进程', s.running ? '运行中' : '未运行', s.running ? 'status-ok' : 'status-bad'),
      statusItem('同步状态', s.syncing ? '同步中' : '空闲'),
      statusItem('上次成功', fmt(s.last_success)),
      statusItem('下次同步', fmt(s.next)),
      statusItem('最近新增', (s.count || 0) + ' 条'),
      statusItem('最近错误', s.last_error || '无', s.last_error ? 'status-bad' : '')
    );
    for (const b of panel.querySelectorAll('[data-action]')) {
      b.disabled = busy || (b.dataset.action === 'start' ? s.running : b.dataset.action === 'stop' ? !s.running : !s.running || s.syncing);
    }
    renderPhases(s);
  }
  function renderPhases(s) {
    const box = $('#admin-phases'); if (!box) return;
    box.replaceChildren();
    if (!s.phases || !s.phases.length) {
      if (s.phase) box.append(el('div', 'phase current', s.phase));
      return;
    }
    s.phases.forEach((p, i) => {
      const last = i === s.phases.length - 1;
      const failed = last && (s.phase === '同步失败' || s.phase === '已停止');
      const current = last && s.syncing && !p.done;
      const row = el('div', 'phase ' + (p.done ? 'done' : failed ? 'failed' : current ? 'current' : ''));
      row.append(el('span', 'phase-icon', p.done ? '✓' : failed ? '✗' : current ? '●' : '○'), el('span', 'phase-name', p.name));
      let detail = '';
      if (p.total > 0) detail = p.done ? `已完成 ${p.completed}/${p.total}` : `${p.completed}/${p.total} · ${Math.min(100, Math.round(p.completed * 100 / p.total))}%`;
      else if (p.done) detail = '已完成';
      else if (failed) detail = '已中断';
      else if (current) detail = p.completed ? `进行中 · ${p.completed}` : '进行中…';
      if (p.done && p.duration_ms) detail += ` · ${(p.duration_ms / 1000).toFixed(1)}s`;
      row.append(el('span', 'phase-detail', detail));
      box.append(row);
      if (current && p.total > 0) {
        const bar = el('div', 'phase-bar'), fill = el('i');
        fill.style.width = Math.min(100, Math.round(p.completed * 100 / p.total)) + '%';
        bar.append(fill); box.append(bar);
      }
    });
  }
  function fillForm(c) {
    const f = $('#admin-form'); if (!f) return;
    f.elements.root.value = c.root || '';
    f.elements.data_dir.value = c.data_dir || '';
    f.elements.uid.value = c.uid || '';
    f.elements.version.value = c.version || '3';
    f.elements.minutes.value = c.minutes || 10;
  }
  async function load(initial) {
    try {
      const r = await fetch('/api/admin');
      if (!r.ok) throw new Error((await r.text()).trim() || '读取管理信息失败');
      const d = await r.json();
      renderStatus(d.status || {});
      if (initial || !loaded) { fillForm(d.config || {}); loaded = true }
    } catch (e) { note(e.message, true) }
  }
  async function act(name) {
    if (busy) return;
    busy = true;
    renderStatus(Object.assign({}, adminStatusCache));
    note(name === 'start' ? '正在启动后台…' : name === 'stop' ? '正在请求停止…' : '已请求立即同步');
    try { await post('/api/admin/action', { action: name }); await load(false) }
    catch (e) { note(e.message, true) }
    finally { busy = false; await load(false) }
  }
  function openAdmin() {
    prevTitle = title.textContent; panel.hidden = false; content.hidden = true; footer.hidden = true;
    title.textContent = '管理'; open = true; load(true);
    clearInterval(poll); poll = setInterval(() => load(false), 3000);
  }
  function closeAdmin() {
    if (!open) return;
    open = false; clearInterval(poll); panel.hidden = true; content.hidden = false; footer.hidden = false;
    title.textContent = prevTitle;
  }
  btn.addEventListener('click', () => open ? closeAdmin() : openAdmin());
  document.addEventListener('keydown', e => { if (open && e.key === 'Escape') closeAdmin() });
  document.addEventListener('click', e => { if (open && e.target.closest('.conversation')) closeAdmin() }, true);
  build();
})();
