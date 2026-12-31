'use strict';
const $=s=>document.querySelector(s),list=$('#conversations'),content=$('#content'),search=$('#search'),title=$('#title'),summary=$('#summary'),count=$('#count'),chatSearchEl=$('#chat-search'),chatNavEl=$('#chat-search-nav'),chatCountEl=$('#chat-search-count'),chatPrevEl=$('#chat-search-prev'),chatNextEl=$('#chat-search-next');
let conversations=[],matches=[],category='all',selected=null,selectedKind='',nextCursor='',loading=false,urls=[],searchID=0,openID=0,visibleCount=0,chatQuery='',chatMatches=[],chatIndex=-1,chatSeq=0,selfUID='';
async function api(path){const r=await fetch(path);if(!r.ok)throw new Error('读取失败，请确认本地数据库可访问');return r}
function el(tag,cls,text){const n=document.createElement(tag);if(cls)n.className=cls;if(text!==undefined)n.textContent=text;return n}
function clean(){for(const u of urls)URL.revokeObjectURL(u);urls=[];content.replaceChildren();visibleCount=0}
function showEmpty(text){clean();const d=el('div','empty');d.append(el('h2','',text));content.append(d)}
const pinPreferenceKey = 'dingkb-sidebar-pins';
const pinnedConversations = new Set();
let pinsCollapsed = false;
try {
  const saved = JSON.parse(localStorage.getItem(pinPreferenceKey));
  if (Array.isArray(saved?.ids)) {
    for (const id of saved.ids) if (typeof id === 'string') pinnedConversations.add(id);
  }
  pinsCollapsed = saved?.collapsed === true;
} catch {}

function savePins() {
  try {
    localStorage.setItem(pinPreferenceKey, JSON.stringify({
      ids: [...pinnedConversations], collapsed: pinsCollapsed
    }));
  } catch {}
}

const conversationMenu = el('div', 'conversation-menu');
const conversationMenuAction = el('button', 'conversation-menu-action');
conversationMenu.hidden = true;
conversationMenu.setAttribute('role', 'menu');
conversationMenu.setAttribute('aria-label', '会话操作');
conversationMenuAction.type = 'button';
conversationMenuAction.setAttribute('role', 'menuitem');
conversationMenu.append(conversationMenuAction);
document.body.append(conversationMenu);
let menuConversation, menuAnchor;

function closeConversationMenu(restoreFocus = false) {
  if (conversationMenu.hidden) return;
  conversationMenu.hidden = true;
  menuAnchor?.setAttribute('aria-expanded', 'false');
  if (restoreFocus) menuAnchor?.focus({preventScroll: true});
  menuAnchor = menuConversation = null;
}

function openConversationMenu(conversation, anchor, x, y) {
  closeConversationMenu();
  menuConversation = conversation;
  menuAnchor = anchor;
  anchor.setAttribute('aria-expanded', 'true');
  conversationMenuAction.textContent = pinnedConversations.has(conversation.id) ? '取消置顶' : '置顶';
  conversationMenu.hidden = false;
  const viewport = document.documentElement;
  const padding = 6;
  conversationMenu.style.left = Math.max(padding, Math.min(x, viewport.clientWidth - conversationMenu.offsetWidth - padding)) + 'px';
  conversationMenu.style.top = Math.max(padding, Math.min(y, viewport.clientHeight - conversationMenu.offsetHeight - padding)) + 'px';
  conversationMenuAction.focus({preventScroll: true});
}

conversationMenuAction.addEventListener('click', () => {
  if (!menuConversation) return;
  const {id} = menuConversation;
  closeConversationMenu();
  if (pinnedConversations.has(id)) pinnedConversations.delete(id);
  else {
    pinnedConversations.add(id);
    pinsCollapsed = false;
  }
  savePins();
  renderList(matches);
  list.querySelector('[data-conversation="' + CSS.escape(id) + '"] .conversation')?.focus();
});
conversationMenu.addEventListener('keydown', event => {
  if (event.key === 'Escape' || event.key === 'Tab') {
    if (event.key === 'Escape') event.preventDefault();
    closeConversationMenu(true);
  }
  event.stopPropagation();
});
document.addEventListener('pointerdown', event => {
  if (!conversationMenu.contains(event.target)) closeConversationMenu();
});
list.addEventListener('scroll', () => closeConversationMenu());
window.addEventListener('resize', () => closeConversationMenu());

function conversationRow(c) {
  const row = el('div', 'conversation-row');
  const button = el('button', 'conversation' + (selected === c.id ? ' active' : ''));
  button.type = 'button';
  button.setAttribute('aria-haspopup', 'menu');
  button.setAttribute('aria-expanded', 'false');
  const avatar = avatarEl(avatarText(c.name, c.kind === '群聊'), c.avatar_id, 'sender-color-' + senderColor(c.name));
  const body = el('div', 'conv-body');
  const top = el('div', 'conv-top');
  top.append(el('span', 'conv-name', c.name), el('span', 'conv-date', convTime(c.latest)));
  body.append(top, el('div', 'conv-meta', (c.kind === '群聊' ? '群聊' : '单聊') + ' · ' + c.count + ' 条消息'));
  if (c.preview) body.append(el('div', 'conv-preview', c.preview));
  button.append(avatar, body);
  button.addEventListener('click', () => {
    if (c.id !== selected) open(c);
  });
  button.addEventListener('contextmenu', event => {
    event.preventDefault();
    openConversationMenu(c, button, event.clientX, event.clientY);
  });
  button.addEventListener('keydown', event => {
    if (event.key !== 'ContextMenu' && !(event.shiftKey && event.key === 'F10')) return;
    event.preventDefault();
    const {left, bottom} = button.getBoundingClientRect();
    openConversationMenu(c, button, left, bottom);
  });
  row.dataset.conversation = c.id;
  row.append(button);
  return row;
}

