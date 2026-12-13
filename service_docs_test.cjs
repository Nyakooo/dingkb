'use strict';
const assert = require('node:assert/strict');
const { buildServiceDocs, maskServiceToken } = require('./web/service_docs.js');
const { renderMarkdown } = require('./web/markdown.js');

// Synthetic test fixture only (no real credentials or personal data)
const sampleInfo = {
  running: true,
  base_url: 'http://127.0.0.1:47639',
  rest_base: 'http://127.0.0.1:47639/api/v1',
  schema_url: 'http://127.0.0.1:47639/api/v1/schema',
  mcp_url: 'http://127.0.0.1:47639/mcp',
  mcp_stdio_cmd: 'dingkb mcp',
  token: '0123456789abcdef0123456789abcdef',
  endpoints: [
    { method: 'GET', path: '/api/v1/health', desc: '服务健康与本地库统计' },
    {
      method: 'GET',
      path: '/api/v1/person/recent',
      desc: '获取某人近期聊天信息',
      params: [
        { name: 'name', type: 'string', required: true, desc: '联系人姓名' },
        { name: 'scope', type: 'string', default: 'all', enum: ['all', 'direct', 'group'], desc: '范围' },
      ],
    },
    { method: 'POST', path: '/mcp', desc: 'MCP Streamable HTTP' },
  ],
  mcp_tools: [
    {
      name: 'list_conversations',
      description: '列出本地会话',
      inputSchema: {
        type: 'object',
        properties: {
          limit: { type: 'integer', default: 50, description: '返回上限' },
        },
      },
    },
  ],
};

assert.equal(maskServiceToken('0123456789abcdef0123456789abcdef'), '012345••••••••••••cdef');
assert.equal(maskServiceToken('short'), '••••••••••••');
assert.equal(maskServiceToken(''), '');

// Unmasked docs for copy-to-AI
const realDocs = buildServiceDocs(sampleInfo, { maskToken: false });
assert.equal(realDocs.length, 2);
assert.deepEqual(realDocs.map(d => d.id), ['mcp', 'rest']);

const mcpDoc = realDocs[0].markdown;
assert.ok(mcpDoc.includes('http://127.0.0.1:47639/mcp'));
assert.ok(mcpDoc.includes('Bearer 0123456789abcdef0123456789abcdef'));
assert.ok(mcpDoc.includes('"command": "dingkb"'));
assert.ok(mcpDoc.includes('list_conversations'));
assert.ok(mcpDoc.includes('默认 `50`'));

const restDoc = realDocs[1].markdown;
assert.ok(restDoc.includes('http://127.0.0.1:47639/api/v1'));
assert.ok(restDoc.includes('Bearer 0123456789abcdef0123456789abcdef'));
assert.ok(restDoc.includes('GET /api/v1/health'));
assert.ok(restDoc.includes('GET /api/v1/person/recent'));
assert.ok(!restDoc.includes('### `POST /mcp`'), 'RESTful doc should exclude POST /mcp');

// Masked docs for on-screen preview
const maskedDocs = buildServiceDocs(sampleInfo, { maskToken: true });
assert.ok(!maskedDocs[0].markdown.includes(sampleInfo.token));
assert.ok(maskedDocs[0].markdown.includes('012345••••••••••••cdef'));
assert.ok(!maskedDocs[1].markdown.includes(sampleInfo.token));
assert.ok(maskedDocs[1].markdown.includes('012345••••••••••••cdef'));

// Fallback defaults when serviceInfo is empty
const fallbackDocs = buildServiceDocs({}, { maskToken: false });
assert.ok(fallbackDocs[0].markdown.includes('<TOKEN>'));
assert.ok(fallbackDocs[0].markdown.includes('get_person_recent_messages'));
assert.ok(fallbackDocs[1].markdown.includes('/api/v1/messages'));

for (const doc of fallbackDocs) {
  assert.ok(doc.markdown.includes('next_cursor'));
  assert.ok(doc.markdown.includes('`cursor`'));
}

// Both generated Markdown documents render cleanly via renderMarkdown
class Node {
  constructor(tag, text = '') { this.tag = tag; this.textContent = text; this.children = []; this.style = {}; this.attrs = {}; }
  append(...children) { this.children.push(...children); }
  setAttribute(k, v) { this.attrs[k] = v; }
}
global.document = { createElement: tag => new Node(tag), createTextNode: text => new Node('#text', text) };
for (const doc of realDocs) {
  const root = new Node('div');
  renderMarkdown(root, doc.markdown, () => {}, false);
  assert.ok(root.children.some(c => c.className === 'md-heading'), `${doc.id} should render headings`);
  assert.ok(root.children.some(c => c.tag === 'pre'), `${doc.id} should render code blocks`);
  assert.ok(root.children.some(c => c.className === 'md-table-wrap'), `${doc.id} should render parameter tables`);
}

console.log('Service docs checks passed');
