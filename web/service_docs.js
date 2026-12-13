'use strict';
(() => {
  const DEFAULT_TOOLS = [
    {
      name: 'list_conversations',
      description: '列出或搜索本地钉钉会话（群聊/单聊），返回会话 ID、名称、消息数与最近摘要。',
      inputSchema: {
        type: 'object',
        properties: {
          kind: { type: 'string', enum: ['all', 'group', 'direct'], default: 'all', description: '会话类型：all(全部) / group(群聊) / direct(单聊)' },
          q: { type: 'string', description: '按会话名称模糊过滤' },
          limit: { type: 'integer', default: 50, description: '返回数量上限，默认 50，最大 200' },
        },
      },
    },
    {
      name: 'query_messages',
      description: '按会话、发送人、正文关键词或时间查询本地钉钉聊天记录。已同步的日历评论在 body 中。合并转发的 content_type 为 1500，可用 get_forwarded_record 读取内层消息。',
      inputSchema: {
        type: 'object',
        properties: {
          conversation_id: { type: 'string', description: '精确会话 ID' },
          conversation: { type: 'string', description: '会话名称模糊匹配' },
          kind: { type: 'string', enum: ['all', 'group', 'direct'], description: '会话类型：group(群聊) 或 direct(单聊)' },
          sender: { type: 'string', description: '发送人姓名/昵称模糊匹配' },
          sender_id: { type: 'string', description: '精确发送人 UID' },
          q: { type: 'string', description: '消息正文关键词（>=3 字符自动使用 FTS5 索引）' },
          since: { type: 'string', description: '起始时间：相对时间（30m/24h/7d/2w）、YYYY-MM-DD、RFC3339 或时间戳；留空不限' },
          until: { type: 'string', description: '截止时间，格式同 since' },
          include_notice: { type: 'boolean', default: false, description: '是否包含系统通知，默认 false' },
          limit: { type: 'integer', default: 50, description: '返回条数上限，默认 50，最大 200' },
          cursor: { type: 'string', description: '传入上页的 next_cursor，保持筛选条件不变，继续查询更早的消息。order 只影响页内排序。' },
          order: { type: 'string', enum: ['desc', 'asc'], default: 'desc', description: '排序：desc（最新在前，默认）或 asc（时间正序）' },
        },
      },
    },
    {
      name: 'get_forwarded_record',
      description: '展开合并转发，读取标题、摘要和原始消息的发送者、UID、毫秒时间戳与正文。',
      inputSchema: {
        type: 'object',
        required: ['conversation_id', 'key'],
        properties: {
          conversation_id: { type: 'string', description: '外层转发消息所在的会话 ID' },
          key: { type: 'string', description: '外层转发消息的 key' },
        },
      },
    },
    {
      name: 'get_person_recent_messages',
      description: '获取某个人的近期聊天信息（支持查看与该人的单聊、其在群聊中的发言，或全部范围）。',
      inputSchema: {
        type: 'object',
        properties: {
          name: { type: 'string', description: '联系人姓名或昵称（模糊匹配；与 sender_id 至少填一个）' },
          sender_id: { type: 'string', description: '精确联系人 UID，优先于 name，单聊包含双方发言' },
          scope: { type: 'string', enum: ['all', 'direct', 'group'], default: 'all', description: '范围：all（默认，单聊+群聊发言）/ direct（仅单聊）/ group（仅群聊发言）' },
          since: { type: 'string', description: '起始时间（可选，如 24h、7d、30d、YYYY-MM-DD；留空按最新返回不限时间）' },
          until: { type: 'string', description: '截止时间（可选）' },
          q: { type: 'string', description: '可选关键词过滤' },
          limit: { type: 'integer', default: 50, description: '返回条数上限，默认 50，最大 200' },
          cursor: { type: 'string', description: '传入上页的 next_cursor，保持筛选条件不变，继续查询更早的消息。order 只影响页内排序。' },
          order: { type: 'string', enum: ['asc', 'desc'], default: 'asc', description: '排序：asc（默认，时间正序方便阅读）或 desc（最新在前）' },
        },
      },
    },
    {
      name: 'get_group_recent_messages',
      description: '获取某个群组的近期聊天信息，可进一步按发送人、关键词与时间窗口过滤。',
      inputSchema: {
        type: 'object',
        properties: {
          name: { type: 'string', description: '群名称（模糊匹配；与 conversation_id 至少填一个）' },
          conversation_id: { type: 'string', description: '精确群会话 ID（可选，与 name 至少填一个）' },
          sender: { type: 'string', description: '按群内某位发送人过滤（可选）' },
          since: { type: 'string', description: '起始时间（可选，如 24h、7d、30d、YYYY-MM-DD；留空按最新返回不限时间）' },
          until: { type: 'string', description: '截止时间（可选）' },
          q: { type: 'string', description: '可选关键词过滤' },
          limit: { type: 'integer', default: 50, description: '返回条数上限，默认 50，最大 200' },
          cursor: { type: 'string', description: '传入上页的 next_cursor，保持筛选条件不变，继续查询更早的消息。order 只影响页内排序。' },
          order: { type: 'string', enum: ['asc', 'desc'], default: 'asc', description: '排序：asc（默认，时间正序方便阅读）或 desc（最新在前）' },
        },
      },
    },
  ];

  const DEFAULT_ENDPOINTS = [
    { method: 'GET', path: '/api/v1/health', desc: '服务健康与本地库统计' },
    { method: 'GET', path: '/api/v1/schema', desc: '获取全部 RESTful 端点参数规范与 MCP Tools 定义' },
    {
      method: 'GET', path: '/api/v1/conversations', desc: '查询会话列表（群聊/单聊）',
      params: [
        { name: 'kind', type: 'string', default: 'all', enum: ['all', 'group', 'direct'], desc: '会话类型过滤' },
        { name: 'q', type: 'string', desc: '按会话名称模糊匹配' },
        { name: 'limit', type: 'int', default: '50', desc: '返回上限（1–200）' },
      ],
    },
    {
      method: 'GET', path: '/api/v1/messages', desc: '多条件过滤查询聊天记录',
      params: [
        { name: 'conversation_id', type: 'string', desc: '精确会话 ID' },
        { name: 'conversation', type: 'string', desc: '会话名模糊匹配' },
        { name: 'kind', type: 'string', enum: ['all', 'group', 'direct'], desc: '会话类型' },
        { name: 'sender', type: 'string', desc: '发送人姓名/昵称模糊匹配' },
        { name: 'sender_id', type: 'string', desc: '精确发送人 UID' },
        { name: 'q', type: 'string', desc: '正文关键词（>=3 字符走 FTS5 索引）' },
        { name: 'since', type: 'string', desc: '起始时间：30m/24h/7d/2w、YYYY-MM-DD、RFC3339 或时间戳' },
        { name: 'until', type: 'string', desc: '截止时间，格式同 since' },
        { name: 'include_notice', type: 'bool', default: 'false', desc: '是否包含系统通知（1/true）' },
        { name: 'limit', type: 'int', default: '50', desc: '返回条数上限（1–200）' },
        { name: 'cursor', type: 'string', desc: '传入上页的 next_cursor，保持筛选条件不变，继续查询更早的消息。order 只影响页内排序。' },
        { name: 'order', type: 'string', default: 'desc', enum: ['desc', 'asc'], desc: 'desc 最新在前，asc 时间正序' },
      ],
    },
    {
      method: 'GET', path: '/api/v1/person/recent', desc: '获取某人近期聊天信息',
      params: [
        { name: 'name', type: 'string', desc: '联系人姓名/昵称（与 sender_id 至少填一个）' },
        { name: 'sender_id', type: 'string', desc: '精确联系人 UID，优先于 name，单聊包含双方发言' },
        { name: 'scope', type: 'string', default: 'all', enum: ['all', 'direct', 'group'], desc: 'all 单聊+群发言，direct 仅单聊，group 仅群发言' },
        { name: 'since', type: 'string', desc: '起始时间（留空不限时间，按最新返回）' },
        { name: 'until', type: 'string', desc: '截止时间（可选）' },
        { name: 'q', type: 'string', desc: '正文关键词（可选）' },
        { name: 'limit', type: 'int', default: '50', desc: '返回条数上限（1–200）' },
        { name: 'cursor', type: 'string', desc: '传入上页的 next_cursor，保持筛选条件不变，继续查询更早的消息。order 只影响页内排序。' },
        { name: 'order', type: 'string', default: 'desc', enum: ['desc', 'asc'], desc: '排序方向' },
      ],
    },
    {
      method: 'GET', path: '/api/v1/group/recent', desc: '获取群组近期聊天信息',
      params: [
        { name: 'name', type: 'string', desc: '群名称模糊匹配（与 conversation_id 至少填一个）' },
        { name: 'conversation_id', type: 'string', desc: '精确群会话 ID（可选）' },
        { name: 'sender', type: 'string', desc: '按群内某位发送人过滤（可选）' },
        { name: 'since', type: 'string', desc: '起始时间（留空不限时间，按最新返回）' },
        { name: 'until', type: 'string', desc: '截止时间（可选）' },
        { name: 'q', type: 'string', desc: '正文关键词（可选）' },
        { name: 'limit', type: 'int', default: '50', desc: '返回条数上限（1–200）' },
        { name: 'cursor', type: 'string', desc: '传入上页的 next_cursor，保持筛选条件不变，继续查询更早的消息。order 只影响页内排序。' },
        { name: 'order', type: 'string', default: 'desc', enum: ['desc', 'asc'], desc: '排序方向' },
      ],
    },
  ];

  function escCell(value) {
    return String(value == null ? '' : value).replace(/\|/g, '\\|').replace(/\r?\n/g, ' ');
  }

  function maskServiceToken(token) {
    const raw = String(token || '');
    if (!raw) return '';
    if (raw.length <= 10) return '••••••••••••';
    return raw.slice(0, 6) + '••••••••••••' + raw.slice(-4);
  }

  function resolveToken(token, maskToken) {
    if (!token) return '<TOKEN>';
    return maskToken ? maskServiceToken(token) : token;
  }

  function buildMCPDoc(info, tok) {
    const mcpUrl = info.mcp_url || 'http://127.0.0.1:47639/mcp';
    const stdioCmd = info.mcp_stdio_cmd || 'dingkb mcp';
    const tools = Array.isArray(info.mcp_tools) && info.mcp_tools.length ? info.mcp_tools : DEFAULT_TOOLS;

    const httpCfg = JSON.stringify({
      mcpServers: {
        dingkb: {
          url: mcpUrl,
          headers: {
            Authorization: `Bearer ${tok}`,
          },
        },
      },
    }, null, 2);

    const stdioParts = stdioCmd.trim().split(/\s+/);
    const stdioCfg = JSON.stringify({
      mcpServers: {
        dingkb: {
          command: stdioParts[0] || 'dingkb',
          args: stdioParts.length > 1 ? stdioParts.slice(1) : ['mcp'],
        },
      },
    }, null, 2);

    const lines = [
      '# DingKB MCP 服务自动接入指南',
      '',
      '请帮我接入本地 **DingKB（钉钉本地聊天知识库）** 的 MCP 服务。请根据我当前使用的 AI 客户端或开发工具，自动写入对应 MCP 配置并完成连通性验证。',
      '',
      '## 1. 服务基础信息',
      '',
      '- **服务名称**: `dingkb`',
      `- **Streamable HTTP 地址**: \`${mcpUrl}\``,
      `- **Stdio 启动命令**: \`${stdioCmd}\``,
      `- **鉴权方式（仅 HTTP 需要）**: \`Authorization: Bearer ${tok}\`（或 \`X-API-Key: ${tok}\`）`,
      '- **协议版本**: MCP Streamable HTTP（JSON-RPC 2.0，`2025-03-26`）',
      '- **访问范围**: 仅监听本机环回地址 `127.0.0.1`，数据全程留在本地',
      '',
      '## 2. 推荐配置（任选其一）',
      '',
      '### 方式一：Streamable HTTP（推荐，连接常驻后台）',
      '',
      '适用于支持远程 / HTTP MCP 的客户端（如 Cursor、Windsurf、Antigravity、Cline 等），需确保 DingKB 后台服务已启动（`dingkb start`）：',
      '',
      '```json',
      httpCfg,
      '```',
      '',
      '### 方式二：Stdio 本地子进程（无需 Token）',
      '',
      '适用于仅支持 Stdio MCP 的客户端（如 Claude Desktop），要求本机 `PATH` 中可执行 `dingkb`：',
      '',
      '```json',
      stdioCfg,
      '```',
      '',
      '## 3. 可用 MCP Tools',
      '',
    ];

    for (const tool of tools) {
      lines.push(`### \`${tool.name}\``);
      lines.push('');
      if (tool.description) {
        lines.push(tool.description);
        lines.push('');
      }
      const props = (tool.inputSchema && tool.inputSchema.properties) || {};
      const entries = Object.entries(props);
      if (entries.length) {
        lines.push('| 参数 | 类型 | 默认值 / 可选值 | 说明 |');
        lines.push('| --- | --- | --- | --- |');
        for (const [pname, pdef] of entries) {
          const meta = [];
          if (pdef.default !== undefined) meta.push(`默认 \`${pdef.default}\``);
          if (Array.isArray(pdef.enum) && pdef.enum.length) meta.push(pdef.enum.map(v => `\`${v}\``).join(' / '));
          lines.push(`| \`${escCell(pname)}\` | \`${escCell(pdef.type || 'any')}\` | ${escCell(meta.join('；') || '—')} | ${escCell(pdef.description || '')} |`);
        }
        lines.push('');
      }
    }

    lines.push('## 4. 请按以下步骤自动完成接入');
    lines.push('');
    lines.push('1. 识别我当前的 AI 客户端或编辑器配置文件位置，将 `dingkb` 合并到 `mcpServers` 中（优先使用 Streamable HTTP；若客户端仅支持 Stdio，则使用方式二）。');
    lines.push('2. 配置生效后，调用 `list_conversations`（参数 `{"limit": 5}`）验证连通性。');
    lines.push('3. 若返回连接失败（Connection Refused），提示我先运行 `dingkb start` 或在 DingKB 网页「后台管理」中启动后台服务。');
    lines.push('4. 后续查询聊天记录时，优先使用 `get_person_recent_messages`（按人）、`get_group_recent_messages`（按群）或 `query_messages`（多条件/关键词检索）。');
    lines.push('5. 当 `has_more` 为 true 时，保持原筛选条件，把响应中的 `next_cursor` 作为下一次请求的 `cursor`，继续向前查询更早消息。');
    lines.push('6. 遇到 `content_type: 1500` 的合并转发，将该条消息的 `conversation_id` 和 `key` 传给 `get_forwarded_record`，获取原始消息列表。关键词查询匹配外层消息正文，可在展开后检索内层文本。');

    return lines.join('\n');
  }

  function buildRESTDoc(info, tok) {
    const restBase = info.rest_base || 'http://127.0.0.1:47639/api/v1';
    const baseUrl = info.base_url || restBase.replace(/\/api\/v1\/?$/, '');
    const schemaUrl = info.schema_url || (restBase + '/schema');
    const rawEndpoints = Array.isArray(info.endpoints) && info.endpoints.length ? info.endpoints : DEFAULT_ENDPOINTS;
    const endpoints = rawEndpoints.filter(ep => ep.path !== '/mcp');

    const lines = [
      '# DingKB RESTful API 自动接入指南',
      '',
      '请帮我接入本地 **DingKB（钉钉本地聊天知识库）** 的 RESTful HTTP 服务。你可以直接通过 HTTP 请求（curl / Python / Node.js / Fetch 等）调用以下接口检索本地钉钉聊天记录。',
      '',
      '## 1. 服务基础信息',
      '',
      `- **RESTful Base URL**: \`${restBase}\``,
      `- **机器可读 Schema**: \`${schemaUrl}\``,
      `- **鉴权请求头**: \`Authorization: Bearer ${tok}\`（或 \`X-API-Key: ${tok}\`）`,
      '- **访问限制**: 仅监听本机 `127.0.0.1` / `localhost`，且 Host 校验仅放行本机地址',
      '- **前置条件**: DingKB 常驻后台服务处于运行状态（`dingkb start`）',
      '',
      '## 2. 接口清单与参数规范',
      '',
    ];

    for (const ep of endpoints) {
      lines.push(`### \`${ep.method} ${ep.path}\``);
      lines.push('');
      if (ep.desc) {
        lines.push(ep.desc);
        lines.push('');
      }
      if (Array.isArray(ep.params) && ep.params.length) {
        lines.push('| 参数 | 类型 | 必填 | 默认值 / 可选值 | 说明 |');
        lines.push('| --- | --- | --- | --- | --- |');
        for (const p of ep.params) {
          const meta = [];
          if (p.default) meta.push(`默认 \`${p.default}\``);
          if (Array.isArray(p.enum) && p.enum.length) meta.push(p.enum.map(v => `\`${v}\``).join(' / '));
          lines.push(`| \`${escCell(p.name)}\` | \`${escCell(p.type || 'string')}\` | ${p.required ? '是' : '否'} | ${escCell(meta.join('；') || '—')} | ${escCell(p.desc || '')} |`);
        }
        lines.push('');
      }
    }

    lines.push('## 3. 时间参数与响应结构');
    lines.push('');
    lines.push('- **时间参数 (`since` / `until`)**: 支持相对时间（`30m`、`24h`、`7d`、`2w`）、日期（`YYYY-MM-DD`）、`RFC3339` 或秒/毫秒时间戳；留空表示不限时间。');
    lines.push('- **消息列表响应**: 返回 JSON 对象 `{"messages": [...], "count": 20, "has_more": true, "next_cursor": "..."}`，每条消息包含 `key`、`conversation_id`、`conversation_name`、`conversation_kind`、`sender`、`timestamp`、`time`、`body`、`assets` 等字段。');
    lines.push('');
    lines.push('## 4. 快速调用示例（cURL）');
    lines.push('');
    lines.push('```bash');
    lines.push('# 1) 健康检查与本地库统计');
    lines.push(`curl -H "Authorization: Bearer ${tok}" "${baseUrl}/api/v1/health"`);
    lines.push('');
    lines.push('# 2) 查询某人近期聊天记录');
    lines.push(`curl -G -H "Authorization: Bearer ${tok}" --data-urlencode "name=张三" --data-urlencode "limit=20" "${baseUrl}/api/v1/person/recent"`);
    lines.push('');
    lines.push('# 3) 查询某群组近 7 天聊天记录');
    lines.push(`curl -G -H "Authorization: Bearer ${tok}" --data-urlencode "name=项目群" --data-urlencode "since=7d" --data-urlencode "limit=20" "${baseUrl}/api/v1/group/recent"`);
    lines.push('');
    lines.push('# 4) 按关键词全库搜索消息');
    lines.push(`curl -G -H "Authorization: Bearer ${tok}" --data-urlencode "q=进度" --data-urlencode "since=7d" --data-urlencode "limit=20" "${baseUrl}/api/v1/messages"`);
    lines.push('```');
    lines.push('');
    lines.push('## 5. 请按以下步骤自动完成接入');
    lines.push('');
    lines.push('1. 先请求 `GET /api/v1/health` 确认后台服务在线且 Token 鉴权通过。');
    lines.push('2. 若需要完整接口元数据，可请求 `GET /api/v1/schema` 动态读取最新端点与参数定义。');
    lines.push('3. 调用中文参数（如 `name`、`conversation`、`q`）时请做好 URL 编码。');
    lines.push('4. 若请求返回连接失败，提示我先运行 `dingkb start` 或在 DingKB 网页「后台管理」中启动后台服务。');

    return lines.join('\n');
  }

  function buildServiceDocs(serviceInfo, options) {
    const info = serviceInfo || {};
    const maskToken = !!(options && options.maskToken);
    const tok = resolveToken(info.token, maskToken);
    return [
      {
        id: 'mcp',
        label: 'MCP 接入说明',
        summary: '直接复制给支持 MCP 的 AI 客户端（Cursor、Claude Desktop、Windsurf、Antigravity、Cline 等），让 AI 自动写入配置并接入本地聊天记录工具。',
        markdown: buildMCPDoc(info, tok),
      },
      {
        id: 'rest',
        label: 'RESTful 接入说明',
        summary: '直接复制给 AI / Agent / 编程助手，让 AI 直接通过 HTTP API（cURL / Python / Node.js 等）检索本地聊天记录。',
        markdown: buildRESTDoc(info, tok),
      },
    ];
  }

  if (typeof window !== 'undefined') {
    window.buildServiceDocs = buildServiceDocs;
    window.maskServiceToken = maskServiceToken;
  }
  if (typeof module !== 'undefined') {
    module.exports = { buildServiceDocs, maskServiceToken };
  }
})();
