const assert = require('node:assert/strict');
class Node { constructor(tag, text='') { this.tag=tag; this.textContent=text; this.children=[]; } append(...children) { this.children.push(...children); } }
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
