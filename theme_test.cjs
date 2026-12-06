'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const code = fs.readFileSync('web/theme.js', 'utf8');
function setup(saved, dark) {
  let stored = saved, changeSystem, ready;
  const buttons = ['system', 'light', 'dark'].map((mode) => {
    const classes = new Set();
    const attrs = {};
    let onClick;
    return {
      dataset: { mode },
      classList: {
        toggle(name, force) { if (force) classes.add(name); else classes.delete(name) },
        contains(name) { return classes.has(name) },
      },
      setAttribute(name, value) { attrs[name] = value },
      getAttribute(name) { return attrs[name] },
      addEventListener(name, fn) { if (name === 'click') onClick = fn },
      click() { onClick() },
    };
  });
  const byMode = Object.fromEntries(buttons.map((b) => [b.dataset.mode, b]));
  const root = { dataset: {} };
  const system = { matches: dark, addEventListener(_name, fn) { changeSystem = fn } };
  const document = {
    documentElement: root,
    addEventListener(_name, fn) { ready = fn },
    querySelectorAll() { return buttons },
  };
  const localStorage = { getItem() { return stored }, setItem(_key, value) { stored = value }, removeItem() { stored = null } };
  vm.runInNewContext(code, { document, localStorage, window: { matchMedia() { return system } } });
  ready();
  return { root, byMode, system, changeSystem, choose(value) { byMode[value].click() }, stored: () => stored };
}
const state = setup(null, true);
assert.equal(state.root.dataset.theme, 'dark');
assert.equal(state.byMode.system.classList.contains('active'), true);
assert.equal(state.byMode.system.getAttribute('aria-pressed'), 'true');
assert.equal(state.byMode.light.getAttribute('aria-pressed'), 'false');
state.choose('light');
assert.equal(state.root.dataset.theme, 'light');
assert.equal(state.stored(), 'light');
assert.equal(state.byMode.light.classList.contains('active'), true);
assert.equal(state.byMode.system.classList.contains('active'), false);
assert.equal(state.byMode.light.getAttribute('aria-pressed'), 'true');
state.system.matches = false; state.changeSystem();
assert.equal(state.root.dataset.theme, 'light');
state.choose('system');
assert.equal(state.stored(), null);
assert.equal(state.root.dataset.theme, 'light');
assert.equal(state.byMode.system.classList.contains('active'), true);
state.system.matches = true; state.changeSystem();
assert.equal(state.root.dataset.theme, 'dark');
const savedDark = setup('dark', false);
assert.equal(savedDark.root.dataset.theme, 'dark');
assert.equal(savedDark.byMode.dark.classList.contains('active'), true);
console.log('Theme checks passed');