function renderList(items, {preserveState = false} = {}) {
  if (preserveState && !conversationMenu.hidden) {
    matches = items;
    return;
  }
  const prevScrollTop = preserveState ? list.scrollTop : 0;
  let focusedConvId = '';
  let focusedPinnedToggle = false;
  if (preserveState && list.contains(document.activeElement)) {
    const activeEl = document.activeElement;
    const convRow = activeEl?.closest?.('[data-conversation]');
    if (convRow) focusedConvId = convRow.dataset.conversation || '';
    else if (activeEl?.classList?.contains('pinned-toggle')) focusedPinnedToggle = true;
  }
  closeConversationMenu();
  matches = items;
  const visible = items.filter(c => category === 'all' || c.kind === category);
  list.replaceChildren();
  count.textContent = visible.length + ' 个';
  if (!visible.length) {
    list.append(el('div', 'hint', search.value.trim() ? '没有找到匹配的会话' : '这个分类暂无会话'));
    return;
  }
  const pinned = visible.filter(c => pinnedConversations.has(c.id));
  const recent = visible.filter(c => !pinnedConversations.has(c.id));
  if (pinned.length) {
    const toggle = el('button', 'pinned-toggle');
    const rows = el('div', 'pinned-conversations');
    const label = el('span');
    const chevron = el('span', 'pinned-chevron');
    chevron.setAttribute('aria-hidden', 'true');
    rows.id = 'pinned-conversations';
    toggle.type = 'button';
    toggle.setAttribute('aria-controls', rows.id);
    toggle.append(label, chevron);
    const searching = Boolean(search.value.trim());
    let collapsed = pinsCollapsed && !searching;
    const update = () => {
      toggle.setAttribute('aria-expanded', String(!collapsed));
      toggle.setAttribute('aria-label', (collapsed ? '展开' : '折叠') + '置顶会话');
      rows.hidden = collapsed;
      label.textContent = '置顶会话 · ' + pinned.length;
    };
    update();
    toggle.addEventListener('click', () => {
      collapsed = !collapsed;
      if (!searching) {
        pinsCollapsed = collapsed;
        savePins();
      }
      update();
    });
    for (const c of pinned) rows.append(conversationRow(c));
    list.append(toggle, rows);
    if (recent.length) list.append(el('div', 'recent-conversations-label', '最近会话'));
  }
  for (const c of recent) list.append(conversationRow(c));
  if (preserveState) {
    list.scrollTop = prevScrollTop;
    if (focusedConvId) {
      list.querySelector('[data-conversation="' + CSS.escape(focusedConvId) + '"] .conversation')?.focus({preventScroll: true});
    } else if (focusedPinnedToggle) {
      list.querySelector('.pinned-toggle')?.focus({preventScroll: true});
    }
  }
}
function senderColor(name){let hash=2166136261;for(const ch of name.normalize('NFC')){hash^=ch.codePointAt(0);hash=Math.imul(hash,16777619)}return (hash>>>0)%16}
function avatarText(name,group){let s=(name||'').normalize('NFC');if(!group)s=s.replace(/[（(][^）)]*[）)]/g,'');s=s.replace(/^[\s\p{P}\p{S}]+/u,'').replace(/[\s\p{P}\p{S}]+$/u,'');const chars=Array.from(s);if(!chars.length)return '聊';if(/[\u3400-\u9fff]/.test(chars[0])&&chars.length>1)return (group?chars.slice(0,2):chars.slice(-2)).join('');return chars.slice(0,2).join('').toUpperCase()}
const observer=new IntersectionObserver(entries=>{for(const entry of entries){if(!entry.isIntersecting)continue;observer.unobserve(entry.target);const id=entry.target.dataset.asset;if(id)loadAsset(id,true,entry.target)}},{root:content,rootMargin:'250px'});
let lightbox=null,lightboxImg=null,lightboxHint=null,lightboxObj='',lightboxSeq=0;
function closeLightbox(){if(!lightbox)return;lightboxSeq++;lightbox.hidden=true;lightbox.classList.remove('loading');lightboxImg.removeAttribute('src');if(lightboxObj){URL.revokeObjectURL(lightboxObj);lightboxObj=''}}
function showLightbox() {
  if (!lightbox) {
    lightbox = el('div', 'lightbox');
    const stage = el('div', 'lightbox-inner');
    const tools = el('div', 'image-tools');
    const img = lightboxImg = el('img');
    img.alt = '图片预览';
    img.draggable = false;
    img.setAttribute('draggable', 'false');
    img.title = '滚轮缩放，拖动平移，双击切换原图与适应窗口';
    lightboxHint = el('div', 'lightbox-hint', '图片加载中…');
    let scale = 1, angle = 0, x = 0, y = 0, drag = null, fitted = true, suppressCloseUntil = 0;
    function control(text, label, action) {
      const button = el('button', '', text);
      button.type = 'button';
      button.title = label;
      button.setAttribute('aria-label', label);
      button.addEventListener('click', action);
      tools.append(button);
      return button;
    }
    const limit = (n, max) => Math.max(-max, Math.min(n, max));
    function draw() {
      if (!img.naturalWidth || lightbox.hidden) return;
      const sideways = angle % 180 !== 0;
      const w = sideways ? img.naturalHeight : img.naturalWidth;
      const h = sideways ? img.naturalWidth : img.naturalHeight;
      const width = stage.clientWidth, height = stage.clientHeight;
      if (fitted) scale = Math.min(1, width / w, height / h);
      x = limit(x, Math.max(0, (w * scale - width) / 2));
      y = limit(y, Math.max(0, (h * scale - height) / 2));
      img.style.transform = 'translate(' + x + 'px,' + y + 'px) rotate(' + angle + 'deg) scale(' + scale + ')';
      img.style.cursor = x || y || w * scale > width || h * scale > height ? 'grab' : 'zoom-in';
      percent.textContent = Math.round(scale * 100) + '%';
    }
    function zoom(next, event) {
      if (!img.naturalWidth) return;
      const rect = stage.getBoundingClientRect();
      const px = event ? event.clientX - rect.left - rect.width / 2 : 0;
      const py = event ? event.clientY - rect.top - rect.height / 2 : 0;
      next = Math.min(16, Math.max(Math.min(scale, 0.05), next));
      x = px + (x - px) * next / scale;
      y = py + (y - py) * next / scale;
      scale = next;
      fitted = false;
      draw();
    }
    function fit() {
      fitted = true;
      x = y = 0;
      draw();
    }
    function reset() {
      angle = 0;
      drag = null;
      fit();
    }
    function rotate(turn) {
      angle = (angle + turn) % 360;
      [x,y] = turn > 0 ? [-y,x] : [y,-x];
      draw();
    }
    control('−', '缩小 (-)', () => zoom(scale / 1.25));
    const percent = control('100%', '原始大小 (1)', () => zoom(1));
    control('+', '放大 (+)', () => zoom(scale * 1.25));
    control('↶', '向左旋转 90° (Shift+R)', () => rotate(-90));
    control('↷', '向右旋转 90° (R)', () => rotate(90));
    control('复位', '复位并适应窗口 (0)', reset);
    const close = control('×', '关闭预览 (Esc)', closeLightbox);
    close.className = 'lightbox-close';
    stage.append(img, lightboxHint);
    lightbox.append(stage, tools, close);
    document.body.append(lightbox);
    img.addEventListener('load', reset);
    new ResizeObserver(draw).observe(stage);
    stage.addEventListener('wheel', e => {
      e.preventDefault();
      if (e.deltaY) zoom(scale * (e.deltaY < 0 ? 1.15 : 1 / 1.15), e);
    }, {passive:false});
    img.addEventListener('dragstart', e => e.preventDefault());
    img.addEventListener('dblclick', e => fitted ? zoom(scale === 1 ? 2 : 1, e) : fit());
    img.addEventListener('pointerdown', e => {
      if (e.button !== 0 || !e.isPrimary) return;
      e.preventDefault();
      drag = { id: e.pointerId, left: e.clientX - x, top: e.clientY - y, startX: e.clientX, startY: e.clientY, moved: false };
      try { img.setPointerCapture(e.pointerId); } catch {}
    });
    window.addEventListener('pointermove', e => {
      if (!drag || drag.id !== e.pointerId) return;
      e.preventDefault();
      if (!drag.moved && (Math.abs(e.clientX - drag.startX) > 3 || Math.abs(e.clientY - drag.startY) > 3)) {
        drag.moved = true;
      }
      x = e.clientX - drag.left;
      y = e.clientY - drag.top;
      draw();
    });
    const endDrag = e => {
      if (!drag || (e && drag.id !== e.pointerId)) return;
      const wasMoved = drag.moved;
      const pid = drag.id;
      drag = null;
      try { if (img.hasPointerCapture && img.hasPointerCapture(pid)) img.releasePointerCapture(pid); } catch {}
      if (wasMoved) suppressCloseUntil = Date.now() + 180;
    };
    window.addEventListener('pointerup', endDrag);
    window.addEventListener('pointercancel', endDrag);
    img.addEventListener('lostpointercapture', () => { drag = null; });
    lightbox.addEventListener('click', e => {
      if (Date.now() < suppressCloseUntil) return;
      if (e.target === stage || e.target === lightbox) closeLightbox();
    });
    document.addEventListener('keydown', e => {
      if (lightbox.hidden || e.ctrlKey || e.metaKey || e.altKey) return;
      e.stopPropagation();
      switch (e.key.toLowerCase()) {
        case 'escape': closeLightbox(); break;
        case '+': case '=': zoom(scale * 1.25); break;
        case '-': zoom(scale / 1.25); break;
        case 'r': rotate(e.shiftKey ? -90 : 90); break;
        case '0': reset(); break;
        case '1': zoom(1); break;
        default: return;
      }
      e.preventDefault();
    }, true);
  }
  lightbox.hidden = false;
  lightbox.querySelector('.lightbox-close').focus({preventScroll:true});
}
function openLightbox(src){lightboxSeq++;showLightbox();lightbox.classList.remove('loading');lightboxImg.src=src}
async function openAssetLightbox(id,name){const seq=++lightboxSeq;showLightbox();lightbox.classList.add('loading');lightboxImg.removeAttribute('src');lightboxImg.alt=name||'图片';lightboxHint.textContent='图片加载中…';try{const r=await api('/api/asset?id='+encodeURIComponent(id)+'&full=1');const u=URL.createObjectURL(await r.blob());if(lightbox.hidden||seq!==lightboxSeq){URL.revokeObjectURL(u);return}if(lightboxObj)URL.revokeObjectURL(lightboxObj);lightboxObj=u;lightboxImg.src=u;lightbox.classList.remove('loading')}catch{lightboxHint.textContent='图片加载失败'}}
function isNearBottom(){return content.scrollHeight-content.scrollTop-content.clientHeight<=80}
function hasOpenOverlay(){return Boolean((lightbox&&!lightbox.hidden)||document.querySelector('dialog[open]'))}
async function loadAsset(id,image,target,thumbnail=image){try{const r=await api('/api/asset?id='+encodeURIComponent(id)+(thumbnail?'&thumb=1':''));const blob=await r.blob();if(!target.isConnected)return;const wasAtBottom=image&&isNearBottom();const u=URL.createObjectURL(blob);urls.push(u);target.replaceChildren();if(image){const img=el('img');img.alt='聊天图片，点击放大预览';img.src=u;img.tabIndex=0;img.title='点击放大预览';if(wasAtBottom){img.addEventListener('load',()=>{if(img.isConnected&&!hasOpenOverlay()&&content.scrollHeight-content.scrollTop-content.clientHeight<=320)content.scrollTo({top:content.scrollHeight,behavior:'instant'})},{once:true})}img.addEventListener('click',()=>openAssetLightbox(id,target.dataset.name));img.addEventListener('keydown',e=>{if(e.key==='Enter'||e.key===' '){e.preventDefault();openAssetLightbox(id,target.dataset.name)}});target.append(img)}else{const a=el('a','asset',target.dataset.name||'下载附件');a.href=u;a.download=target.dataset.name||'附件';target.append(a);a.click()}}catch{target.textContent='附件暂不可用'}}
function assetNode(a){const holder=el('span',a.image?'image-placeholder':'asset');holder.dataset.name=a.name;if(!a.available){holder.textContent='附件未缓存：'+a.name;return holder}if(a.image){holder.textContent='图片加载中…';holder.dataset.asset=a.id;observer.observe(holder)}else{const button=el('button','asset-link',a.name);button.type='button';button.addEventListener('click',()=>loadAsset(a.id,false,holder));holder.append(button)}return holder}
const reactionIcons={OK:'👌',THUMBSUP:'👍',THUMBS_UP:'👍',THUMB:'👍','+1':'👍',PLUS1:'👍',HEART:'❤️',LOVE:'❤️',LAUGH:'😂',SMILE:'😄',CRY:'😭',ANGRY:'😠',SURPRISE:'😮',FLOWER:'🌸',FIRE:'🔥',ROCKET:'🚀',COFFEE:'☕',CLAP:'👏',PRAY:'🙏',MUSCLE:'💪',PARTY:'🎉',CHECK:'✅',DONE:'✅',666:'🎉',100:'💯',傻笑:'😅',尴尬:'😅',擦汗:'😅',微笑:'🙂',开心:'😄',大笑:'😆',笑哭:'😂',破涕为笑:'😂',捂脸:'🤦',偷笑:'🤭',憨笑:'😁',坏笑:'😏',奸笑:'😏',得意:'😎',酷:'😎',害羞:'😊',脸红:'😳',汗:'😓',流汗:'😓',冷汗:'😰',无语:'😑',翻白眼:'🙄',白眼:'🙄',疑问:'❓',疑惑:'🤔',思考:'🤔',发呆:'😶',呆:'😶',惊讶:'😮',吃惊:'😲',惊恐:'😱',震惊:'😱',晕:'😵',石化:'🗿',裂开:'🤯',吐血:'🤮',呕吐:'🤮',叹气:'😮‍💨',委屈:'🥺',可怜:'🥺',难过:'😢',流泪:'😢',大哭:'😭',哭:'😭',生气:'😠',发怒:'😡',怒:'😡',抓狂:'😫',崩溃:'😫',困:'😴',睡觉:'😴',打哈欠:'🥱',闭嘴:'🤐',嘘:'🤫',调皮:'😜',吐舌:'😛',色:'😍',花痴:'😍',爱了:'😍',亲亲:'😘',飞吻:'😘',鬼脸:'🤪',狗头:'🐶',汪:'🐶',吃瓜:'🍉',摸鱼:'🐟',加油:'💪',努力:'💪',赞:'👍',点赞:'👍',棒:'👍',强:'👍',牛:'👍',真棒:'👍',太棒了:'👍',弱:'👎',踩:'👎',收到:'👌',好的:'👌',没问题:'👌',鼓掌:'👏',拍手:'👏',握手:'🤝',抱拳:'🙏',拜托:'🙏',谢谢:'🙏',感谢:'🙏',合十:'🙏',比心:'🫶',爱心:'❤️',红心:'❤️',心:'❤️',心碎:'💔',拥抱:'🤗',抱抱:'🤗',胜利:'✌️',耶:'✌️',拳头:'✊',挥手:'👋',再见:'👋',玫瑰:'🌹',花:'🌸',鲜花:'💐',凋谢:'🥀',干杯:'🍻',啤酒:'🍺',咖啡:'☕',茶:'🍵',蛋糕:'🎂',礼物:'🎁',庆祝:'🎉',礼花:'🎉',撒花:'🎉',烟花:'🎆',鞭炮:'🧨',红包:'🧧',发财:'💰',火:'🔥',火焰:'🔥',火箭:'🚀',闪电:'⚡',星星:'⭐',月亮:'🌙',太阳:'☀️',彩虹:'🌈',打call:'📣',满分:'💯',已完成:'✅',完成:'✅',对:'✅',错:'❌'};
function reactionIcon(name){const k=String(name||'').trim().replace(/^\[|\]$/g,'');return reactionIcons[k]||reactionIcons[k.toUpperCase()]||''}
function reactionsNode(items){if(!items||!items.length)return null;const wrap=el('div','reactions');for(const r of items){const chip=el('span','reaction'),icon=reactionIcon(r.name),users=(r.users||[]).filter(Boolean);chip.append(el('span','reaction-icon',icon||r.name));if(users.length){chip.append(el('span','reaction-users',users.slice(0,3).join('、')+(users.length>3?' 等'+users.length+'人':'')));chip.title=(icon?r.name+' · ':'')+users.join('、')}else{if(r.count>1)chip.append(el('span','reaction-count','×'+r.count));chip.title=r.name}wrap.append(chip)}return wrap}
function avatarEl(text,id,cls,zoom){const av=el('div','avatar'+(cls?' '+cls:''),text);if(id){const img=el('img','avatar-img');img.alt='';img.loading='lazy';img.src='/api/avatar?id='+encodeURIComponent(id);img.addEventListener('error',()=>img.remove());if(zoom){av.classList.add('zoomable');img.title='点击预览头像';img.addEventListener('click',()=>openLightbox(img.src))}av.append(img)}return av}
function avatarNode(m){return avatarEl(avatarText(m.sender,false),m.sender_id,null,true)}
function calendarCardParts(message) {
  if (message.content_type !== 2950 || message.sender !== '日历助手') return null;
  const separator = message.body.indexOf('\n\n');
  if (separator < 0) return null;
  const title = message.body.slice(0, separator).trim();
  const detail = message.body.slice(separator + 2).trim();
  return title && detail ? {title, detail} : null;
}
function scheduleCardNode(message) {
  const lines = String(message.body || '').split('\n');
  if (lines.length < 2 || !lines[0].startsWith('日程：') || !lines[1].startsWith('时间：')) return null;
  const title = lines[0].slice(3).trim();
  if (!title) return null;
  const rows = [];
  let note = '';
  for (let i = 1; i < lines.length; i++) {
    if (lines[i].startsWith('备注：')) {
      note = [lines[i].slice(3), ...lines.slice(i + 1)].join('\n').trim();
      break;
    }
    const m = /^(时间|地点|组织人|视频会议|重复|提醒)：(.*)$/.exec(lines[i]);
    if (m && m[2].trim()) rows.push([m[1], m[2].trim()]);
  }
  if (!rows.length) return null;
  const card = el('div', 'schedule-card');
  const header = el('div', 'schedule-header', '日程');
  const body = el('div', 'schedule-body');
  body.append(el('strong', 'schedule-title', title));
  const dl = el('dl', 'schedule-meta');
  for (const [label, value] of rows) {
    dl.append(el('dt', '', label));
    const dd = el('dd');
    if (label === '视频会议') {
      const linkMatch = /^(.*?)\s*\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)$/.exec(value);
      if (linkMatch) {
        if (linkMatch[1].trim()) dd.append(document.createTextNode(linkMatch[1].trim() + ' '));
        const a = el('a', '', linkMatch[2]);
        a.href = linkMatch[3];
        a.target = '_blank';
        a.rel = 'noopener noreferrer';
        dd.append(a);
      } else {
        dd.textContent = value;
      }
    } else {
      dd.textContent = value;
    }
    dl.append(dd);
  }
  body.append(dl);
  if (note) {
    const noteEl = el('div', 'schedule-note');
    noteEl.append(el('span', 'schedule-note-label', '备注'), document.createTextNode(note));
    body.append(noteEl);
  }
  card.append(header, body);
  return card;
}
function attendanceResultNode(message) {
  if (message.content_type !== 2950 || message.sender !== '考勤打卡') return null;
  const parts = message.body.split('\n\n');
  if (parts.length < 3 || parts[0].trim() !== '打卡结果') return null;
  const title = parts[1].trim().replace(/^\*\*([\s\S]+)\*\*$/, '$1');
  const rows = parts[2].split('\n').map(line => {
    const split = line.indexOf('：');
    return split > 0 ? [line.slice(0, split), line.slice(split + 1)] : null;
  });
  if (!title || rows.some(row => !row)) return null;
  const card = el('div', 'attendance-result');
  card.append(el('div', 'attendance-caption', '打卡结果'));
  const heading = el('strong', 'attendance-heading' + (title.includes('迟到') ? ' attendance-late' : ''));
  if (title.includes('迟到')) {
    const icon = el('span', 'attendance-late-icon', '!');
    icon.setAttribute('aria-hidden', 'true');
    heading.append(icon);
  }
  heading.append(document.createTextNode(title));
  card.append(heading);
  const details = el('dl', 'attendance-details');
  for (const [label, value] of rows) details.append(el('dt', '', label), el('dd', '', value));
  card.append(details);
  if (parts.length > 3) card.append(el('div', 'attendance-date', parts.slice(3).join('\n\n')));
  return card;
}
function meetingCardNode(message) {
  if (message.content_type !== 2950 || message.sender !== 'AI听记助手') return null;
  const parts = message.body.split('\n\n');
  if (parts.length < 3 || parts[0].trim() !== 'AI听记') return null;
  const card = el('div', 'meeting-card');
  card.append(el('div', 'meeting-caption', 'AI听记'));
  const title = parts[1].trim().replace(/^\*\*([\s\S]+)\*\*$/, '$1');
  card.append(el('strong', 'meeting-title', title));
  let index = 2;
  if (/^\d{4}\/\d{2}\/\d{2}/.test(parts[index] || '')) card.append(el('div', 'meeting-meta', parts[index++]));
  if ((parts[index] || '').startsWith('所有者：')) card.append(el('div', 'meeting-meta', parts[index++]));
  const summary = parts.slice(index).join('\n\n');
  const paragraphs = summary.split(/\{origin:\s*\d+(?:\.\d+)?(?:\s*,\s*\d+(?:\.\d+)?)*\s*\}/);
  const content = el('div', 'meeting-summary collapsed');
  for (const paragraph of paragraphs) {
    if (paragraph.trim()) content.append(el('p', '', paragraph.trim()));
  }
  const toggle = el('button', 'meeting-summary-toggle', '展开');
  toggle.type = 'button';
  toggle.setAttribute('aria-expanded', 'false');
  toggle.addEventListener('click', () => {
    const expanded = toggle.getAttribute('aria-expanded') === 'true';
    content.classList.toggle('collapsed', expanded);
    toggle.setAttribute('aria-expanded', String(!expanded));
    toggle.textContent = expanded ? '展开' : '收起';
  });
  card.append(content, toggle);
  return card;
}
function documentPermissionNode(message) {
  if (message.content_type !== 2950) return null;
  const match = /^(我申请开通|我已为你开通|我已拒绝帮你开通)\s*(.+?)\s*(仅可查看|可查看\/下载|可查看|可编辑|可管理|可评论)权限$/.exec(message.body.trim());
  if (!match) return null;
  const [, action, subject, permission] = match;
  const name = subject.replace(/\s*文档$/, '').replace(/^文档(?=.)/, '').trim();
  if (!name) return null;
  const request = action === '我申请开通';
  const denied = action === '我已拒绝帮你开通';
  const card = el('div', 'permission-card');
  const header = el('div', 'permission-header', request ? '文档 · 权限申请' : '文档 · 申请结果');
  if (!request) {
    header.append(el('span', denied ? 'permission-denied' : 'permission-granted', denied ? '已拒绝' : '已开通'));
  }
  const info = el('div', 'permission-info');
  info.append(el('strong', 'permission-name', name));
  const details = el('div', 'permission-details');
  details.append(el('span', '', '申请权限'), el('strong', '', permission));
  info.append(details);
  card.append(header, info);
  return card;
}

