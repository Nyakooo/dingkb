'use strict';
(() => {
  const key = 'dingkb-theme';
  const system = window.matchMedia('(prefers-color-scheme: dark)');
  let mode = 'system';
  try {
    const saved = localStorage.getItem(key);
    if (saved === 'light' || saved === 'dark') mode = saved;
  } catch {}
  function apply() {
    document.documentElement.dataset.theme = mode === 'system' ? (system.matches ? 'dark' : 'light') : mode;
  }
  apply();
  let chatLayout = 'split';
  try {
    const savedLayout = localStorage.getItem('dingkb-chat-layout');
    if (savedLayout === 'left' || savedLayout === 'split') chatLayout = savedLayout;
  } catch {}
  document.documentElement.dataset.chatLayout = chatLayout;
  system.addEventListener('change', () => { if (mode === 'system') apply() });
  document.addEventListener('DOMContentLoaded', () => {
    const buttons = Array.from(document.querySelectorAll('#theme-switch [data-mode]'));
    if (!buttons.length) return;
    function sync() {
      for (const btn of buttons) {
        const active = btn.dataset.mode === mode;
        btn.classList.toggle('active', active);
        btn.setAttribute('aria-pressed', String(active));
      }
    }
    sync();
    for (const btn of buttons) {
      btn.addEventListener('click', () => {
        const next = btn.dataset.mode;
        if (next !== 'system' && next !== 'light' && next !== 'dark') return;
        mode = next;
        try { if (mode === 'system') localStorage.removeItem(key); else localStorage.setItem(key, mode) } catch {}
        apply();
        sync();
      });
    }
  });
})();
