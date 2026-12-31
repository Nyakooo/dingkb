'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');

const css = fs.readFileSync('web/style.css', 'utf8');
const appCode = fs.readFileSync('web/app.js', 'utf8');

function hasContentSmoothScroll(stylesheet) {
  const m = /\.content\s*\{([^}]*)\}/.exec(stylesheet);
  return !!(m && /scroll-behavior\s*:\s*smooth/i.test(m[1]));
}

function createHarness() {
  const smoothOnContent = hasContentSmoothScroll(css);
  const listeners = new Map();
  let activeElement = null;
  let scrollCalls = [];

  class FakeClassList {
    constructor(node) { this.node = node; this.set = new Set(); }
    add(...names) { for (const n of names) if (n) this.set.add(n); }
    remove(...names) { for (const n of names) this.set.delete(n); }
    toggle(name, force) {
      const on = force === undefined ? !this.set.has(name) : !!force;
      if (on) this.set.add(name); else this.set.delete(name);
      return on;
    }
    contains(name) { return this.set.has(name); }
  }

  class FakeNode {
    constructor(tag, text = '') {
      this.tagName = tag ? tag.toUpperCase() : '#TEXT';
      this.nodeType = tag ? 1 : 3;
      this.children = [];
      this.parentElement = null;
      this.dataset = {};
      this.attrs = {};
      this.style = {};
      this.classList = new FakeClassList(this);
      this._text = text;
      this.hidden = false;
      this.value = '';
      this.listeners = new Map();
      this._scrollTop = 0;
      this.clientHeight = 600;
      this.clientWidth = 1000;
      this.offsetHeight = 60;
      this.offsetWidth = 200;
      this.open = false;
    }
    get className() { return [...this.classList.set].join(' '); }
    set className(v) {
      this.classList.set.clear();
      for (const p of String(v || '').split(/\s+/)) if (p) this.classList.set.add(p);
    }
    get isConnected() {
      let cur = this;
      while (cur) {
        if (cur === doc.body || cur === doc.documentElement) return true;
        cur = cur.parentElement;
      }
      return false;
    }
    get textContent() {
      if (this.nodeType === 3) return this._text;
      if (this.children.length === 0) return this._text;
      return this.children.map(c => c.textContent).join('');
    }
    set textContent(v) {
      this.children = [];
      this._text = String(v ?? '');
    }
    get scrollHeight() {
      if (this.id === 'content') {
        const msgCount = this.querySelectorAll('[data-key]').length;
        return Math.max(this.clientHeight, msgCount * 80);
      }
      if (this.id === 'conversations') {
        return Math.max(this.clientHeight, this.querySelectorAll('.conversation').length * 64);
      }
      return this.clientHeight;
    }
    get scrollTop() { return this._scrollTop; }
    set scrollTop(v) {
      const target = Math.max(0, Math.min(Number(v) || 0, Math.max(0, this.scrollHeight - this.clientHeight)));
      if (this.id === 'content' && smoothOnContent && Math.abs(target - this._scrollTop) > 1) {
        // 模拟浏览器在 scroll-behavior: smooth 下异步分步滚动，首帧仍在顶部附近触发 scroll 事件。
        const start = this._scrollTop;
        const firstStep = start + (target - start) * 0.02;
        this._scrollTop = firstStep;
        scrollCalls.push({ kind: 'smooth-step', from: start, to: target, at: firstStep });
        queueMicrotask(() => {
          this.dispatchEvent({ type: 'scroll', target: this });
        });
        return;
      }
      this._scrollTop = target;
      scrollCalls.push({ kind: 'instant', to: target });
    }
    scrollTo(opts) {
      const behavior = (opts && opts.behavior) || (this.id === 'content' && smoothOnContent ? 'smooth' : 'instant');
      const target = Math.max(0, Math.min(Number(opts && opts.top) || 0, Math.max(0, this.scrollHeight - this.clientHeight)));
      if (behavior === 'instant') {
        this._scrollTop = target;
        scrollCalls.push({ kind: 'instant', to: target });
      } else {
        this.scrollTop = target;
      }
    }
    setAttribute(k, v) { this.attrs[k] = String(v); if (k === 'id') this.id = String(v); }
    getAttribute(k) { return this.attrs[k] ?? null; }
    removeAttribute(k) { delete this.attrs[k]; }
    addEventListener(type, fn) {
      if (!this.listeners.has(type)) this.listeners.set(type, []);
      this.listeners.get(type).push(fn);
    }
    dispatchEvent(ev) {
      for (const fn of (this.listeners.get(ev.type) || [])) fn(ev);
    }
    click() { this.dispatchEvent({ type: 'click', target: this, preventDefault() {}, stopPropagation() {} }); }
    focus() { activeElement = this; }
    blur() { if (activeElement === this) activeElement = doc.body; }
    contains(other) {
      let cur = other;
      while (cur) {
        if (cur === this) return true;
        cur = cur.parentElement;
      }
      return false;
    }
    closest(sel) {
      let cur = this;
      while (cur && cur.nodeType === 1) {
        if (matchesSelector(cur, sel)) return cur;
        cur = cur.parentElement;
      }
      return null;
    }
    getBoundingClientRect() { return { top: 0, left: 0, bottom: 40, right: 200, width: 200, height: 40 }; }
    append(...nodes) {
      for (const n of nodes) {
        if (typeof n === 'string') {
          const t = new FakeNode(null, n);
          t.parentElement = this;
          this.children.push(t);
        } else if (n && n.isFragment) {
          for (const c of n.children) {
            c.parentElement = this;
            this.children.push(c);
          }
          n.children = [];
        } else if (n) {
          n.parentElement = this;
          this.children.push(n);
        }
      }
    }
    prepend(...nodes) {
      const incoming = [];
      for (const n of nodes) {
        if (n && n.isFragment) {
          for (const c of n.children) {
            c.parentElement = this;
            incoming.push(c);
          }
          n.children = [];
        } else if (n) {
          n.parentElement = this;
          incoming.push(n);
        }
      }
      this.children.unshift(...incoming);
    }
    replaceChildren(...nodes) {
      for (const c of this.children) c.parentElement = null;
      this.children = [];
      this._text = '';
      if (nodes.length) this.append(...nodes);
    }
    remove() {
      if (!this.parentElement) return;
      const idx = this.parentElement.children.indexOf(this);
      if (idx >= 0) this.parentElement.children.splice(idx, 1);
      this.parentElement = null;
    }
    replaceWith(...nodes) {
      if (!this.parentElement) return;
      const idx = this.parentElement.children.indexOf(this);
      if (idx < 0) return;
      const items = nodes.map(n => { n.parentElement = this.parentElement; return n; });
      this.parentElement.children.splice(idx, 1, ...items);
      this.parentElement = null;
    }
    querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
    querySelectorAll(sel) {
      const out = [];
      const walk = (node) => {
        for (const c of node.children) {
          if (c.nodeType === 1) {
            if (matchesSelector(c, sel)) out.push(c);
            walk(c);
          }
        }
      };
      walk(this);
      return out;
    }
  }

  function matchesSelector(node, sel) {
    for (const raw of sel.split(',')) {
      const s = raw.trim();
      if (!s) continue;
      if (s.startsWith('#')) {
        if (node.id === s.slice(1)) return true;
      } else if (s === '[data-key]') {
        if (node.dataset && node.dataset.key) return true;
      } else if (s.startsWith('[data-key="')) {
        const val = s.slice(11, -2);
        if (node.dataset && node.dataset.key === val) return true;
      } else if (s.startsWith('[data-conversation="')) {
        const m = /^\[data-conversation="([^"]+)"\]\s+\.conversation$/.exec(s);
        if (m && node.classList.contains('conversation') && node.parentElement && node.parentElement.dataset.conversation === m[1]) return true;
      } else if (s === 'dialog[open]') {
        if (node.tagName === 'DIALOG' && node.open) return true;
      } else if (s.startsWith('.')) {
        const parts = s.slice(1).split('.');
        if (parts.every(p => node.classList.contains(p))) return true;
      } else if (s.includes('.')) {
        const [tag, ...cls] = s.split('.');
        if (node.tagName === tag.toUpperCase() && cls.every(p => node.classList.contains(p))) return true;
      } else {
        if (node.tagName === s.toUpperCase()) return true;
      }
    }
    return false;
  }

  const byId = {};
  function makeEl(tag, id) {
    const n = new FakeNode(tag);
    if (id) { n.id = id; byId[id] = n; }
    return n;
  }

  const body = makeEl('body');
  const htmlEl = makeEl('html');
  htmlEl.append(body);
  activeElement = body;

  const conversationsEl = makeEl('div', 'conversations');
  const contentEl = makeEl('section', 'content');
  const searchEl = makeEl('input', 'search');
  const searchClearEl = makeEl('button', 'search-clear');
  const titleEl = makeEl('h2', 'title');
  const summaryEl = makeEl('span', 'summary');
  const countEl = makeEl('span', 'count');
  const chatSearchEl = makeEl('input', 'chat-search');
  const chatSearchClearEl = makeEl('button', 'chat-search-clear');
  const chatNavEl = makeEl('div', 'chat-search-nav');
  const chatCountEl = makeEl('span', 'chat-search-count');
  const chatPrevEl = makeEl('button', 'chat-search-prev');
  const chatNextEl = makeEl('button', 'chat-search-next');
  const adminEl = makeEl('section', 'admin');
  adminEl.hidden = true;
  const adminBtn = makeEl('button', 'admin-btn');

  body.append(
    conversationsEl, contentEl, searchEl, searchClearEl, titleEl, summaryEl, countEl,
    chatSearchEl, chatSearchClearEl, chatNavEl, chatCountEl, chatPrevEl, chatNextEl,
    adminEl, adminBtn
  );

  const doc = {
    body,
    documentElement: htmlEl,
    hidden: false,
    get activeElement() { return activeElement; },
    createElement(tag) { return new FakeNode(tag); },
    createTextNode(t) { return new FakeNode(null, t); },
    createDocumentFragment() {
      const f = new FakeNode('fragment');
      f.isFragment = true;
      return f;
    },
    createTreeWalker() { return { nextNode() { return false; } }; },
    getElementById(id) { return byId[id] || null; },
    querySelector(sel) {
      if (sel.startsWith('#')) return byId[sel.slice(1)] || null;
      return body.querySelector(sel);
    },
    querySelectorAll(sel) { return body.querySelectorAll(sel); },
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push(fn);
    },
  };

  let allMessages = [];
  const baseTs = Date.UTC(2026, 8, 18, 9, 0, 0);
  for (let i = 1; i <= 120; i++) {
    allMessages.push({
      key: 'm-' + String(i).padStart(4, '0'),
      conversation_id: 'conv-1',
      sender: i % 2 ? '张三' : '李四',
      sender_id: i % 2 ? 'u1' : 'u2',
      timestamp: baseTs + i * 60000,
      body: '测试消息内容 #' + i,
      content_type: 1,
      assets: [],
      reactions: [],
    });
  }

  let syncMark = '2026-09-18T10:00:00+08:00';
  const messageRequests = [];
  let pollFn = null;

  async function fakeFetch(url) {
    const u = new URL(url, 'http://127.0.0.1');
    if (u.pathname === '/api/conversations') {
      const latest = allMessages[allMessages.length - 1];
      return {
        ok: true,
        async json() {
          return [{
            id: 'conv-1',
            name: '测试研发群',
            kind: '群聊',
            latest: new Date(latest.timestamp).toISOString(),
            count: allMessages.length,
            preview: latest.sender + ': ' + latest.body,
          }];
        },
      };
    }
    if (u.pathname === '/api/messages') {
      const limit = Number(u.searchParams.get('limit')) || 50;
      const before = u.searchParams.get('before') || '';
      const around = u.searchParams.get('around') || '';
      messageRequests.push({ before, around, limit });
      const desc = [...allMessages].reverse();
      let slice = [];
      let next = '';
      if (around) {
        const idx = desc.findIndex(m => m.key === around);
        const start = Math.max(0, idx - Math.floor((limit - 1) / 2));
        slice = desc.slice(start, start + limit);
        if (start + limit < desc.length) next = slice[slice.length - 1].key;
      } else if (before) {
        const idx = desc.findIndex(m => m.key === before);
        const start = idx >= 0 ? idx + 1 : desc.length;
        slice = desc.slice(start, start + limit);
        if (start + limit < desc.length) next = slice[slice.length - 1].key;
      } else {
        slice = desc.slice(0, limit);
        if (limit < desc.length) next = slice[slice.length - 1].key;
      }
      return {
        ok: true,
        async json() { return { messages: slice, next, self_uid: 'u1' }; },
      };
    }
    if (u.pathname === '/api/admin') {
      return {
        ok: true,
        async json() { return { status: { last_success: syncMark } }; },
      };
    }
    throw new Error('unexpected fetch: ' + url);
  }

  const sandbox = {
    document: doc,
    window: { addEventListener() {} },
    localStorage: { getItem() { return null; }, setItem() {} },
    CSS: { escape: s => String(s) },
    URL: { createObjectURL: () => 'blob:fake', revokeObjectURL() {} },
    URLSearchParams,
    IntersectionObserver: class { observe() {} unobserve() {} },
    ResizeObserver: class { observe() {} },
    MutationObserver: class { observe() {} },
    NodeFilter: { SHOW_TEXT: 4, FILTER_ACCEPT: 1, FILTER_REJECT: 2 },
    Event: class { constructor(t) { this.type = t; } },
    fetch: fakeFetch,
    renderMarkdown(target, text) { target.textContent = text; },
    requestAnimationFrame(fn) { queueMicrotask(fn); },
    setTimeout,
    clearTimeout,
    setInterval(fn) { pollFn = fn; return 1; },
    clearInterval() {},
    Date,
    Math,
    JSON,
    Set,
    Map,
    Array,
    Number,
    String,
    Boolean,
    Error,
    Object,
    Promise,
  };

  vm.runInNewContext(appCode, sandbox);

  async function flush() {
    for (let i = 0; i < 12; i++) await new Promise(r => setImmediate(r));
  }

  return {
    doc,
    contentEl,
    conversationsEl,
    summaryEl,
    messageRequests,
    scrollCalls,
    flush,
    async triggerSyncWithNewMessages(count) {
      for (let k = 1; k <= count; k++) {
        const nextNum = allMessages.length + 1;
        allMessages.push({
          key: 'm-' + String(nextNum).padStart(4, '0'),
          conversation_id: 'conv-1',
          sender: '李四',
          sender_id: 'u2',
          timestamp: baseTs + nextNum * 60000,
          body: '同步新增消息 #' + nextNum,
          content_type: 1,
          assets: [],
          reactions: [],
        });
      }
      syncMark = new Date(Date.now() + 60000 * allMessages.length).toISOString();
      await pollFn();
      await flush();
    },
    async initPollBaseline() {
      await pollFn();
      await flush();
    },
  };
}