function shareLinkNode(message) {
  if (!message.link_url) return null;
  let url;
  try { url = new URL(message.link_url); } catch { return null; }
  if (!['http:', 'https:'].includes(url.protocol)) return null;
  const card = el('a', 'share-link-card');
  card.href = url.href;
  card.target = '_blank';
  card.rel = 'noopener noreferrer';
  card.title = message.link_url;
  if (url.hostname === 'alidocs.dingtalk.com' && url.protocol === 'https:') {
    const parts = /^\[([^\]]+)\]\s*(.+)$/.exec(message.body);
    card.classList.add('online-doc');
    card.append(
      el('span', 'doc-kind', parts?.[1] || '在线文档'),
      el('strong', 'doc-title', message.link_title || parts?.[2] || message.body),
      el('span', 'doc-open', '查看 ↗')
    );
    return card;
  }
  card.append(
    el('span', 'share-link-domain', url.hostname),
    el('strong', 'share-link-title', message.link_title || '分享链接'),
    el('span', 'share-link-url', message.link_url)
  );
  return card;
}
function forwardedCard(message) {
  const card = el('button', 'forwarded-card');
  card.type = 'button';
  card.setAttribute('aria-haspopup', 'dialog');
  card.append(el('strong', 'forwarded-title', message.body || '聊天记录'));
  if (message.forwarded_summary) {
    card.append(el('span', 'forwarded-summary', message.forwarded_summary));
  }
  card.append(el('span', 'forwarded-action', '查看聊天记录 ›'));
  card.addEventListener('click', () => openForwardedRecord(message));
  return card;
}

