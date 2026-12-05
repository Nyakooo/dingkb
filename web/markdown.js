'use strict';
// Render a conservative Markdown subset by constructing DOM nodes; raw HTML is always text.
function renderMarkdown(target, source, loadAsset, softBreak) {
  const lines = source.replace(/\r\n?/g, '\n').split('\n');
  let i = 0, paragraph = [];
  function inline(parent, text) {
    const pattern = /(!?)\[([^\]]*)\]\(([^\s)]+)(?:\s+"[^"]*")?\)|\*\*([^*]+)\*\*|`([^`]+)`/g;
    let last = 0, match;
    while ((match = pattern.exec(text))) {
      parent.append(document.createTextNode(text.slice(last, match.index)));
      if (match[4] !== undefined || match[5] !== undefined) {
        const node = document.createElement(match[4] !== undefined ? 'strong' : 'code');
        node.textContent = match[4] !== undefined ? match[4] : match[5]; parent.append(node);
      } else {
        let dest; try { dest = decodeURIComponent(match[3]); } catch { dest = match[3]; }
        const image = match[1] === '!';
        if (/^https?:\/\//i.test(dest)) {
          const link = document.createElement('a'); link.href = dest; link.target = '_blank'; link.rel = 'noopener noreferrer';
          link.textContent = image ? '图片（点击查看）' : (match[2] || dest); parent.append(link);
        } else if (dest && !/[\\/:]/.test(dest) && dest !== '.' && dest !== '..') {
          const placeholder = document.createElement('span'); parent.append(placeholder); loadAsset(dest, image, placeholder, match[2]);
        } else { parent.append(document.createTextNode(match[2] || (image ? '图片' : '链接'))); }
      }
      last = pattern.lastIndex;
    }
    parent.append(document.createTextNode(text.slice(last)));
  }
  function flush() { if (!paragraph.length) return; const p=document.createElement('p'); paragraph.forEach((line,n)=>{if(n)p.append(softBreak?document.createTextNode(' '):document.createElement('br'));inline(p,line)});target.append(p);paragraph=[]; }
  while (i < lines.length) {
    const line=lines[i];
    if (!line.trim()) { flush(); i++; continue; }
    if (/^\s*```/.test(line)) { flush(); const code=[]; i++; while(i<lines.length&&!/^\s*```/.test(lines[i]))code.push(lines[i++]); if(i<lines.length)i++; const pre=document.createElement('pre'), child=document.createElement('code');child.textContent=code.join('\n');pre.append(child);target.append(pre);continue; }
    if (/^\s*\|/.test(line) && i+1<lines.length && /^\s*\|(?:\s*:?-{3,}:?\s*\|)+\s*$/.test(lines[i+1])) {
      flush();const table=document.createElement('table');const cells=s=>s.trim().slice(1,-1).split(/(?<!\\)\|/).map(x=>x.trim().replace(/\\\|/g,'|'));
      const row=(line,tag)=>{const tr=document.createElement('tr');for(const value of cells(line)){const cell=document.createElement(tag);inline(cell,value);tr.append(cell)}table.append(tr)};
      row(line,'th');i+=2;while(i<lines.length&&/^\s*\|/.test(lines[i]))row(lines[i++],'td');const wrap=document.createElement('div');wrap.className='md-table-wrap';wrap.append(table);target.append(wrap);continue;
    }
    if (/^\s*>/.test(line)) { flush();const quote=[];while(i<lines.length&&/^\s*>/.test(lines[i]))quote.push(lines[i++].replace(/^\s*>\s?/,''));const block=document.createElement('blockquote');renderMarkdown(block,quote.join('\n'),loadAsset,softBreak);target.append(block);continue; }
    if (/^\s*(?:---+|\*\*\*+)\s*$/.test(line)) { flush();target.append(document.createElement('hr'));i++;continue; }
    const heading=line.match(/^\s{0,3}#{1,6}\s+(.+)$/);if(heading){flush();const h=document.createElement('div');h.className='md-heading';inline(h,heading[1]);target.append(h);i++;continue;}
    const bullet=line.match(/^\s*[-*+]\s+(.+)$/);if(bullet){flush();const ul=document.createElement('ul');while(i<lines.length){const m=lines[i].match(/^\s*[-*+]\s+(.+)$/);if(!m)break;const li=document.createElement('li');inline(li,m[1]);ul.append(li);i++}target.append(ul);continue;}
    const numbered=line.match(/^\s*\d+\.\s+(.+)$/);if(numbered){flush();const ol=document.createElement('ol');while(i<lines.length){const m=lines[i].match(/^\s*\d+\.\s+(.+)$/);if(!m)break;const li=document.createElement('li');inline(li,m[1]);ol.append(li);i++}target.append(ol);continue;}
    paragraph.push(line);i++;
  }
  flush();
}
if (typeof module !== 'undefined') module.exports = { renderMarkdown };
