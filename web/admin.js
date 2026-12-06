'use strict';
(() => {
  const $ = s => document.querySelector(s);
  const panel = $('#admin'), content = $('#content'), title = $('#title'), footer = $('.main-footer'), btn = $('#admin-btn');
  let open = false, poll = 0, busy = false, loaded = false, prevTitle = '选择一个会话', adminStatusCache = {}, wasCompressing = false, compressActive = false;
  let switchTab = () => {};
  const el = (tag, cls, text) => { const n = document.createElement(tag); if (cls) n.className = cls; if (text !== undefined) n.textContent = text; return n };
  const typingTarget = t => !!t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.tagName === 'SELECT' || t.isContentEditable);
  const keyHint = (key, cls) => el('kbd', cls || '', key);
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
    const side = el('div', 'admin-side'), escHint = el('div', 'admin-esc');
    escHint.append(el('kbd', '', 'Esc'), el('span', '', '返回聊天'));
    side.append(Object.assign(el('div', 'admin-msg'), { id: 'admin-msg' }), escHint);
    head.append(intro, side);

    const resourceCard = el('article', 'card resource-card');
    const resHead = el('div', 'resource-head');
    const resTitle = el('div'); resTitle.append(el('h3', '', '资源占用'), el('p', 'resource-sub', '本地静态资源占用，每 2 秒刷新；可按类别单独压缩。'));
    resHead.append(resTitle);
    const resGrid = el('div', 'resource-grid');
    const diskBlock = el('div', 'resource-block');
    diskBlock.append(el('div', 'resource-label', '静态资源'), Object.assign(el('div', 'disk-stats'), { id: 'disk-stats' }));
    resGrid.append(diskBlock);
    const compressState = el('div', 'compress-state'); compressState.id = 'compress-state';
    resourceCard.append(resHead, resGrid, compressState);

    const grid = el('div', 'admin-grid');

    const statusCard = el('article', 'card'), statusTitle = el('h3', '', '后台状态');
    const statusGrid = el('div', 'status-grid'); statusGrid.id = 'admin-status';
    const phases = el('div', 'phases'); phases.id = 'admin-phases';
    const actions = el('div', 'actions');
    for (const [name, text, cls, key] of [['start', '启动后台', '', 'S'], ['stop', '停止后台', '', 'T'], ['sync', '立即同步', 'primary', 'Y']]) {
      const b = el('button', 'btn' + (cls ? ' ' + cls : ''), text);
      b.dataset.action = name; b.type = 'button'; b.setAttribute('aria-keyshortcuts', key);
      b.append(keyHint(key));
      b.addEventListener('click', () => act(name));
      const wrap = el('span', 'btn-wrap');
      wrap.append(b);
      actions.append(wrap);
    }
    statusCard.append(statusTitle, statusGrid, phases, actions);

    const formCard = el('article', 'card'), formTitle = el('h3', '', '设置');
    const form = el('form'); form.id = 'admin-form';
    const editRow = el('div', 'field-row field-row-main');
    editRow.append(
      field('文档路径', 'root', 'text', { placeholder: '例如 C:\\Users\\你\\Documents\\DingKB' }),
      field('同步间隔（分钟）', 'minutes', 'number', { min: '1', max: '1440' })
    );
    const roGroup = el('div', 'field-group');
    roGroup.append(el('div', 'field-group-title', '自动识别（只读）'));
    const roPair = el('div', 'field-row');
    roPair.append(
      field('UID', 'uid', 'text', { placeholder: '自动获取', readonly: 'readonly' }),
      field('数据库版本', 'version', 'select', [['3', 'V3'], ['2', 'V2']])
    );
    roGroup.append(
      field('钉钉账号目录', 'data_dir', 'text', { placeholder: '自动获取', readonly: 'readonly' }),
      roPair
    );
    form.append(editRow, roGroup);
    form.elements.version.disabled = true;
    const formActions = el('div', 'form-actions');
    const save = el('button', 'btn primary', '保存设置'); save.type = 'submit'; save.setAttribute('aria-keyshortcuts', 'Control+S');
    save.append(keyHint('Ctrl S'));
    formActions.append(save);
    form.append(formActions);
    form.addEventListener('submit', async e => {
      e.preventDefault(); if (busy) return;
      busy = true; save.disabled = true;
      try {
        const f = form.elements;
        const saved = await post('/api/admin/config', { root: f.root.value, minutes: Number(f.minutes.value) });
        fillForm(saved);
        note('设置已保存；后台运行中需重启后生效');
      } catch (err) { note(err.message, true) }
      finally { busy = false; save.disabled = false }
    });
    formCard.append(formTitle, form);

    grid.append(statusCard, formCard);
    const tabs = el('div', 'admin-tabs'); tabs.setAttribute('role', 'tablist');
    const resPanel = el('div', 'admin-tab-panel'), opsPanel = el('div', 'admin-tab-panel');
    resPanel.id = 'panel-resource'; opsPanel.id = 'panel-ops';
    switchTab = name => {
      for (const b of tabs.children) {
        const on = b.dataset.tab === name;
        b.classList.toggle('active', on);
        b.setAttribute('aria-selected', String(on));
      }
      resPanel.hidden = name !== 'resource';
      opsPanel.hidden = name !== 'ops';
    };
    for (const [name, text, key] of [['resource', '资源占用', 'R'], ['ops', '后台管理', 'B']]) {
      const b = el('button', 'admin-tab', text);
      b.type = 'button'; b.dataset.tab = name; b.setAttribute('role', 'tab'); b.setAttribute('aria-keyshortcuts', key);
      b.append(keyHint(key, 'tab-key'));
      b.addEventListener('click', () => switchTab(name));
      tabs.append(b);
    }
    resPanel.append(resourceCard); opsPanel.append(grid);
    switchTab('ops');
    box.append(head, tabs, resPanel, opsPanel, el('p', 'admin-note', '提示：停止后台会在当前同步完成后退出；修改文档路径或同步间隔后，需要重启后台才会生效。钉钉账号目录与 UID 由程序自动获取，仅供查看。网页仅监听 127.0.0.1，不接受外部访问。'));
    panel.append(box);
  }
  function fmtBytes(n) {
    n = Number(n) || 0;
    if (n < 1024) return n + ' B';
    const units = ['KB', 'MB', 'GB', 'TB'];
    let v = n / 1024, i = 0;
    while (v >= 1024 && i < units.length - 1) { v /= 1024; i++ }
    return v.toFixed(v >= 100 ? 0 : 1) + ' ' + units[i];
  }
  function renderMetrics(m) {
    const disk = m.disk || {};
    const box = $('#disk-stats'); if (!box) return;
    box.replaceChildren();
    const rows = [
      ['原始资源', disk.assets_bytes, (disk.asset_count || 0) + ' 个', disk.assets_path, 'assets'],
      ['缩略图', disk.thumbnails_bytes, (disk.thumbnail_count || 0) + ' 个', disk.thumbnails_path, 'thumbnails'],
      ['头像', disk.avatars_bytes, (disk.avatar_count || 0) + ' 个', disk.avatars_path, 'avatars'],
      ['数据库', disk.database_bytes, '', disk.database_path, ''],
    ];
    for (const [label, bytes, extra, path, target] of rows) {
      const row = el('div', 'disk-row');
      const name = el('div', 'disk-label');
      name.append(el('span', 'disk-name', label));
      if (path) { const p = el('span', 'disk-path', path); p.title = path; name.append(p) }
      row.append(name);
      if (extra) row.append(el('span', 'disk-count', extra));
      row.append(el('strong', 'disk-size', fmtBytes(bytes)));
      const action = el('span', 'disk-action');
      if (target) {
        const b = el('button', 'disk-compress', '压缩');
        b.type = 'button'; b.dataset.action = 'compress'; b.dataset.target = target;
        b.addEventListener('click', () => act('compress', target));
        const wrap = el('span', 'btn-wrap');
        wrap.append(b); action.append(wrap);
      }
      row.append(action);
      box.append(row);
    }
    const total = el('div', 'disk-row total');
    total.append(el('span', 'disk-name', '合计'), el('strong', 'disk-size', fmtBytes(disk.total_bytes)));
    box.append(total);
    syncActionState(adminStatusCache);
  }
  function usagePill(label, pct, text, bar, onClick) {
    const p = el('span', 'usage-pill');
    p.append(el('span', '', label));
    if (bar) {
      const b = el('span', 'mini'), i = el('i');
      i.style.width = Math.max(0, Math.min(100, Number(pct) || 0)) + '%';
      b.append(i); p.append(b);
    }
    p.append(el('b', '', text));
    p.title = label + ' ' + text + (onClick ? ' · 点击查看' : '');
    if (onClick) {
      p.classList.add('clickable');
      p.setAttribute('role', 'button');
      p.tabIndex = 0;
      p.addEventListener('click', onClick);
      p.addEventListener('keydown', e => {
        if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onClick() }
      });
    }
    return p;
  }
  function renderUsage(m) {
    const box = $('#usage'); if (!box) return;
    const proc = m.process || {}, disk = m.disk || {};
    box.replaceChildren(
      usagePill('CPU', proc.cpu_percent || 0, (proc.cpu_percent || 0).toFixed(0) + '%', true),
      usagePill('内存', 0, fmtBytes(proc.mem_bytes), false),
      usagePill('资源', 0, fmtBytes(disk.total_bytes), false, () => {
        if (!open) openAdmin();
        switchTab('resource');
      })
    );
  }
  async function loadMetrics(refresh) {
    try {
      const r = await fetch('/api/admin/metrics' + (refresh ? '?refresh=1' : ''));
      if (r.ok) { const m = await r.json(); renderMetrics(m); renderUsage(m) }
    } catch { /* 指标失败不影响主界面 */ }
  }
  function statusItem(label, value, cls) {
    const item = el('div', 'status-item');
    item.append(el('span', '', label), el('strong', cls || '', value));
    return item;
  }
  function syncActionState(s) {
    for (const b of panel.querySelectorAll('button[data-action]')) {
      const a = b.dataset.action;
      const blocked = a === 'start' ? s.running : a === 'stop' ? !s.running : (!s.running || s.syncing || s.compressing);
      b.disabled = busy || blocked;
      const wrap = b.closest('.btn-wrap');
      if (wrap) {
        let hint = '';
        if (b.disabled) {
          if (busy) hint = '正在处理上一条操作…';
          else if (a === 'start') hint = '后台已在运行';
          else if (a === 'stop') hint = '后台未运行';
          else if (!s.running) hint = '请先启动后台';
          else hint = s.compressing ? '正在批量压缩，请稍后' : '正在同步，请稍后';
        }
        wrap.title = hint;
      }
    }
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
    syncActionState(s);
    renderPhases(s);
    renderCompress(s);
    if (wasCompressing && !s.compressing) loadMetrics(true);
    wasCompressing = !!s.compressing;
  }
  function renderCompress(s) {
    const box = $('#compress-state'); if (!box) return;
    const label = s.compress_target || '全部资源';
    if (s.compressing) {
      // 压缩期间只更新文本与数量，保留进度条元素，避免动画被重置。
      if (!compressActive) { box.replaceChildren(); compressActive = true }
      let top = box.querySelector('.compress-top');
      if (!top) {
        top = el('div', 'compress-top');
        const right = el('span', 'compress-top-right');
        const count = el('strong');
        const stop = el('button', 'btn compress-stop', '停止压缩');
        stop.type = 'button';
        stop.addEventListener('click', () => act('compress_stop'));
        right.append(count, stop);
        top.append(el('span', 'compress-top-label'), right);
        box.append(top);
      }
      const total = Number(s.total) || 0, done = Number(s.completed) || 0;
      const pct = total ? Math.min(100, Math.round(done * 100 / total)) : 0;
      top.querySelector('.compress-top-label').textContent = '正在压缩' + label;
      top.querySelector('strong').textContent = total ? `${done}/${total} · ${pct}%` : '准备中…';
      const threads = Array.isArray(s.compress_workers) ? s.compress_workers : [];
      if (threads.length > 1) {
        let list = box.querySelector('.compress-threads');
        if (!list || list.children.length !== threads.length) {
          if (list) list.remove();
          list = el('div', 'compress-threads');
          for (let i = 0; i < threads.length; i++) {
            const row = el('div', 'compress-thread');
            const bar = el('div', 'phase-bar'), fill = el('i');
            fill.dataset.pct = '0';
            bar.append(fill);
            const name = el('span', 'thread-name');
            name.append(el('b', '', '线程 ' + (i + 1)), el('small', 'thread-done', ''));
            const file = el('span', 'thread-file');
            file.append(el('span', 'thread-fname', ''), el('span', 'thread-size', ''));
            row.append(name, bar, file);
            list.append(row);
          }
          box.append(list);
        }
        threads.forEach((w, i) => {
          const row = list.children[i]; if (!row) return;
          const done = row.querySelector('.thread-done');
          if (done) done.textContent = (Number(w.completed) || 0) + ' 张';
          const file = row.querySelector('.thread-file');
          const name = w.file || '';
          const size = Number(w.size) || 0;
          if (file) {
            const fname = file.querySelector('.thread-fname');
            if (fname && fname.dataset.name !== name) {
              fname.textContent = name || '—';
              fname.dataset.name = name;
            }
            const fsize = file.querySelector('.thread-size');
            if (fsize && fsize.dataset.size !== String(size)) {
              fsize.textContent = size ? fmtBytes(size) : '';
              fsize.dataset.size = String(size);
            }
            file.title = name + (size ? ' · ' + fmtBytes(size) : '');
          }
          const fill = row.querySelector('.phase-bar i'); if (!fill) return;
          const pct = Math.max(0, Math.min(100, Number(w.percent) || 0));
          const last = Number(fill.dataset.pct) || 0;
          if (pct < last) {
            // 新文件开始，先瞬间归零再平滑填充，避免倒退动画。
            fill.style.transition = 'none';
            fill.style.width = '0%';
            void fill.offsetWidth;
            fill.style.transition = '';
          }
          fill.style.width = pct + '%';
          fill.dataset.pct = String(pct);
        });
      } else {
        let bar = box.querySelector(':scope > .phase-bar');
        if (!bar) {
          bar = el('div', 'phase-bar');
          bar.append(el('i'));
          box.append(bar);
        }
        bar.firstChild.style.width = pct + '%';
      }
      return;
    }
    compressActive = false;
    box.replaceChildren();
    if (s.phase === '压缩完成') {
      const saved = Number(s.saved_bytes) || 0, totalSaved = Number(s.total_saved) || 0;
      box.append(el('div', 'compress-done', s.compress_total
        ? `上次压缩（${label}）：处理 ${s.compress_total} 张，实际压缩 ${s.compressed || 0} 张，本次节省 ${fmtBytes(saved)}${totalSaved > saved ? `，累计节省 ${fmtBytes(totalSaved)}` : ''}`
        : `上次压缩（${label}）：没有需要处理的资源`));
    } else if (s.phase === '压缩失败') {
      box.append(el('div', 'compress-error', '最近一次压缩失败：' + (s.last_error || '未知错误')));
    } else if (s.phase === '已停止') {
      box.append(el('div', 'compress-stopped', `压缩已停止（${label}）：本次已处理 ${Number(s.completed) || 0}/${Number(s.total) || 0} 张，下次压缩会继续处理未完成的资源`));
    }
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
      const active = s.syncing || s.compressing;
      const failed = last && (s.phase === '同步失败' || s.phase === '压缩失败' || s.phase === '已停止');
      const current = last && active && !p.done;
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
  async function act(name, target) {
    if (busy) return;
    busy = true;
    renderStatus(Object.assign({}, adminStatusCache));
    const label = { assets: '原始资源', thumbnails: '缩略图', avatars: '头像' }[target] || '';
    note(name === 'start' ? '正在启动后台…' : name === 'stop' ? '正在请求停止…' : name === 'compress' ? `已请求压缩${label || '资源'}…` : name === 'compress_stop' ? '正在停止压缩…' : '已请求立即同步');
    try {
      const body = { action: name };
      if (target) body.target = target;
      await post('/api/admin/action', body);
      await load(false);
      if (name === 'compress') { switchTab('resource'); setTimeout(() => loadMetrics(true), 2500); setTimeout(() => loadMetrics(true), 6000) }
    }
    catch (e) { note(e.message, true) }
    finally { busy = false; await load(false) }
  }
  function schedulePoll() {
    clearTimeout(poll);
    poll = setTimeout(async () => {
      await load(false);
      if (open) schedulePoll();
    }, adminStatusCache.compressing ? 150 : 1200);
  }
  function openAdmin() {
    prevTitle = title.textContent; panel.hidden = false; content.hidden = true; footer.hidden = true;
    title.textContent = '管理'; open = true; load(true); loadMetrics(false);
    schedulePoll();
  }
  function closeAdmin() {
    if (!open) return;
    open = false; clearTimeout(poll); panel.hidden = true; content.hidden = false; footer.hidden = false;
    title.textContent = prevTitle;
  }
  btn.addEventListener('click', () => open ? closeAdmin() : openAdmin());
  document.addEventListener('keydown', e => { if (open && e.key === 'Escape') closeAdmin() });
  document.addEventListener('keydown', e => {
    if (!open) return;
    if ((e.ctrlKey || e.metaKey) && !e.altKey && e.key.toLowerCase() === 's') {
      const form = $('#admin-form');
      if (form) { e.preventDefault(); form.requestSubmit() }
      return;
    }
    if (e.ctrlKey || e.metaKey || e.altKey || typingTarget(e.target)) return;
    const k = e.key.toLowerCase();
    if (k === 'r' || k === 'b') { e.preventDefault(); switchTab(k === 'r' ? 'resource' : 'ops'); return }
    const action = { s: 'start', t: 'stop', y: 'sync' }[k];
    if (!action) return;
    const actionBtn = panel.querySelector('button[data-action="' + action + '"]');
    if (actionBtn && !actionBtn.disabled) { e.preventDefault(); actionBtn.click() }
  });
  document.addEventListener('click', e => { if (open && e.target.closest('.conversation')) closeAdmin() }, true);
  build();
  loadMetrics(false);
  setInterval(() => loadMetrics(!!adminStatusCache.compressing), 2500);
})();