function forwardedTime(timestamp, showDay = true) {
  const time = el('time', '', (showDay ? dateLabel(timestamp) + ' ' : '') + hmTime(timestamp));
  time.dateTime = new Date(timestamp).toISOString();
  time.title = fullTime(timestamp);
  return time;
}

function forwardedEntries(messages) {
  const entries = document.createDocumentFragment();
  let first = Infinity, last = 0;
  for (const {timestamp} of messages) {
    if (!timestamp) continue;
    first = Math.min(first, timestamp);
    last = Math.max(last, timestamp);
  }
  if (last) {
    const range = el('div', 'date-divider forwarded-range');
    const label = el('span');
    label.append(forwardedTime(first));
    if (first !== last && fullTime(first).slice(0, 16) !== fullTime(last).slice(0, 16)) {
      label.append(' – ', forwardedTime(last, dateKey(first) !== dateKey(last)));
    }
    range.append(label);
    entries.append(range);
  }
  let previous, stack;
  for (const entry of messages) {
    const sameSender = previous && (entry.sender_id || previous.sender_id
      ? entry.sender_id === previous.sender_id
      : entry.sender === previous.sender);
    const interval = previous ? entry.timestamp - previous.timestamp : NaN;
    const sameGroup = sameSender && entry.timestamp && previous.timestamp &&
      interval >= 0 && interval <= 5 * 60 * 1000 && dateKey(entry.timestamp) === dateKey(previous.timestamp);
    if (!sameGroup) {
      const color = 'sender-color-' + senderColor(entry.sender);
      const group = el('article', 'forwarded-group ' + color);
      const avatar = avatarEl(avatarText(entry.sender, false), entry.sender_id);
      const meta = el('header', 'forwarded-meta');
      meta.append(el('strong', '', entry.sender));
      if (entry.timestamp) meta.append(forwardedTime(entry.timestamp));
      stack = el('div', 'forwarded-stack');
      stack.append(meta);
      group.append(avatar, stack);
      entries.append(group);
    }
    const text = el('div', 'bubble forwarded-text');
    if (entry.timestamp) text.title = fullTime(entry.timestamp);
    if (entry.markdown) {
      renderMarkdown(text, entry.body, (name, image, node) => {
        node.textContent = image ? '图片未缓存' : name;
      });
    } else {
      text.textContent = entry.body;
    }
    stack.append(text);
    previous = entry;
  }
  return entries;
}