(async () => {
  const h = createHarness();
  await h.flush();
  await h.initPollBaseline();

  // 场景 1：点击打开一个会话，应只加载 1 页（50 条），并瞬间定位到最底部，不误触发第二页加载。
  const convBtn = h.conversationsEl.querySelector('.conversation');
  assert.ok(convBtn, '应渲染会话按钮');
  convBtn.click();
  await h.flush();

  const initialRequests = h.messageRequests.length;
  const loadedAfterOpen = h.contentEl.querySelectorAll('[data-key]').length;
  const maxScroll = h.contentEl.scrollHeight - h.contentEl.clientHeight;
  assert.equal(initialRequests, 1, `打开会话只应请求 1 页消息，实际请求了 ${initialRequests} 次`);
  assert.equal(loadedAfterOpen, 50, `打开会话只应加载 50 条消息，实际加载了 ${loadedAfterOpen} 条`);
  assert.equal(h.contentEl.scrollTop, maxScroll, `打开会话应停在底部 ${maxScroll}，实际在 ${h.contentEl.scrollTop}`);

  // 场景 2：用户往上翻到历史位置阅读，同时焦点停留在左侧会话列表，此时后台同步成功并新增 2 条消息。
  const readingScrollTop = 900;
  h.contentEl.scrollTop = readingScrollTop;
  h.conversationsEl.scrollTop = 0;
  const existingNode = h.contentEl.querySelector('[data-key="m-0090"]');
  assert.ok(existingNode, '应存在正在阅读的历史消息节点');
  const activeBtnBefore = h.conversationsEl.querySelector('.conversation');
  activeBtnBefore.focus();

  await h.triggerSyncWithNewMessages(2);

  assert.equal(h.contentEl.querySelector('[data-key="m-0090"]'), existingNode, '同步成功后不应清空重建当前视窗节点');
  assert.equal(h.contentEl.scrollTop, readingScrollTop, `用户正在查看历史位置时，同步后 scrollTop 应保持 ${readingScrollTop}，实际变为 ${h.contentEl.scrollTop}`);
  assert.equal(h.contentEl.querySelectorAll('[data-key]').length, 52, '同步新增的 2 条消息应静默增量追加到底部');
  assert.ok(h.doc.activeElement && h.doc.activeElement.classList.contains('conversation'), '同步后左侧列表焦点不应丢失');

  // 场景 3：用户滚回最新底部，再次同步新增 1 条消息，应增量追加并贴底。
  h.contentEl.scrollTop = h.contentEl.scrollHeight - h.contentEl.clientHeight;
  const nodeBeforeBottomSync = h.contentEl.querySelector('[data-key="m-0122"]');
  await h.triggerSyncWithNewMessages(1);
  assert.equal(h.contentEl.querySelector('[data-key="m-0122"]'), nodeBeforeBottomSync, '底部同步时也不应销毁已有消息节点');
  assert.equal(h.contentEl.querySelectorAll('[data-key]').length, 53, '应追加第 123 条消息');
  assert.equal(h.contentEl.scrollTop, h.contentEl.scrollHeight - h.contentEl.clientHeight, '用户在底部时同步新消息应保持贴底');

  // 场景 4：用户处于弹窗打开状态（例如合并转发/全局搜索弹窗），同步新消息不应强行滚走或清空底层视窗。
  const fakeDialog = h.doc.createElement('dialog');
  fakeDialog.open = true;
  h.doc.body.append(fakeDialog);
  const topBeforeModalSync = h.contentEl.scrollTop;
  await h.triggerSyncWithNewMessages(1);
  assert.equal(h.contentEl.querySelectorAll('[data-key]').length, 54, '弹窗打开时新消息仍应静默追加');
  assert.equal(h.contentEl.scrollTop, topBeforeModalSync, '弹窗打开时不应主动滚动底层视窗');
  fakeDialog.remove();

  // 场景 5：用户处于遥远的历史窗口（最新 50 条不含当前末尾 key），同步新消息时应完全保留当前历史视窗。
  const lastNode = h.contentEl.querySelectorAll('[data-key]').at(-1);
  lastNode.dataset.key = 'm-0010';
  const countBeforeHistorySync = h.contentEl.querySelectorAll('[data-key]').length;
  const topBeforeHistorySync = h.contentEl.scrollTop;
  await h.triggerSyncWithNewMessages(2);
  assert.equal(h.contentEl.querySelectorAll('[data-key]').length, countBeforeHistorySync, '停留在遥远历史窗口时不应错位追加最新消息');
  assert.equal(h.contentEl.scrollTop, topBeforeHistorySync, '停留在遥远历史窗口时视窗位置应完全保持不变');

  console.log('App scroll & sync checks passed');
})().catch(err => {
  console.error(err);
  process.exit(1);
});
