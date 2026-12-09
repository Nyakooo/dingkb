const assert = require('node:assert/strict');
class Node { constructor(tag, text='') { this.tag=tag; this.textContent=text; this.children=[]; this.style={}; this.attrs={}; } append(...children) { this.children.push(...children); } setAttribute(k, v) { this.attrs[k]=v; } }
global.document = { createElement: tag => new Node(tag), createTextNode: text => new Node('#text',text) };
const {renderMarkdown} = require('./web/markdown.js');
const target=new Node('div'), assets=[];
renderMarkdown(target, '> ###### Porco\n> ![FromImage](https://example.com/a.jpg)\n\n---\n#### @Porco 就是这个吧\n\n![截图](local.png)\n\n<script>alert(1)</script>', (...args)=>assets.push(args));
assert.equal(target.children[0].tag,'blockquote');
assert.equal(target.children[0].children[0].className,'md-heading');
assert.equal(target.children[1].tag,'hr');
assert.equal(target.children[2].className,'md-heading');
assert.equal(assets[0][0],'local.png');
assert.equal(assets[0][1],true);
const quote=target.children[0];const imageLink=quote.children[1].children.find(x=>x.tag==='a');
assert.equal(imageLink.textContent,'图片（点击查看）');assert.equal(imageLink.rel,'noopener noreferrer');
assert.equal(target.children.at(-1).children[0].textContent,'<script>alert(1)</script>');
const unsafe=new Node('div');renderMarkdown(unsafe,'[bad](javascript:alert(1))',()=>{});assert.ok(!unsafe.children[0].children.some(x=>x.tag==='a'));
console.log('Markdown rendering checks passed');

const table=new Node('div');renderMarkdown(table,'| 名称 | 数量 |\n| --- | --- |\n| Bug | **1** |',()=>{});assert.equal(table.children[0].className,'md-table-wrap');assert.equal(table.children[0].children[0].children[1].children[1].children[1].tag,'strong');
const ordered=new Node('div');renderMarkdown(ordered,'1. 第一项\n2. 第二项',()=>{});assert.equal(ordered.children[0].tag,'ol');assert.equal(ordered.children[0].children.length,2);

// DingTalk card: # <font color=...> heading + hard breaks (two trailing spaces) under softBreak=true
const card=new Node('div');
renderMarkdown(card,'# <font color=#00cc33>demo-service-部署成功</font>  \n---  \n**服务名:** demo-service  \n**环境:** sit  \n**操作人:** 张三',()=>{},true);
assert.equal(card.children[0].className,'md-heading');
assert.equal(card.children[0].attrs['data-level'],'1');
const fontSpan=card.children[0].children.find(x=>x.tag==='span');
assert.ok(fontSpan);
assert.equal(fontSpan.style.color,'#00cc33');
assert.equal(fontSpan.children[0].textContent,'demo-service-部署成功');
assert.equal(card.children[1].tag,'hr');
const brCount=card.children[2].children.filter(x=>x.tag==='br').length;
assert.equal(brCount,2);

// softBreak=true still joins plain single newlines with a space
const soft=new Node('div');
renderMarkdown(soft,'第一行\n第二行',()=>{},true);
assert.equal(soft.children[0].children.filter(x=>x.tag==='br').length,0);
assert.ok(soft.children[0].children.some(x=>x.tag==='#text'&&x.textContent===' '));

// Quoted font color, nested bold+font, inline <br>, and unsafe color rejection
const rich=new Node('div');
renderMarkdown(rich,'**<font color="#ff0000">告警</font>**<br/><font color="red;background:url(x)">安全</font>',()=>{},true);
const strongNode=rich.children[0].children.find(x=>x.tag==='strong');
assert.equal(strongNode.children[1].style.color,'#ff0000');
assert.ok(rich.children[0].children.some(x=>x.tag==='br'));
const unsafeSpan=rich.children[0].children.find(x=>x.tag==='span');
assert.equal(unsafeSpan.style.color,undefined);
assert.equal(unsafeSpan.children[0].textContent,'安全');