async function openForwardedRecord(message) {
  const dialog = el('dialog', 'forwarded-dialog');
  const heading = el('h2', '', message.body || '聊天记录');
  heading.id = 'forwarded-record-title';
  dialog.setAttribute('aria-labelledby', heading.id);
  const header = el('header', 'forwarded-header');
  const close = el('button', 'forwarded-close', '×');
  close.type = 'button';
  close.setAttribute('aria-label', '关闭聊天记录');
  close.addEventListener('click', () => dialog.close());
  const body = el('section', 'forwarded-entries');
  const status = el('p', 'forwarded-status', '正在读取聊天记录…');
  status.setAttribute('role', 'status');
  body.append(status);
  header.append(heading, close);
  dialog.append(header, body);
  const controller = new AbortController();
  dialog.addEventListener('close', () => {
    controller.abort();
    dialog.remove();
  }, {once: true});
  dialog.addEventListener('keydown', event => event.stopPropagation());
  document.body.append(dialog);
  dialog.showModal();
  try {
    const query = new URLSearchParams({id: message.conversation_id, key: message.key});
    const response = await fetch('/api/forwarded?' + query, {signal: controller.signal});
    if (!response.ok) throw new Error('读取失败');
    const record = await response.json();
    if (!dialog.open) return;
    heading.textContent = record.title || heading.textContent;
    if (!record.messages?.length) {
      status.textContent = '本地记录中暂无可读取的转发详情';
      return;
    }
    body.replaceChildren(forwardedEntries(record.messages));
  } catch {
    if (dialog.open) status.textContent = '读取聊天记录失败，请关闭后重试';
  }
}
function replaceInlineImagePlaceholders(root,assets,used){const images=assets.filter(a=>a.image&&!used.has(a.id));if(!images.length)return;const walker=document.createTreeWalker(root,NodeFilter.SHOW_TEXT,{acceptNode(n){const p=n.parentElement;if(!p||p.closest('blockquote,pre,code'))return NodeFilter.FILTER_REJECT;return n.nodeValue.includes('[图片]')?NodeFilter.FILTER_ACCEPT:NodeFilter.FILTER_REJECT}});const nodes=[];while(walker.nextNode())nodes.push(walker.currentNode);let idx=0;for(const n of nodes){if(idx>=images.length)break;const text=n.nodeValue,parts=[];let pos=0;while(idx<images.length){const hit=text.indexOf('[图片]',pos);if(hit<0)break;if(hit>pos)parts.push(document.createTextNode(text.slice(pos,hit)));const a=images[idx++];used.add(a.id);parts.push(assetNode(a));pos=hit+4}if(!parts.length)continue;const startsWithImg=parts[0].nodeType===1,endsWithImg=pos===text.length;if(!endsWithImg)parts.push(document.createTextNode(text.slice(pos)));if(startsWithImg&&n.previousSibling&&n.previousSibling.tagName==='BR')n.previousSibling.remove();if(endsWithImg&&n.nextSibling&&n.nextSibling.tagName==='BR')n.nextSibling.remove();n.replaceWith(...parts)}}
function noticeNode(m){const hint=/仅你可见/.test(m.body);const row=el('div','notice'+(hint?' notice-hint':'')),body=el('div','notice-body');row.dataset.key=m.key;renderMarkdown(body,m.body,(name,image,node)=>{const a=m.assets.find(x=>x.name===name);if(a){node.append(assetNode(a))}else{node.textContent=name}});row.append(body);return row}
function messageNode(m){if(m.notice)return noticeNode(m);const identity=m.sender,isSelf=!!selfUID&&m.sender_id===selfUID,row=el('article','message sender-color-'+senderColor(identity)+(isSelf?' self':'')),avatar=avatarNode(m),main=el('div','message-content'),meta=el('div','message-meta',selectedKind==='单聊'?undefined:m.sender),tm=el('time','',hmTime(m.timestamp)),bubble=el('div','bubble'),used=new Set();tm.title=fullTime(m.timestamp);meta.append(tm);const calendar=calendarCardParts(m);const scheduleCard=calendar?null:scheduleCardNode(m);let body=bubble;if(calendar){body=el('div','calendar-card-detail');bubble.append(el('strong','calendar-card-title',calendar.title),body)}const meeting=meetingCardNode(m);const shareLink=shareLinkNode(m);if(shareLink){row.classList.add('share-link-message');bubble.classList.add('share-link-bubble')}const attendance=attendanceResultNode(m);if(attendance||(m.content_type===2950&&m.sender==='考勤打卡'&&m.body.startsWith('打卡提醒\n\n')))row.classList.add('attendance-message');const call=m.content_type===1101 && /^\[(视频通话|语音通话)\] (.+)$/.exec(m.body);const permissionCard=documentPermissionNode(m);
if(permissionCard){
  row.classList.add('permission-message');
  bubble.classList.add('permission-bubble');
  bubble.append(permissionCard);
}else if(scheduleCard){
  bubble.classList.add('schedule-bubble');
  bubble.append(scheduleCard);
}else if(call){
  bubble.classList.add('call-bubble');
  const icon = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  icon.setAttribute('viewBox','0 0 24 24');
  icon.setAttribute('aria-label',call[1]);
  icon.setAttribute('role','img');
  const path = document.createElementNS(icon.namespaceURI,'path');
  path.setAttribute('d',call[1]==='视频通话' ? 'M4 6h10a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2Z M16 10l6-4v12l-6-4Z' : 'M4 3h4l2 5-3 2a16 16 0 0 0 7 7l2-3 5 2v4c-1 4-10 0-14-4S0 4 4 3Z');
  icon.append(path);
  bubble.title=call[1];
  bubble.append(icon,call[2]);
}else if(meeting){bubble.append(meeting)}else if(shareLink){bubble.append(shareLink)}else if(attendance){bubble.append(attendance)}else if(m.content_type===1500){bubble.classList.add('forwarded-bubble');bubble.append(forwardedCard(m))}else{renderMarkdown(body,calendar?calendar.detail:m.body,(name,image,node)=>{const a=m.assets.find(x=>x.name===name);if(a){used.add(a.id);node.append(assetNode(a))}else{node.textContent='附件未缓存：'+name}},m.content_type===1200);if(m.content_type!==2950&&m.assets&&m.assets.length)replaceInlineImagePlaceholders(body,m.assets,used)}if(m.reply_to){const bq=bubble.querySelector('blockquote');if(bq){bq.classList.add('quote-jump');bq.title='点击定位原消息';bq.tabIndex=0;bq.setAttribute('role','button');const go=e=>{if(e.target.closest('a,img,button'))return;e.preventDefault();jumpToMessage(m.reply_to)};bq.addEventListener('click',go);bq.addEventListener('keydown',e=>{if(e.key==='Enter'||e.key===' ')go(e)})}}if(m.content_type!==2950){for(const a of m.assets){if(!used.has(a.id))bubble.append(assetNode(a))}};if(m.edited)bubble.append(el('div','message-edited','已编辑'));const reactions=reactionsNode(m.reactions);if(reactions)bubble.append(reactions);main.append(meta,bubble);row.append(avatar,main);row.dataset.key=m.key;return row}
function pad2(n){return String(n).padStart(2,'0')}
function hmTime(ts){const d=new Date(ts);return pad2(d.getHours())+':'+pad2(d.getMinutes())}
function fullTime(ts){const d=new Date(ts);return `${d.getFullYear()}-${pad2(d.getMonth()+1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`}
function dayDiff(d,now){const today=new Date(now.getFullYear(),now.getMonth(),now.getDate()),day=new Date(d.getFullYear(),d.getMonth(),d.getDate());return Math.round((today-day)/86400000)}
function dateKey(ts){const d=new Date(ts);return `${d.getFullYear()}-${pad2(d.getMonth()+1)}-${pad2(d.getDate())}`}
function dateLabel(ts){const d=new Date(ts),now=new Date(),diff=dayDiff(d,now);if(diff===0)return '今天';if(diff===1)return '昨天';if(d.getFullYear()===now.getFullYear())return (d.getMonth()+1)+'月'+d.getDate()+'日';return d.getFullYear()+'年'+(d.getMonth()+1)+'月'+d.getDate()+'日'}
function convTime(v){const d=new Date(v);if(isNaN(d))return v||'';const now=new Date(),diff=dayDiff(d,now),mm=pad2(d.getMonth()+1),dd=pad2(d.getDate());if(diff<=0)return pad2(d.getHours())+':'+pad2(d.getMinutes());if(diff===1)return '昨天';if(d.getFullYear()===now.getFullYear())return mm+'-'+dd;return d.getFullYear()+'-'+mm+'-'+dd}
function noticeTime(ts){const d=new Date(ts),now=new Date(),delta=now.getTime()-d.getTime();if(delta>=0&&delta<60*1000)return '刚刚';if(delta>=60*1000&&delta<60*60*1000)return Math.floor(delta/60000)+'分钟前';const diff=dayDiff(d,now),hm=pad2(d.getHours())+':'+pad2(d.getMinutes());if(diff===0)return '今天 '+hm;if(diff===1)return '昨天 '+hm;if(d.getFullYear()===now.getFullYear())return (d.getMonth()+1)+'月'+d.getDate()+'日 '+hm;return d.getFullYear()+'年'+(d.getMonth()+1)+'月'+d.getDate()+'日 '+hm}
function pageNodes(messages,initialDate=''){const fragment=document.createDocumentFragment();let lastDate=initialDate,lastNotice=0,prevNotice=false;for(const m of [...messages].reverse()){const date=dateKey(m.timestamp);if(date!==lastDate){const divider=el('div','date-divider');divider.dataset.date=date;divider.title=date;divider.append(el('span','',dateLabel(m.timestamp)));fragment.append(divider);lastDate=date}if(m.notice){if(!prevNotice||m.timestamp-lastNotice>15*60*1000){const stamp=el('div','notice-time');stamp.title=fullTime(m.timestamp);stamp.append(el('span','',noticeTime(m.timestamp)));fragment.append(stamp)}lastNotice=m.timestamp;prevNotice=true}else{prevNotice=false;lastNotice=0}fragment.append(messageNode(m))}return fragment}
function clearHighlights(){for(const m of content.querySelectorAll('mark.hl')){m.replaceWith(document.createTextNode(m.textContent))}for(const a of content.querySelectorAll('.active-match'))a.classList.remove('active-match')}
function applyHighlightsIn(root){const q=chatQuery;if(!q)return;const lower=q.toLowerCase(),walker=document.createTreeWalker(root,NodeFilter.SHOW_TEXT,{acceptNode(n){const p=n.parentElement;if(!p||p.closest('mark,script,style,textarea,.avatar,.message-meta,.date-divider'))return NodeFilter.FILTER_REJECT;return n.nodeValue.toLowerCase().includes(lower)?NodeFilter.FILTER_ACCEPT:NodeFilter.FILTER_REJECT}}),nodes=[];while(walker.nextNode())nodes.push(walker.currentNode);for(const n of nodes){const text=n.nodeValue,low=text.toLowerCase(),parts=[];let i=0;while(true){const j=low.indexOf(lower,i);if(j<0){parts.push(document.createTextNode(text.slice(i)));break}if(j>i)parts.push(document.createTextNode(text.slice(i,j)));parts.push(el('mark','hl',text.slice(j,j+q.length)));i=j+q.length}n.replaceWith(...parts)}}
function applyHighlights(){clearHighlights();applyHighlightsIn(content)}
function updateChatNav(){const n=chatMatches.length;chatNavEl.hidden=n<2;if(n<2)return;chatCountEl.textContent=(chatIndex+1)+'/'+n}
function markActiveMatch(node){for(const a of content.querySelectorAll('.active-match'))a.classList.remove('active-match');if(node){node.classList.add('active-match');return node}return null}
async function loadAround(key){const id=selected;const page=await(await api('/api/messages?id='+encodeURIComponent(id)+'&limit=50&around='+encodeURIComponent(key))).json();if(id!==selected)return;if(page.self_uid)selfUID=page.self_uid;clean();content.append(pageNodes(page.messages));nextCursor=page.next;visibleCount=page.messages.length;summary.textContent=`已加载 ${visibleCount} 条${nextCursor?' · 向上滚动加载更多':' · 已到最早消息'}`}
function flashKeywordInNode(node, query) {
  const q = String(query || '').trim();
  if (!node || !q) return;
  for (const m of node.querySelectorAll('mark.hl-flash')) m.replaceWith(document.createTextNode(m.textContent));
  const lower = q.toLowerCase();
  const walker = document.createTreeWalker(node, NodeFilter.SHOW_TEXT, {
    acceptNode(n) {
      const p = n.parentElement;
      if (!p || p.closest('mark,script,style,textarea,.avatar,.date-divider')) return NodeFilter.FILTER_REJECT;
      return n.nodeValue.toLowerCase().includes(lower) ? NodeFilter.FILTER_ACCEPT : NodeFilter.FILTER_REJECT;
    }
  });
  const nodes = [];
  while (walker.nextNode()) nodes.push(walker.currentNode);
  for (const n of nodes) {
    const text = n.nodeValue, low = text.toLowerCase(), parts = [];
    let i = 0;
    while (true) {
      const j = low.indexOf(lower, i);
      if (j < 0) { parts.push(document.createTextNode(text.slice(i))); break; }
      if (j > i) parts.push(document.createTextNode(text.slice(i, j)));
      parts.push(el('mark', 'hl-flash', text.slice(j, j + q.length)));
      i = j + q.length;
    }
    n.replaceWith(...parts);
  }
}
async function jumpToMessage(key, flashQuery = '', instant = false) {
  if (!selected || !key) return;
  let node = content.querySelector('[data-key="' + CSS.escape(key) + '"]');
  if (!node) {
    try {
      await loadAround(key);
      node = content.querySelector('[data-key="' + CSS.escape(key) + '"]');
    } catch {
      summary.textContent = '原消息未在本地记录中找到';
      return;
    }
  }
  if (!node) { summary.textContent = '原消息未在本地记录中找到'; return; }
  const scrollCenter = behavior => {
    const top = content.scrollTop + node.getBoundingClientRect().top - content.getBoundingClientRect().top - content.clientHeight / 2 + node.offsetHeight / 2;
    content.scrollTo({ top: Math.max(0, top), behavior });
  };
  scrollCenter(instant ? 'instant' : 'smooth');
  if (instant) requestAnimationFrame(() => { if (node.isConnected) scrollCenter('instant'); });
  node.classList.remove('quote-target');
  void node.offsetWidth;
  node.classList.add('quote-target');
  if (flashQuery) flashKeywordInNode(node, flashQuery);
  clearTimeout(jumpToMessage.t);
  jumpToMessage.t = setTimeout(() => node.classList.remove('quote-target'), 2200);
}
async function showChatMatch(i){const n=chatMatches.length;if(!n)return;chatIndex=(i%n+n)%n;const key=chatMatches[chatIndex].key;let node=content.querySelector('[data-key="'+CSS.escape(key)+'"]');if(!node){await loadAround(key);node=content.querySelector('[data-key="'+CSS.escape(key)+'"]')}updateChatNav();applyHighlights();const active=markActiveMatch(node);if(active){const top=content.scrollTop+active.getBoundingClientRect().top-content.getBoundingClientRect().top-content.clientHeight/2;content.scrollTo({top:Math.max(0,top),behavior:'smooth'})}}
async function runChatSearch(q){q=(q||'').trim();chatQuery=q;const seq=++chatSeq;if(!selected||!q){chatMatches=[];chatIndex=-1;updateChatNav();applyHighlights();return false}try{const r=await(await api('/api/search?id='+encodeURIComponent(selected)+'&q='+encodeURIComponent(q))).json();if(seq!==chatSeq)return false;chatMatches=r.matches||[];if(!chatMatches.length){chatIndex=-1;updateChatNav();applyHighlights();flashNoMatch();return false}await showChatMatch(chatMatches.length-1);return true}catch(e){if(seq===chatSeq){chatMatches=[];chatIndex=-1;updateChatNav();applyHighlights();flashNoMatch()}return false}}
function flashNoMatch(){chatSearchEl.classList.add('no-match');clearTimeout(flashNoMatch.t);flashNoMatch.t=setTimeout(()=>chatSearchEl.classList.remove('no-match'),900)}
async function loadPage(initial=false){if(!selected||loading||(!initial&&!nextCursor))return;const id=selected,version=openID;loading=true;const priorHeight=content.scrollHeight,priorTop=content.scrollTop;try{const params=new URLSearchParams({id,limit:'50'});if(!initial)params.set('before',nextCursor);const page=await(await api('/api/messages?'+params)).json();if(version!==openID)return;if(page.self_uid)selfUID=page.self_uid;nextCursor=page.next;if(initial)clean();const fragment=pageNodes(page.messages);if(initial)content.append(fragment);else content.prepend(fragment);visibleCount+=page.messages.length;if(!visibleCount){showEmpty('这个会话暂无可显示的消息')}summary.textContent=`已加载 ${visibleCount} 条${nextCursor?' · 向上滚动加载更多':' · 已到最早消息'}`;if(initial)content.scrollTo({top:content.scrollHeight,behavior:'instant'});else content.scrollTo({top:content.scrollHeight-priorHeight+priorTop,behavior:'instant'});applyHighlights()}catch(e){if(version===openID)summary.textContent='加载失败：'+e.message}finally{if(version===openID)loading=false}}
let copyFeedbackTimer;
function setConversationTitle(name) {
  const button = el('button', 'copy-conversation-name', name);
  button.type = 'button';
  button.title = name + '（点击复制）';
  button.setAttribute('aria-label', '复制会话名称 ' + name);
  button.addEventListener('click', async () => {
    let copied = false;
    try {
      await navigator.clipboard.writeText(name);
      copied = true;
    } catch {
      const field = el('textarea', 'copy-name-field');
      field.value = name;
      document.body.append(field);
      try {
        field.select();
        copied = document.execCommand('copy');
      } catch {
        copied = false;
      } finally {
        field.remove();
        button.focus({preventScroll:true});
      }
    }
    let status = document.getElementById('copy-name-status');
    if (!status) {
      status = el('div');
      status.id = 'copy-name-status';
      status.setAttribute('role', 'status');
      document.body.append(status);
    }
    status.textContent = copied ? '✓ 复制成功' : '复制失败，请检查剪贴板权限';
    status.hidden = false;
    clearTimeout(copyFeedbackTimer);
    copyFeedbackTimer = setTimeout(() => { status.hidden = true; }, 1600);
  });
  title.replaceChildren(button);
}

