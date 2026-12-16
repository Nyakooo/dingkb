'use strict';
(() => {
  const $ = s => document.querySelector(s);
  const panel = $('#admin'), content = $('#content'), title = $('#title'), footer = $('.main-footer'), btn = $('#admin-btn');
  let open = false, poll = 0, busy = false, loaded = false, prevTitle = '选择一个会话', adminStatusCache = {}, serviceInfo = null, tokenVisible = false, serviceSubTab = 'overview', serviceDocId = 'mcp', serviceDocView = 'preview', compressMode = 'smart', wasCompressing = false, compressActive = false;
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
    const resTitle = el('div'); resTitle.append(el('h3', '', '资源占用'), el('p', 'resource-sub', '本地静态资源占用，每 2 秒刷新；可按类别单独压缩，或一键打包导出全量数据与配置。'));
    const backupBtn = el('button', 'btn primary', '全量打包导出 (.zip)');
    backupBtn.type = 'button';
    backupBtn.title = '流式打包数据库热快照、附件、缩略图、头像与本机配置（支持后台运行时热备份）';
    backupBtn.addEventListener('click', () => {
      note('正在生成全量备份 ZIP，浏览器将自动开始下载…');
      const a = document.createElement('a');
      a.href = '/api/admin/backup';
      a.download = '';
      document.body.append(a);
      a.click();
      a.remove();
    });
    resHead.append(resTitle, backupBtn);
    const modeBar = el('div', 'compress-mode-bar');
    const modeGroup = el('div', 'compress-modes');
    modeGroup.setAttribute('role', 'radiogroup');
    modeGroup.setAttribute('aria-label', '压缩模式');
    const modeOptions = [
      ['lossless', '无损压缩', 'PNG / WebP 无损，重要资料归档'],
      ['smart', '智能压缩（推荐）', '截图无损保文字，照片 WebP Q90 + SSIM 质量门禁'],
      ['extreme', '极致压缩', '截图无损，照片 WebP Q80 + 清晰度检测'],
    ];
    const modeDesc = el('div', 'compress-mode-desc', modeOptions[1][2]);
    const syncModeButtons = () => {
      for (const btn of modeGroup.children) {
        const active = btn.dataset.mode === compressMode;
        btn.classList.toggle('active', active);
        btn.setAttribute('aria-checked', String(active));
      }
      const cur = modeOptions.find(x => x[0] === compressMode);
      if (cur) modeDesc.textContent = cur[2] + '（建议压缩前先点击右上角全量备份）';
    };
    for (const [id, label, desc] of modeOptions) {
      const b = el('button', 'compress-mode-btn', label);
      b.type = 'button';
      b.dataset.mode = id;
      b.title = desc;
      b.setAttribute('role', 'radio');
      b.addEventListener('click', () => { compressMode = id; syncModeButtons() });
      modeGroup.append(b);
    }
    const compressAllWrap = el('span', 'btn-wrap');
    const compressAllBtn = el('button', 'btn', '压缩全部');
    compressAllBtn.type = 'button';
    compressAllBtn.dataset.action = 'compress';
    compressAllBtn.addEventListener('click', () => act('compress', ''));
    compressAllWrap.append(compressAllBtn);
    modeBar.append(modeGroup, compressAllWrap);
    syncModeButtons();

    const resGrid = el('div', 'resource-grid');
    const diskBlock = el('div', 'resource-block');
    diskBlock.append(el('div', 'resource-label', '静态资源'), Object.assign(el('div', 'disk-stats'), { id: 'disk-stats' }));
    resGrid.append(diskBlock);
    const compressState = el('div', 'compress-state'); compressState.id = 'compress-state';
    resourceCard.append(resHead, modeBar, modeDesc, resGrid, compressState);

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
    const layoutField = el('div', 'field layout-field');
    const layoutLabel = el('span', '', '聊天布局');
    layoutLabel.id = 'chat-layout-label';
    const layoutSwitch = el('div', 'theme-switch');
    layoutSwitch.setAttribute('role', 'group');
    layoutSwitch.setAttribute('aria-labelledby', 'chat-layout-label');
    const layoutButtons = [];
    const syncLayout = () => {
      const cur = document.documentElement.dataset.chatLayout === 'left' ? 'left' : 'split';
      for (const b of layoutButtons) {
        const active = b.dataset.layout === cur;
        b.classList.toggle('active', active);
        b.setAttribute('aria-pressed', String(active));
      }
    };
    for (const [val, text] of [['split', '左右分布'], ['left', '统一左对齐']]) {
      const b = el('button', 'theme-btn', text);
      b.type = 'button';
      b.dataset.layout = val;
      b.addEventListener('click', () => {
        document.documentElement.dataset.chatLayout = val;
        try { localStorage.setItem('dingkb-chat-layout', val); } catch {}
        syncLayout();
        note('聊天布局已切换，即时生效');
      });
      layoutButtons.push(b);
      layoutSwitch.append(b);
    }
    syncLayout();
    layoutField.append(layoutLabel, layoutSwitch);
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
    form.append(editRow, layoutField, roGroup);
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
    const servicePanel = buildServicePanel();
    const tabs = el('div', 'admin-tabs'); tabs.setAttribute('role', 'tablist');
    const resPanel = el('div', 'admin-tab-panel'), opsPanel = el('div', 'admin-tab-panel'), svcPanel = el('div', 'admin-tab-panel');
    resPanel.id = 'panel-resource'; opsPanel.id = 'panel-ops'; svcPanel.id = 'panel-service';
    switchTab = name => {
      for (const b of tabs.children) {
        const on = b.dataset.tab === name;
        b.classList.toggle('active', on);
        b.setAttribute('aria-selected', String(on));
      }
      resPanel.hidden = name !== 'resource';
      opsPanel.hidden = name !== 'ops';
      svcPanel.hidden = name !== 'service';
      if (name === 'service') loadServiceInfo();
    };
    for (const [name, text, key] of [['resource', '资源占用', 'R'], ['ops', '后台管理', 'B'], ['service', '开放服务', 'A']]) {
      const b = el('button', 'admin-tab', text);
      b.type = 'button'; b.dataset.tab = name; b.setAttribute('role', 'tab'); b.setAttribute('aria-keyshortcuts', key);
      b.append(keyHint(key, 'tab-key'));
      b.addEventListener('click', () => switchTab(name));
      tabs.append(b);
    }
    resPanel.append(resourceCard); opsPanel.append(grid); svcPanel.append(servicePanel);
    switchTab('ops');
    box.append(head, tabs, resPanel, opsPanel, svcPanel, el('p', 'admin-note', '提示：停止后台会在当前同步完成后退出；修改文档路径或同步间隔后，需要重启后台才会生效。钉钉账号目录与 UID 由程序自动获取，仅供查看。开放服务仅监听本机环回地址（127.0.0.1），外部调用需携带 Bearer Token。'));
    panel.append(box);
    renderServiceDocs();
  }
  async function copyText(text, label) {
    try {
      await navigator.clipboard.writeText(text);
      note('已复制' + (label || '内容'));
    } catch {
      note('复制失败，请手动选择复制', true);
    }
  }
  function buildServicePanel() {
    const wrap = el('div', 'service-wrap');

    const subTabs = el('div', 'service-subtabs');
    subTabs.setAttribute('role', 'tablist');
    subTabs.setAttribute('aria-label', '开放服务二级页签');
    const overviewPanel = el('div', 'service-subpanel');
    overviewPanel.id = 'svc-panel-overview';
    const docsPanel = el('div', 'service-subpanel');
    docsPanel.id = 'svc-panel-docs';

    const switchSubTab = name => {
      serviceSubTab = name;
      for (const b of subTabs.children) {
        const on = b.dataset.subtab === name;
        b.classList.toggle('active', on);
        b.setAttribute('aria-selected', String(on));
      }
      overviewPanel.hidden = name !== 'overview';
      docsPanel.hidden = name !== 'docs';
      if (name === 'docs') renderServiceDocs();
    };
    for (const [name, text] of [['overview', '服务概览与调试'], ['docs', 'AI 接入文档']]) {
      const b = el('button', 'service-subtab', text);
      b.type = 'button';
      b.dataset.subtab = name;
      b.setAttribute('role', 'tab');
      b.addEventListener('click', () => switchSubTab(name));
      subTabs.append(b);
    }

    const infoCard = el('article', 'card service-card');
    const infoHead = el('div', 'resource-head');
    const infoTitle = el('div');
    infoTitle.append(el('h3', '', '对外开放服务（RESTful & MCP）'), el('p', 'resource-sub', '由常驻后台进程（dingkb start）提供，关闭网页后依然可用；支持外部脚本、Agent 或 MCP 客户端按条件检索本地聊天记录。'));
    const infoStat = el('span', 'service-stat', ''); infoStat.id = 'svc-stat';
    infoHead.append(infoTitle, infoStat);
    const metaBox = el('div', 'service-meta'); metaBox.id = 'svc-meta';
    const quickCopy = el('div', 'actions service-copy-row'); quickCopy.id = 'svc-copy-row';
    const refGrid = el('div', 'service-ref-grid'); refGrid.id = 'svc-ref-grid';
    infoCard.append(infoHead, metaBox, quickCopy, refGrid);

    const playCard = el('article', 'card service-playground');
    const playHead = el('div', 'resource-head');
    const playTitle = el('div');
    playTitle.append(el('h3', '', '在线调用与过滤调试'), el('p', 'resource-sub', '直接测试 RESTful 接口或 MCP JSON-RPC 工具，支持按人、群组、时间范围与关键词筛选。'));
    playHead.append(playTitle);

    const form = el('form', 'svc-form'); form.id = 'svc-play-form';
    const topRow = el('div', 'svc-grid-3');
    const modeSel = field('查询场景', 'scene', 'select', [
      ['person', '获取某人近期聊天'],
      ['group', '获取群组近期聊天'],
      ['messages', '多条件消息查询'],
      ['conversations', '会话列表查询'],
    ]);
    const protoSel = field('调用协议', 'proto', 'select', [
      ['rest', 'RESTful (GET /api/v1/...)'],
      ['mcp', 'MCP (POST /mcp JSON-RPC)'],
    ]);
    const sinceSel = field('时间范围 (since)', 'since', 'select', [
      ['', '不限时间（按最新返回）'],
      ['24h', '最近 24 小时 (24h)'],
      ['7d', '最近 7 天 (7d)'],
      ['30d', '最近 30 天 (30d)'],
    ]);
    sinceSel.querySelector('select').value = '';
    topRow.append(modeSel, protoSel, sinceSel);

    const filterRow = el('div', 'svc-grid-4');
    const targetF = field('人名 / 群名 / 会话名', 'target', 'text', { placeholder: '例如：张三 或 项目群' });
    targetF.querySelector('input').required = false;
    const senderF = field('发送人 (可选)', 'sender', 'text', { placeholder: '按发送人过滤' });
    senderF.querySelector('input').required = false;
    const queryF = field('关键词 q (可选)', 'q', 'text', { placeholder: '支持正文搜索' });
    queryF.querySelector('input').required = false;
    const scopeF = field('范围 / 类型', 'scope', 'select', [
      ['all', '全部'],
      ['direct', '仅单聊'],
      ['group', '仅群聊'],
    ]);
    filterRow.append(targetF, senderF, queryF, scopeF);

    const optRow = el('div', 'svc-grid-3');
    const limitF = field('返回条数 (limit)', 'limit', 'number', { min: '1', max: '200', value: '20' });
    const orderF = field('排序 (order)', 'order', 'select', [
      ['desc', '最新在前 (desc)'],
      ['asc', '时间正序 (asc)'],
    ]);
    const previewWrap = el('div', 'field');
    previewWrap.append(el('span', '', '请求预览'));
    const previewEl = el('code', 'svc-preview', ''); previewEl.id = 'svc-preview';
    previewWrap.append(previewEl);
    optRow.append(limitF, orderF, previewWrap);

    const actRow = el('div', 'svc-actions');
    const runBtn = el('button', 'btn primary', '发送调用'); runBtn.type = 'submit';
    const copyResBtn = el('button', 'btn', '复制响应 JSON'); copyResBtn.type = 'button';
    const metaOut = el('span', 'svc-out-meta', ''); metaOut.id = 'svc-out-meta';
    actRow.append(runBtn, copyResBtn, metaOut);

    const outBox = el('pre', 'svc-output', '点击“发送调用”查看接口返回结果…'); outBox.id = 'svc-output';

    const buildReq = () => {
      const f = form.elements;
      const scene = f.scene.value, proto = f.proto.value, target = f.target.value.trim(),
        sender = f.sender.value.trim(), q = f.q.value.trim(), since = f.since.value,
        scope = f.scope.value, limit = Number(f.limit.value) || 20, order = f.order.value;
      if (proto === 'mcp') {
        const toolMap = {
          person: 'get_person_recent_messages',
          group: 'get_group_recent_messages',
          messages: 'query_messages',
          conversations: 'list_conversations',
        };
        const args = { limit };
        if (scene === 'person') {
          if (target) args.name = target;
          if (scope && scope !== 'all') args.scope = scope;
          if (since) args.since = since;
          if (q) args.q = q;
          args.order = order;
        } else if (scene === 'group') {
          if (target) args.name = target;
          if (sender) args.sender = sender;
          if (since) args.since = since;
          if (q) args.q = q;
          args.order = order;
        } else if (scene === 'messages') {
          if (target) args.conversation = target;
          if (sender) args.sender = sender;
          if (scope && scope !== 'all') args.kind = scope;
          if (since) args.since = since;
          if (q) args.q = q;
          args.order = order;
        } else {
          if (scope && scope !== 'all') args.kind = scope;
          if (target || q) args.q = target || q;
        }
        const body = { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: toolMap[scene], arguments: args } };
        return { method: 'POST', url: '/mcp', body, label: 'POST /mcp · ' + toolMap[scene] };
      }
      const p = new URLSearchParams();
      p.set('limit', String(limit));
      let path = '/api/v1/messages';
      if (scene === 'person') {
        path = '/api/v1/person/recent';
        if (target) p.set('name', target);
        if (scope && scope !== 'all') p.set('scope', scope);
        if (since) p.set('since', since);
        if (q) p.set('q', q);
        p.set('order', order);
      } else if (scene === 'group') {
        path = '/api/v1/group/recent';
        if (target) p.set('name', target);
        if (sender) p.set('sender', sender);
        if (since) p.set('since', since);
        if (q) p.set('q', q);
        p.set('order', order);
      } else if (scene === 'conversations') {
        path = '/api/v1/conversations';
        if (scope && scope !== 'all') p.set('kind', scope);
        if (target || q) p.set('q', target || q);
      } else {
        if (target) p.set('conversation', target);
        if (sender) p.set('sender', sender);
        if (scope && scope !== 'all') p.set('kind', scope);
        if (since) p.set('since', since);
        if (q) p.set('q', q);
        p.set('order', order);
      }
      const url = path + '?' + p.toString();
      return { method: 'GET', url, label: 'GET ' + url };
    };
    const syncSceneUI = () => {
      const f = form.elements, sc = f.scene.value;
      const tLabel = targetF.querySelector('span');
      if (sc === 'person') {
        tLabel.textContent = '联系人姓名（必填）';
        f.target.placeholder = '例如：张三、李四';
      } else if (sc === 'group') {
        tLabel.textContent = '群名称（必填）';
        f.target.placeholder = '例如：项目群、产品群';
      } else if (sc === 'conversations') {
        tLabel.textContent = '会话名关键词（可选）';
        f.target.placeholder = '按群名或联系人名筛选';
      } else {
        tLabel.textContent = '会话名称（可选）';
        f.target.placeholder = '留空表示全库搜索';
      }
      f.sender.disabled = (sc === 'person' || sc === 'conversations');
      f.scope.disabled = (sc === 'group');
      f.since.disabled = (sc === 'conversations');
      f.order.disabled = (sc === 'conversations');
      f.q.disabled = (sc === 'conversations');
    };
    const syncPreview = () => { syncSceneUI(); previewEl.textContent = buildReq().label };
    form.addEventListener('input', syncPreview);
    form.addEventListener('change', syncPreview);
    copyResBtn.addEventListener('click', () => copyText(outBox.textContent, '响应结果'));
    form.addEventListener('submit', async e => {
      e.preventDefault();
      const req = buildReq();
      runBtn.disabled = true;
      metaOut.textContent = '请求中…';
      const t0 = performance.now();
      try {
        const r = await fetch('/api/admin/service/call', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ method: req.method, path: req.url, body: req.body }),
        });
        const ms = Math.round(performance.now() - t0);
        const text = await r.text();
        let pretty = text;
        try { pretty = JSON.stringify(JSON.parse(text), null, 2) } catch {}
        outBox.textContent = pretty;
        metaOut.textContent = `HTTP ${r.status} · ${ms} ms`;
        metaOut.classList.toggle('bad', !r.ok);
      } catch (err) {
        outBox.textContent = String(err.message || err);
        metaOut.textContent = '请求失败';
        metaOut.classList.add('bad');
      } finally {
        runBtn.disabled = false;
      }
    });

    form.append(topRow, filterRow, optRow, actRow, outBox);
    playCard.append(playHead, form);
    overviewPanel.append(infoCard, playCard);

    const docsCard = el('article', 'card service-docs-card');
    const docsHead = el('div', 'resource-head');
    const docsTitle = el('div');
    docsTitle.append(
      el('h3', '', 'AI 自动接入文档（Markdown）'),
      el('p', 'resource-sub', '选择 MCP 或 RESTful 接入说明，点击「一键复制给 AI」后直接粘贴到 AI 对话框即可自动完成配置与调用。')
    );
    docsHead.append(docsTitle);

    const docBar = el('div', 'svc-doc-bar');
    const docSwitch = el('div', 'theme-switch svc-doc-switch');
    docSwitch.setAttribute('role', 'tablist');
    docSwitch.setAttribute('aria-label', '选择 AI 接入文档类型');
    for (const [id, label] of [['mcp', 'MCP 接入说明'], ['rest', 'RESTful 接入说明']]) {
      const b = el('button', 'theme-btn', label);
      b.type = 'button';
      b.dataset.docId = id;
      b.setAttribute('role', 'tab');
      b.addEventListener('click', () => {
        serviceDocId = id;
        renderServiceDocs();
      });
      docSwitch.append(b);
    }

    const docOps = el('div', 'svc-doc-ops');
    const viewSwitch = el('div', 'theme-switch');
    viewSwitch.setAttribute('role', 'group');
    viewSwitch.setAttribute('aria-label', '文档展示方式');
    for (const [mode, label] of [['preview', '预览'], ['raw', 'Markdown 源码']]) {
      const b = el('button', 'theme-btn', label);
      b.type = 'button';
      b.dataset.docView = mode;
      b.addEventListener('click', () => {
        serviceDocView = mode;
        renderServiceDocs();
      });
      viewSwitch.append(b);
    }
    const docTokBtn = el('button', 'btn', '显示明文 Token');
    docTokBtn.type = 'button';
    docTokBtn.id = 'svc-doc-token-toggle';
    docTokBtn.addEventListener('click', () => {
      tokenVisible = !tokenVisible;
      renderServiceInfo();
    });
    const docCopyBtn = el('button', 'btn primary', '一键复制给 AI');
    docCopyBtn.type = 'button';
    docCopyBtn.id = 'svc-doc-copy';
    docCopyBtn.addEventListener('click', () => {
      if (typeof window.buildServiceDocs !== 'function') return;
      const docs = window.buildServiceDocs(serviceInfo || {}, { maskToken: false });
      const active = docs.find(d => d.id === serviceDocId) || docs[0];
      if (active) copyText(active.markdown, active.label + '（可直接粘贴给 AI）');
    });
    docOps.append(viewSwitch, docTokBtn, docCopyBtn);
    docBar.append(docSwitch, docOps);

    const docHint = el('div', 'svc-doc-hint');
    docHint.id = 'svc-doc-hint';
    const docPreview = el('div', 'svc-doc-preview');
    docPreview.id = 'svc-doc-preview';
    const docRaw = el('pre', 'svc-doc-raw');
    docRaw.id = 'svc-doc-raw';

    docsCard.append(docsHead, docBar, docHint, docPreview, docRaw);
    docsPanel.append(docsCard);

    wrap.append(subTabs, overviewPanel, docsPanel);
    switchSubTab(serviceSubTab);
    syncPreview();
    renderServiceDocs();
    return wrap;
  }
  function renderServiceDocs() {
    if (typeof window.buildServiceDocs !== 'function') return;
    const docs = window.buildServiceDocs(serviceInfo || {}, { maskToken: !tokenVisible });
    const active = docs.find(d => d.id === serviceDocId) || docs[0];
    if (!active) return;

    for (const b of panel.querySelectorAll('.svc-doc-switch button[data-doc-id]')) {
      const on = b.dataset.docId === active.id;
      b.classList.toggle('active', on);
      b.setAttribute('aria-selected', String(on));
    }
    for (const b of panel.querySelectorAll('button[data-doc-view]')) {
      const on = b.dataset.docView === serviceDocView;
      b.classList.toggle('active', on);
      b.setAttribute('aria-pressed', String(on));
    }
    const tokBtn = $('#svc-doc-token-toggle');
    if (tokBtn) {
      const hasToken = !!(serviceInfo && serviceInfo.token);
      tokBtn.hidden = !hasToken;
      tokBtn.textContent = tokenVisible ? '隐藏明文 Token' : '显示明文 Token';
    }
    const hint = $('#svc-doc-hint');
    if (hint) {
      const tokTip = serviceInfo && serviceInfo.token && !tokenVisible ? '（预览已脱敏，点击「一键复制给 AI」时会自动填入真实 Token）' : '';
      hint.textContent = active.summary + tokTip;
    }
    const preview = $('#svc-doc-preview');
    const raw = $('#svc-doc-raw');
    if (preview && raw) {
      const showRaw = serviceDocView === 'raw';
      preview.hidden = showRaw;
      raw.hidden = !showRaw;
      if (showRaw) {
        raw.textContent = active.markdown;
      } else {
        preview.replaceChildren();
        if (typeof renderMarkdown === 'function') {
          renderMarkdown(preview, active.markdown, () => {}, false);
        } else {
          preview.textContent = active.markdown;
        }
      }
    }
  }
  async function loadServiceInfo() {
    try {
      const r = await fetch('/api/admin/service');
      if (!r.ok) return;
      serviceInfo = await r.json();
      renderServiceInfo();
    } catch {}
  }
  function renderServiceInfo() {
    const s = serviceInfo; if (!s) return;
    const stat = $('#svc-stat');
    if (stat) {
      stat.textContent = (s.running ? '● 后台服务在线 · ' : '○ 后台未运行 · ') + `${s.conversations || 0} 个会话 · ${s.messages || 0} 条消息`;
      stat.classList.toggle('status-ok', !!s.running);
      stat.classList.toggle('status-bad', !s.running);
    }
    const meta = $('#svc-meta');
    if (meta) {
      meta.replaceChildren();
      const masked = s.token ? (tokenVisible ? s.token : (typeof window.maskServiceToken === 'function' ? window.maskServiceToken(s.token) : s.token.slice(0, 6) + '••••••••••••' + s.token.slice(-4))) : '未启用';
      const rows = [
        ['RESTful 地址', s.rest_base, s.rest_base],
        ['参数规范', s.schema_url || (s.rest_base + '/schema'), s.schema_url || (s.rest_base + '/schema')],
        ['MCP (HTTP)', s.mcp_url, s.mcp_url],
        ['MCP (Stdio)', s.mcp_stdio_cmd, s.mcp_stdio_cmd],
        ['API Token', masked, s.token || '', true],
      ];
      for (const [label, show, raw, isToken] of rows) {
        const row = el('div', 'svc-meta-row');
        row.append(el('span', 'svc-meta-label', label), el('code', 'svc-meta-val', show));
        const ops = el('span', 'svc-meta-ops');
        if (isToken && raw) {
          const toggle = el('button', 'disk-compress', tokenVisible ? '隐藏' : '显示');
          toggle.type = 'button';
          toggle.addEventListener('click', () => { tokenVisible = !tokenVisible; renderServiceInfo() });
          ops.append(toggle);
        }
        if (raw) {
          const cp = el('button', 'disk-compress', '复制');
          cp.type = 'button';
          cp.addEventListener('click', () => copyText(raw, label));
          ops.append(cp);
        }
        row.append(ops);
        meta.append(row);
      }
    }
    const copyRow = $('#svc-copy-row');
    if (copyRow) {
      copyRow.replaceChildren();
      const tok = s.token || '<TOKEN>';
      const curlCmd = `curl -H "Authorization: Bearer ${tok}" "${s.rest_base}/person/recent?name=张三&limit=20"`;
      const mcpHttpCfg = JSON.stringify({
        mcpServers: {
          dingkb: {
            url: s.mcp_url,
            headers: { Authorization: `Bearer ${tok}` },
          },
        },
      }, null, 2);
      const mcpStdioCfg = JSON.stringify({
        mcpServers: {
          dingkb: {
            command: 'dingkb',
            args: ['mcp'],
          },
        },
      }, null, 2);
      for (const [label, payload] of [
        ['复制 cURL 示例', curlCmd],
        ['复制 MCP HTTP 配置', mcpHttpCfg],
        ['复制 MCP Stdio 配置', mcpStdioCfg],
      ]) {
        const b = el('button', 'btn', label); b.type = 'button';
        b.addEventListener('click', () => copyText(payload, label.replace('复制 ', '')));
        copyRow.append(b);
      }
    }
    const refGrid = $('#svc-ref-grid');
    if (refGrid) {
      refGrid.replaceChildren();
      const left = el('div', 'svc-ref-col');
      left.append(el('div', 'resource-label', 'RESTFUL 端点（点击展开参数说明）'));
      for (const ep of (s.endpoints || [])) {
        const det = el('details', 'svc-ref-item');
        const sum = el('summary', 'svc-ref-sum');
        sum.append(el('span', 'svc-method', ep.method), el('code', 'svc-path', ep.path), el('span', 'svc-desc', ep.desc));
        det.append(sum);
        if (ep.params && ep.params.length) {
          const list = el('div', 'svc-params');
          for (const p of ep.params) {
            const row = el('div', 'svc-param-row');
            const head = el('span', 'svc-param-name');
            head.append(el('code', '', p.name));
            if (p.required) head.append(el('em', 'svc-req', '必填'));
            const meta = [p.type];
            if (p.default) meta.push('默认 ' + p.default);
            if (p.enum && p.enum.length) meta.push('可选: ' + p.enum.join(' | '));
            row.append(head, el('span', 'svc-param-meta', meta.join(' · ')), el('span', 'svc-param-desc', p.desc));
            list.append(row);
          }
          det.append(list);
        }
        left.append(det);
      }
      const right = el('div', 'svc-ref-col');
      right.append(el('div', 'resource-label', 'MCP TOOLS（客户端自动读取 Schema）'));
      for (const t of (s.mcp_tools || [])) {
        const det = el('details', 'svc-ref-item');
        const sum = el('summary', 'svc-ref-sum');
        sum.append(el('code', 'svc-path', t.name), el('span', 'svc-desc', t.description));
        det.append(sum);
        const props = (t.inputSchema && t.inputSchema.properties) || {};
        const entries = Object.entries(props);
        if (entries.length) {
          const list = el('div', 'svc-params');
          for (const [pname, pdef] of entries) {
            const row = el('div', 'svc-param-row');
            const head = el('span', 'svc-param-name');
            head.append(el('code', '', pname));
            const meta = [pdef.type || 'any'];
            if (pdef.default !== undefined) meta.push('默认 ' + String(pdef.default));
            if (Array.isArray(pdef.enum)) meta.push('可选: ' + pdef.enum.join(' | '));
            row.append(head, el('span', 'svc-param-meta', meta.join(' · ')), el('span', 'svc-param-desc', pdef.description || ''));
            list.append(row);
          }
          det.append(list);
        }
        right.append(det);
      }
      refGrid.append(left, right);
    }
    renderServiceDocs();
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
      const modeTag = s.compress_mode ? ` · ${s.compress_mode}` : '';
      top.querySelector('.compress-top-label').textContent = '正在压缩' + label + modeTag;
      top.querySelector('strong').textContent = total ? `${done}/${total} · ${pct}%` : '准备中…';
      let overall = box.querySelector(':scope > .phase-bar');
      if (!overall) {
        overall = el('div', 'phase-bar');
        overall.append(el('i'));
        box.append(overall);
      }
      overall.firstChild.style.width = pct + '%';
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
            fill.dataset.fileKey = '';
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
          const completed = Number(w.completed) || 0;
          const doneEl = row.querySelector('.thread-done');
          if (doneEl) doneEl.textContent = completed + ' 张';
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
          const wPct = Math.max(0, Math.min(100, Number(w.percent) || 0));
          const last = Number(fill.dataset.pct) || 0;
          const fileKey = `${completed}:${name}`;
          const fileChanged = fill.dataset.fileKey !== '' && fill.dataset.fileKey !== fileKey;
          if (fileChanged || wPct < last) {
            // 新文件开始（即使两次轮询刚好落到相同百分比），先归零再平滑推进，避免视觉卡死。
            fill.style.transition = 'none';
            fill.style.width = '0%';
            void fill.offsetWidth;
            fill.style.transition = '';
          }
          fill.classList.toggle('active', wPct > 0 && wPct < 100);
          fill.style.width = wPct + '%';
          fill.dataset.pct = String(wPct);
          fill.dataset.fileKey = fileKey;
        });
      } else {
        const list = box.querySelector('.compress-threads');
        if (list) list.remove();
      }
      return;
    }
    compressActive = false;
    box.replaceChildren();
    if (s.phase === '压缩完成') {
      const saved = Number(s.saved_bytes) || 0, totalSaved = Number(s.total_saved) || 0;
      const modeTag = s.compress_mode ? ` / ${s.compress_mode}` : '';
      box.append(el('div', 'compress-done', s.compress_total
        ? `上次压缩（${label}${modeTag}）：处理 ${s.compress_total} 张，实际压缩 ${s.compressed || 0} 张，本次节省 ${fmtBytes(saved)}${totalSaved > saved ? `，累计节省 ${fmtBytes(totalSaved)}` : ''}`
        : `上次压缩（${label}${modeTag}）：没有需要处理的资源`));
    } else if (s.phase === '压缩失败') {
      box.append(el('div', 'compress-error', '最近一次压缩失败：' + (s.last_error || '未知错误')));
    } else if (s.phase === '已停止') {
      box.append(el('div', 'compress-stopped', `压缩已停止（${label}）：本次已处理 ${Number(s.completed) || 0}/${Number(s.total) || 0} 张，下次压缩会继续处理未完成的资源`));
    }
  }
  function renderPhases(s) {
    const box = $('#admin-phases'); if (!box) return;
    const prevCount = box.dataset.phaseCount || '';
    const prevScrollTop = box.scrollTop;
    const wasAtBottom = prevCount === '' || (box.scrollHeight - box.scrollTop - box.clientHeight <= 24);
    box.replaceChildren();
    if (!s.phases || !s.phases.length) {
      box.dataset.phaseCount = '0';
      if (s.phase) {
        const done = s.phase === '同步完成' || s.phase === '压缩完成';
        const failed = s.phase === '同步失败' || s.phase === '压缩失败' || s.phase === '已停止';
        const row = el('div', 'phase ' + (done ? 'done' : failed ? 'failed' : 'current'));
        row.append(
          el('span', 'phase-icon', done ? '✓' : failed ? '✗' : '●'),
          el('span', 'phase-name', s.phase)
        );
        box.append(row);
      }
      return;
    }
    const active = !!(s.syncing || s.compressing);
    let currentRow = null;
    s.phases.forEach((p, i) => {
      const last = i === s.phases.length - 1;
      const failed = !p.done && (s.phase === '同步失败' || s.phase === '压缩失败' || s.phase === '已停止');
      const current = active && !p.done;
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
      if (current) currentRow = row;
      if (current && p.total > 0) {
        const bar = el('div', 'phase-bar'), fill = el('i');
        fill.style.width = Math.min(100, Math.round(p.completed * 100 / p.total)) + '%';
        bar.append(fill); box.append(bar);
      }
      if (last && !active && (s.phase === '同步完成' || s.phase === '压缩完成')) {
        const doneRow = el('div', 'phase done');
        const summary = s.phase === '同步完成' ? `新增 ${Number(s.count) || 0} 条` : '已完成';
        doneRow.append(el('span', 'phase-icon', '✓'), el('span', 'phase-name', s.phase), el('span', 'phase-detail', summary));
        box.append(doneRow);
      }
    });
    const nextCount = String(s.phases.length) + ':' + (s.phase || '');
    const changed = prevCount !== nextCount;
    box.dataset.phaseCount = nextCount;
    if (wasAtBottom || changed) {
      if (currentRow && active) {
        const top = currentRow.offsetTop;
        const bottom = top + currentRow.offsetHeight + 16;
        if (bottom > box.clientHeight) box.scrollTop = bottom - box.clientHeight;
        else box.scrollTop = box.scrollHeight;
      } else {
        box.scrollTop = box.scrollHeight;
      }
    } else {
      box.scrollTop = prevScrollTop;
    }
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
    const modeName = { lossless: '无损压缩', smart: '智能压缩', extreme: '极致压缩' }[compressMode] || '智能压缩';
    note(name === 'start' ? '正在启动后台…' : name === 'stop' ? '正在请求停止…' : name === 'compress' ? `已请求${modeName}（${label || '全部资源'}）…` : name === 'compress_stop' ? '正在停止压缩…' : '已请求立即同步');
    try {
      const body = { action: name };
      if (target) body.target = target;
      if (name === 'compress') body.mode = compressMode;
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
    if (k === 'r' || k === 'b' || k === 'a') { e.preventDefault(); switchTab(k === 'r' ? 'resource' : k === 'a' ? 'service' : 'ops'); return }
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