async function open(c,query='',targetKey='',flashQuery=''){selected=c.id;selectedKind=c.kind||'';openID++;loading=false;nextCursor='';chatQuery='';chatMatches=[];chatIndex=-1;chatSeq++;chatSearchEl.value=query;updateChatNav();renderList(matches);setConversationTitle(c.name);showEmpty('正在读取聊天记录…');if(targetKey){applyHighlights();try{await loadAround(targetKey);if(selected===c.id)await jumpToMessage(targetKey,flashQuery,true)}catch{if(selected===c.id)await loadPage(true)}}else if(query){if(!await runChatSearch(query)&&selected===c.id)await loadPage(true)}else{applyHighlights();await loadPage(true)}}
content.addEventListener('scroll',()=>{if(content.scrollTop<120&&nextCursor&&!loading)loadPage()});
async function refresh(){const seq=++searchID;try{const q=search.value.trim();const result=await(await api('/api/conversations?q='+encodeURIComponent(q))).json();if(seq!==searchID)return;conversations=result;renderList(result);if(selected){const c=result.find(x=>x.id===selected);if(c){await open(c,chatQuery);return}}if(!selected){title.textContent='选择一个会话';showEmpty('从左侧选择一个会话');summary.textContent='选择会话以开始浏览'}}catch(e){showEmpty(e.message)}}
let debounce;search.addEventListener('input',()=>{clearTimeout(debounce);debounce=setTimeout(async()=>{const seq=++searchID;try{const result=await(await api('/api/conversations?q='+encodeURIComponent(search.value.trim()))).json();if(seq===searchID)renderList(result)}catch(e){summary.textContent=e.message}},250)});
$('#search-clear').addEventListener('click',()=>{search.value='';search.dispatchEvent(new Event('input'));search.focus()});
function isTypingTarget(t){return !!t&&(t.tagName==='INPUT'||t.tagName==='TEXTAREA'||t.tagName==='SELECT'||t.isContentEditable)}
function selectFilter(kind){category=kind;document.querySelectorAll('.filter').forEach(tab=>{const active=tab.dataset.kind===kind;tab.classList.toggle('active',active);tab.setAttribute('aria-pressed',String(active))});renderList(matches)}
document.querySelectorAll('.filter').forEach(button=>button.addEventListener('click',()=>selectFilter(button.dataset.kind)));
function appendHighlighted(target, text, query) {
  const src = String(text || '');
  const q = String(query || '').trim();
  if (!q) { target.append(document.createTextNode(src)); return; }
  const low = src.toLowerCase(), lq = q.toLowerCase();
  let i = 0;
  while (true) {
    const j = low.indexOf(lq, i);
    if (j < 0) { target.append(document.createTextNode(src.slice(i))); break; }
    if (j > i) target.append(document.createTextNode(src.slice(i, j)));
    target.append(el('mark', 'hl', src.slice(j, j + q.length)));
    i = j + q.length;
  }
}
let gsDialog = null, gsInput = null, gsResults = null, gsDetail = null, gsDetailTitle = null, gsDetailList = null, gsClear = null, gsSeq = 0, gsDetailSeq = 0, gsTimer = 0, gsActiveIdx = -1, gsQuery = '', gsAbort = null;
function closeGlobalSearch() {
  if (gsAbort) { gsAbort.abort(); gsAbort = null; }
  if (gsDialog && gsDialog.open) gsDialog.close();
}
function closeGlobalSearchDetail() {
  gsDetailSeq++;
  if (gsDialog) gsDialog.classList.remove('expanded');
  if (gsDetail) gsDetail.hidden = true;
  if (gsResults) {
    for (const n of gsResults.querySelectorAll('.gs-item.selected')) n.classList.remove('selected');
  }
}
function ensureAdminClosed() {
  const adminEl = $('#admin');
  if (adminEl && !adminEl.hidden) {
    const btn = $('#admin-btn');
    if (btn) btn.click();
  }
}
function resolveConvObj(id, name, kind, avatarID) {
  const existing = conversations.find(x => x.id === id) || matches.find(x => x.id === id);
  return existing || { id, name, kind, avatar_id: avatarID || '', count: 0 };
}
function setGlobalSearchActive(idx) {
  if (!gsResults) return;
  const items = gsResults.querySelectorAll('.gs-item');
  if (!items.length) { gsActiveIdx = -1; return; }
  gsActiveIdx = (idx % items.length + items.length) % items.length;
  items.forEach((n, i) => {
    const on = i === gsActiveIdx;
    n.classList.toggle('active', on);
    if (on) n.scrollIntoView({ block: 'nearest' });
  });
}
function renderGlobalSearchEmpty(text) {
  gsActiveIdx = -1;
  closeGlobalSearchDetail();
  gsResults.replaceChildren(el('div', 'gs-empty', text));
}
async function openGlobalSearchDetail(group, itemEl) {
  const seq = ++gsDetailSeq;
  const q = gsQuery;
  for (const n of gsResults.querySelectorAll('.gs-item.selected')) n.classList.remove('selected');
  if (itemEl) itemEl.classList.add('selected');
  gsDialog.classList.add('expanded');
  gsDetail.hidden = false;
  gsDetailTitle.textContent = `消息详情 · ${group.conversation_name}（${group.match_count} 条）`;
  gsDetailList.replaceChildren(el('div', 'gs-empty', '正在加载匹配消息…'));
  try {
    const data = await (await api('/api/global-search/messages?id=' + encodeURIComponent(group.conversation_id) + '&q=' + encodeURIComponent(q) + '&limit=100')).json();
    if (seq !== gsDetailSeq) return;
    const msgs = data.messages || [];
    if (!msgs.length) {
      gsDetailList.replaceChildren(el('div', 'gs-empty', '未找到匹配消息'));
      return;
    }
    const frag = document.createDocumentFragment();
    const conv = resolveConvObj(group.conversation_id, group.conversation_name, group.conversation_kind, group.avatar_id);
    for (const m of msgs) {
      const row = el('button', 'gs-detail-item');
      row.type = 'button';
      const av = avatarEl(avatarText(m.sender, false), m.sender_id, 'sender-color-' + senderColor(m.sender));
      const body = el('div', 'gs-body');
      const head = el('div', 'gs-head');
      const senderEl = el('span', 'gs-title');
      appendHighlighted(senderEl, m.sender, q);
      const timeEl = el('span', 'gs-time', convTime(m.timestamp));
      timeEl.title = fullTime(m.timestamp);
      head.append(senderEl, timeEl);
      const snippet = el('div', 'gs-detail-snippet');
      appendHighlighted(snippet, m.snippet, q);
      body.append(head, snippet);
      row.append(av, body);
      row.addEventListener('click', () => {
        closeGlobalSearch();
        ensureAdminClosed();
        open(conv, '', m.key, q);
      });
      frag.append(row);
    }
    gsDetailList.replaceChildren(frag);
  } catch (err) {
    if (seq === gsDetailSeq) gsDetailList.replaceChildren(el('div', 'gs-empty', '加载失败：' + (err.message || err)));
  }
}
function buildGlobalSearchGroupItem(g, q) {
  const item = el('button', 'gs-item');
  item.type = 'button';
  const av = avatarEl(avatarText(g.conversation_name, g.conversation_kind === '群聊'), g.avatar_id, 'sender-color-' + senderColor(g.conversation_name));
  const body = el('div', 'gs-body');
  const head = el('div', 'gs-head');
  head.append(
    el('span', 'gs-title', g.conversation_name),
    el('span', 'gs-badge', g.conversation_kind === '群聊' ? '群聊' : '单聊'),
    el('span', 'gs-time', convTime(g.latest_timestamp))
  );
  const sub = el('div', 'gs-sub');
  body.append(head, sub);
  const arrow = el('span', 'gs-chevron', '›');
  arrow.setAttribute('aria-hidden', 'true');
  item.append(av, body, arrow);
  let current = g;
  const update = (nextG, isFast) => {
    current = nextG;
    sub.replaceChildren();
    if (nextG.match_count === 1 && nextG.first_key && !isFast) {
      if (nextG.first_sender) {
        const s = el('strong', 'gs-sender');
        appendHighlighted(s, nextG.first_sender, q);
        sub.append(s, document.createTextNode('：'));
      }
      appendHighlighted(sub, nextG.first_snippet || '1 条相关聊天记录', q);
      arrow.hidden = true;
    } else if (isFast && nextG.first_snippet) {
      if (nextG.first_sender) {
        const s = el('strong', 'gs-sender');
        appendHighlighted(s, nextG.first_sender, q);
        sub.append(s, document.createTextNode('：'));
      }
      appendHighlighted(sub, nextG.first_snippet, q);
      arrow.hidden = false;
    } else {
      sub.textContent = `${nextG.match_count} 条相关聊天记录`;
      arrow.hidden = nextG.match_count <= 1;
    }
  };
  update(g, false);
  item.addEventListener('click', () => {
    if (current.match_count === 1 && current.first_key && arrow.hidden) {
      closeGlobalSearch();
      ensureAdminClosed();
      const conv = resolveConvObj(current.conversation_id, current.conversation_name, current.conversation_kind, current.avatar_id);
      open(conv, '', current.first_key, q);
    } else {
      openGlobalSearchDetail(current, item);
    }
  });
  return { item, update };
}

async function runGlobalSearch(raw) {
  const q = (raw || '').trim();
  gsQuery = q;
  const seq = ++gsSeq;
  if (gsAbort) { gsAbort.abort(); gsAbort = null; }
  closeGlobalSearchDetail();
  if (!q) {
    renderGlobalSearchEmpty('输入关键词搜索全库群组、人名或聊天记录');
    return;
  }
  renderGlobalSearchEmpty('正在搜索…');
  const controller = new AbortController();
  gsAbort = controller;
  try {
    const resp = await fetch('/api/global-search/stream?q=' + encodeURIComponent(q) + '&limit=50', { signal: controller.signal });
    if (!resp.ok) throw new Error((await resp.text()).trim() || '搜索失败');
    if (seq !== gsSeq) return;

    let mounted = false;
    let convCount = 0;
    const convSection = el('div', 'gs-section-wrap');
    const groupSection = el('div', 'gs-section-wrap');
    let groupHeader = null;
    const groupMap = new Map();
    const loadingEl = el('div', 'gs-loading', '正在持续检索更多聊天记录…');

    const ensureMounted = () => {
      if (mounted) return;
      mounted = true;
      gsActiveIdx = -1;
      gsResults.replaceChildren(convSection, groupSection, loadingEl);
    };
    const updateGroupHeader = streaming => {
      if (!groupHeader) return;
      groupHeader.textContent = `聊天记录 · ${groupMap.size} 个会话` + (streaming ? ' · 持续加载中…' : '');
    };

    const handleEvent = msg => {
      if (!msg || seq !== gsSeq) return;
      if (msg.type === 'conversations') {
        const convs = msg.items || [];
        convCount = convs.length;
        if (convs.length) {
          ensureMounted();
          const frag = document.createDocumentFragment();
          frag.append(el('div', 'gs-section', `会话 · ${convs.length}`));
          for (const c of convs) {
            const item = el('button', 'gs-item');
            item.type = 'button';
            const av = avatarEl(avatarText(c.name, c.kind === '群聊'), c.avatar_id, 'sender-color-' + senderColor(c.name));
            const body = el('div', 'gs-body');
            const head = el('div', 'gs-head');
            const nameEl = el('span', 'gs-title');
            appendHighlighted(nameEl, c.name, q);
            head.append(nameEl, el('span', 'gs-badge', c.kind === '群聊' ? '群聊' : '单聊'), el('span', 'gs-time', convTime(c.latest)));
            body.append(head, el('div', 'gs-sub', `${c.count} 条消息` + (c.preview ? ' · ' + c.preview : '')));
            item.append(av, body);
            item.addEventListener('click', () => {
              closeGlobalSearch();
              ensureAdminClosed();
              open(c);
            });
            frag.append(item);
          }
          convSection.replaceChildren(frag);
          if (gsActiveIdx < 0) setGlobalSearchActive(0);
        }
      } else if (msg.type === 'groups') {
        const items = msg.items || [];
        if (!items.length) return;
        const isFast = msg.phase === 'fast';
        ensureMounted();
        if (!groupHeader) {
          groupHeader = el('div', 'gs-section', '');
          groupSection.append(groupHeader);
        }
        for (const g of items) {
          const existing = groupMap.get(g.conversation_id);
          if (existing) {
            existing.update(g, isFast);
          } else {
            const built = buildGlobalSearchGroupItem(g, q);
            built.update(g, isFast);
            groupMap.set(g.conversation_id, built);
            groupSection.append(built.item);
          }
        }
        updateGroupHeader(true);
        if (gsActiveIdx < 0) setGlobalSearchActive(0);
      } else if (msg.type === 'done') {
        loadingEl.remove();
        updateGroupHeader(false);
        if (!convCount && !groupMap.size) {
          renderGlobalSearchEmpty('没有找到匹配“' + q + '”的会话或聊天记录');
        }
      }
    };

    const reader = resp.body.getReader();
    const decoder = new TextDecoder();
    let buf = '';
    while (true) {
      const { value, done } = await reader.read();
      if (seq !== gsSeq) return;
      if (value) buf += decoder.decode(value, { stream: !done });
      let nl;
      while ((nl = buf.indexOf('\n')) >= 0) {
        const line = buf.slice(0, nl).trim();
        buf = buf.slice(nl + 1);
        if (line) {
          try { handleEvent(JSON.parse(line)); } catch { /* 忽略半包异常 */ }
        }
      }
      if (done) break;
    }
    if (buf.trim()) {
      try { handleEvent(JSON.parse(buf.trim())); } catch {}
    }
    if (seq === gsSeq) {
      loadingEl.remove();
      updateGroupHeader(false);
      if (!convCount && !groupMap.size) {
        renderGlobalSearchEmpty('没有找到匹配“' + q + '”的会话或聊天记录');
      }
    }
  } catch (err) {
    if (err && err.name === 'AbortError') return;
    if (seq === gsSeq) renderGlobalSearchEmpty('搜索失败：' + (err.message || err));
  } finally {
    if (gsAbort === controller) gsAbort = null;
  }
}
function openGlobalSearch() {
  if (!gsDialog) {
    gsDialog = el('dialog', 'global-search-dialog');
    gsDialog.setAttribute('aria-label', '全局搜索');
    const bar = el('div', 'gs-bar');
    bar.append(el('span', 'gs-icon', '⌕'));
    gsInput = el('input', 'gs-input');
    gsInput.type = 'search';
    gsInput.placeholder = '全局搜索群组、人名或聊天记录…';
    gsInput.setAttribute('aria-label', '全局搜索群组、人名或聊天记录');
    gsClear = el('button', 'gs-clear', '×');
    gsClear.type = 'button';
    gsClear.title = '清除搜索';
    gsClear.setAttribute('aria-label', '清除搜索');
    gsClear.addEventListener('click', () => {
      gsInput.value = '';
      clearTimeout(gsTimer);
      runGlobalSearch('');
      gsInput.focus();
    });
    const esc = el('kbd', 'gs-esc', 'Esc');
    bar.append(gsInput, gsClear, esc);

    const main = el('div', 'gs-main');
    gsResults = el('div', 'gs-results');
    gsDetail = el('div', 'gs-detail');
    gsDetail.hidden = true;
    const detailHead = el('div', 'gs-detail-head');
    gsDetailTitle = el('span', 'gs-detail-title', '消息详情');
    const detailClose = el('button', 'gs-detail-close', '×');
    detailClose.type = 'button';
    detailClose.title = '收起详情';
    detailClose.setAttribute('aria-label', '收起详情');
    detailClose.addEventListener('click', closeGlobalSearchDetail);
    detailHead.append(gsDetailTitle, detailClose);
    gsDetailList = el('div', 'gs-detail-list');
    gsDetail.append(detailHead, gsDetailList);
    main.append(gsResults, gsDetail);

    const foot = el('div', 'gs-footer');
    foot.append(el('span', '', '↑↓ 选择 · Enter 展开/跳转 · Esc 关闭'));
    gsDialog.append(bar, main, foot);
    gsInput.addEventListener('input', () => {
      clearTimeout(gsTimer);
      gsTimer = setTimeout(() => runGlobalSearch(gsInput.value), 180);
    });
    gsDialog.addEventListener('keydown', e => {
      e.stopPropagation();
      if (e.key === 'Escape') {
        e.preventDefault();
        closeGlobalSearch();
      } else if (e.key === 'ArrowDown') {
        e.preventDefault();
        setGlobalSearchActive(gsActiveIdx + 1);
      } else if (e.key === 'ArrowUp') {
        e.preventDefault();
        setGlobalSearchActive(gsActiveIdx - 1);
      } else if (e.key === 'Enter') {
        if (document.activeElement && document.activeElement.classList.contains('gs-detail-item')) return;
        const items = gsResults.querySelectorAll('.gs-item');
        if (items.length) {
          e.preventDefault();
          const target = items[gsActiveIdx >= 0 ? gsActiveIdx : 0];
          if (target) target.click();
        }
      }
    });
    gsDialog.addEventListener('click', e => {
      if (e.target === gsDialog) closeGlobalSearch();
    });
    document.body.append(gsDialog);
  }
  if (!gsDialog.open) {
    gsDialog.showModal();
    if (!gsInput.value.trim()) renderGlobalSearchEmpty('输入关键词搜索全库群组、人名或聊天记录');
  }
  gsInput.focus();
  gsInput.select();
}
document.addEventListener('keydown',e=>{if(e.ctrlKey||e.metaKey||e.altKey||isTypingTarget(e.target))return;if(e.key==='/'){if(lightbox&&!lightbox.hidden)return;e.preventDefault();openGlobalSearch();return}if(!$('#admin').hidden)return;if(e.key==='1'||e.key==='2'||e.key==='3'){e.preventDefault();selectFilter(['all','群聊','单聊'][Number(e.key)-1]);return}if(chatMatches.length>1&&(e.key==='p'||e.key==='P'||e.key==='n'||e.key==='N')){e.preventDefault();showChatMatch(chatIndex+(e.key==='n'||e.key==='N'?1:-1));return}if(e.key===','){e.preventDefault();document.getElementById('admin-btn').click()}});
chatSearchEl.addEventListener('keydown',e=>{if(e.key==='Enter'){e.preventDefault();runChatSearch(chatSearchEl.value);chatSearchEl.blur()}else if(e.key==='Escape'){e.preventDefault();chatSearchEl.value='';runChatSearch('')}});
$('#chat-search-clear').addEventListener('click',()=>{chatSearchEl.value='';runChatSearch('');chatSearchEl.focus()});
chatPrevEl.addEventListener('click',()=>showChatMatch(chatIndex-1));
chatNextEl.addEventListener('click',()=>showChatMatch(chatIndex+1));
refresh();
const pageLoadedAt=Date.now();
let lastSyncMark=null,syncRefreshPending=false;
function triggerDataRefresh(){
  if($('#admin').hidden)refreshAfterSync();
  else{refreshListOnly();syncRefreshPending=true}
}
async function refreshListOnly(){
  try{const result=await(await api('/api/conversations?q='+encodeURIComponent(search.value.trim()))).json();conversations=result;renderList(result,{preserveState:true})}catch{}
}
async function syncSelectedConversation(){
  if(!selected||loading)return;
  const id=selected,version=openID;
  const existingNodes=content.querySelectorAll('[data-key]');
  if(!existingNodes.length){
    await loadPage(true);
    return;
  }
  const lastKey=existingNodes[existingNodes.length-1].dataset.key;
  if(!lastKey)return;
  try{
    const page=await(await api('/api/messages?id='+encodeURIComponent(id)+'&limit=50')).json();
    if(id!==selected||version!==openID)return;
    if(page.self_uid)selfUID=page.self_uid;
    const msgs=page.messages||[];
    const anchorIdx=msgs.findIndex(m=>m.key===lastKey);
    if(anchorIdx<=0)return;
    const added=msgs.slice(0,anchorIdx).filter(m=>!content.querySelector('[data-key="'+CSS.escape(m.key)+'"]'));
    if(!added.length)return;
    const wasAtBottom=isNearBottom();
    const dividers=content.querySelectorAll('.date-divider');
    const lastDate=dividers.length?(dividers[dividers.length-1].dataset.date||''):'';
    const fragment=pageNodes(added,lastDate);
    if(chatQuery)applyHighlightsIn(fragment);
    content.append(fragment);
    visibleCount+=added.length;
    summary.textContent=`已加载 ${visibleCount} 条${nextCursor?' · 向上滚动加载更多':' · 已到最早消息'}`;
    if(wasAtBottom&&!hasOpenOverlay())content.scrollTo({top:content.scrollHeight,behavior:'instant'});
  }catch{}
}
async function refreshAfterSync(){
  const seq=++searchID;
  try{
    const q=search.value.trim();
    const result=await(await api('/api/conversations?q='+encodeURIComponent(q))).json();
    if(seq!==searchID)return;
    conversations=result;
    renderList(result,{preserveState:true});
    if(!selected){
      title.textContent='选择一个会话';
      showEmpty('从左侧选择一个会话');
      summary.textContent='选择会话以开始浏览';
      return;
    }
    const c=result.find(x=>x.id===selected);
    if(c){
      const titleBtn=title.querySelector('.copy-conversation-name');
      if(!titleBtn||titleBtn.textContent!==c.name)setConversationTitle(c.name);
    }
    await syncSelectedConversation();
  }catch{}
}
async function pollSyncState(){
  if(document.hidden)return;
  try{
    const r=await fetch('/api/admin');
    if(!r.ok)return;
    const s=((await r.json())||{}).status||{};
    if(!s.last_success)return;
    if(lastSyncMark===null){
      lastSyncMark=s.last_success;
      const t=Date.parse(s.last_success);
      if(!isNaN(t)&&t>pageLoadedAt)triggerDataRefresh();
      return;
    }
    if(s.last_success!==lastSyncMark){lastSyncMark=s.last_success;triggerDataRefresh()}
  }catch{}
}
new MutationObserver(()=>{if($('#admin').hidden&&syncRefreshPending){syncRefreshPending=false;refreshAfterSync()}}).observe($('#admin'),{attributes:true,attributeFilter:['hidden']});
document.addEventListener('visibilitychange',()=>{if(!document.hidden)pollSyncState()});
setInterval(pollSyncState,2000);

