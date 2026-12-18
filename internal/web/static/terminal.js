// usher SPA: session terminal.

import {
  closeTerminalES, setCurrentTerminalES, isNearBottom,
} from './state.js';

// Base 16-colour ANSI palette (30-37 normal, 90-97 bright), toned to read on
// the dark terminal background.
const ANSI_COLORS = [
  '#484f58', '#ff7b72', '#3fb950', '#d29922', '#58a6ff', '#bc8cff', '#39c5cf', '#b1bac4',
  '#6e7681', '#ffa198', '#56d364', '#e3b341', '#79c0ff', '#d2a8ff', '#56d4dd', '#f0f6fc',
];
const TERM_BG = '#0d1117';
const TERM_FG = '#c9d1d9';

function color256(n) {
  if (n < 16) return ANSI_COLORS[n];
  if (n >= 232) { const v = 8 + (n - 232) * 10; return `rgb(${v},${v},${v})`; }
  n -= 16;
  const r = Math.floor(n / 36), g = Math.floor((n % 36) / 6), b = n % 6;
  const c = (x) => (x === 0 ? 0 : 55 + x * 40);
  return `rgb(${c(r)},${c(g)},${c(b)})`;
}

// Shell input must reach tmux in order, even when a key follows a paste
// before its POST finishes. Drop queued keys (especially Enter) on failure.
function terminalWriter(url, onResult) {
  let queue = Promise.resolve();
  let generation = 0, buffer = '', timer;
  function post(action, payload) {
    const current = generation;
    queue = queue.then(async () => {
      if (generation !== current) return false;
      try {
        const res = await fetch(url + action, {
          method: 'POST', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(payload),
        });
        if (!res.ok) {
          const body = await res.json().catch(() => ({}));
          throw new Error(body.error || 'HTTP ' + res.status);
        }
        onResult('');
        return true;
      } catch (err) {
        generation++;
        buffer = '';
        clearTimeout(timer);
        onResult('Input failed: ' + err.message);
        return false;
      }
    });
    return queue;
  }
  function flush() {
    clearTimeout(timer);
    if (buffer) post('/type', {text: buffer});
    buffer = '';
  }
  return {
    type(text) {
      if (!buffer) timer = setTimeout(flush, 20);
      buffer += text;
    },
    paste(text) { flush(); return post('/type', {text, paste: true}); },
    control(control) { flush(); return post('/control', {control}); },
    submit(text, request_id) { flush(); return post('/input', {text, request_id}); },
    flush,
  };
}

const terminalKeys = {
  Enter: 'enter', Backspace: 'backspace', Tab: 'tab', Escape: 'escape',
  Delete: 'delete', Home: 'home', End: 'end', PageUp: 'pageup', PageDown: 'pagedown',
  ArrowUp: 'up', ArrowDown: 'down', ArrowLeft: 'left', ArrowRight: 'right',
};

// A real input receives IME compositions, dead keys and browser paste.
// Only non-printable terminal keys need to be synthesized from keydown.
function wireDirectInput(input, screen, writer) {
  let composing = false;
  function consume() {
    if (composing || !input.value) return;
    screen.scrollTop = screen.scrollHeight;
    writer.type(input.value);
    input.value = '';
  }
  input.addEventListener('compositionstart', () => { composing = true; });
  input.addEventListener('compositionend', () => {
    composing = false;
    // Browsers differ on whether the final input comes before or after this.
    queueMicrotask(consume);
  });
  input.addEventListener('input', consume);
  input.addEventListener('blur', writer.flush);
  input.addEventListener('keydown', e => {
    e.stopPropagation();
    if (composing || e.isComposing || e.keyCode === 229 || e.metaKey || e.altKey) return;
    if (e.shiftKey && e.key === 'Tab') return; // keyboard exit from the pane
    if (e.shiftKey && (e.key === 'PageUp' || e.key === 'PageDown')) {
      e.preventDefault();
      screen.scrollTop += screen.clientHeight * (e.key === 'PageUp' ? -1 : 1);
      return;
    }
    let control = Object.hasOwn(terminalKeys, e.key) ? terminalKeys[e.key] : null;
    if (e.ctrlKey && /^[a-z]$/i.test(e.key)) {
      const letter = e.key.toLowerCase();
      // Preserve native paste and selection copy. With no selection Ctrl+C
      // interrupts the foreground program, including at a blank prompt.
      if (letter === 'v' || (letter === 'c' && (e.shiftKey || !getSelection().isCollapsed))) return;
      control = 'ctrl-' + letter;
    }
    if (!control) return;
    e.preventDefault();
    screen.scrollTop = screen.scrollHeight;
    writer.control(control);
  });
  input.addEventListener('paste', e => {
    e.preventDefault();
    const text = e.clipboardData?.getData('text/plain');
    if (text) {
      screen.scrollTop = screen.scrollHeight;
      writer.paste(text);
    }
  });
  screen.addEventListener('click', () => {
    if (!input.disabled && getSelection().isCollapsed) input.focus({preventScroll: true});
  });
}

// Use the actual grid font and content box, including the scrollbar gutter.
// The tmux pane follows both drawer resizes and chat-column width changes.
function measurePane(screen) {
  const ruler = document.createElement('span');
  ruler.className = 'term-grid';
  ruler.style.cssText = 'position:absolute;visibility:hidden;pointer-events:none';
  ruler.textContent = '0'.repeat(100);
  screen.append(ruler);
  const cell = ruler.getBoundingClientRect();
  ruler.remove();
  const css = getComputedStyle(screen);
  const width = screen.clientWidth - parseFloat(css.paddingLeft) - parseFloat(css.paddingRight);
  const height = screen.clientHeight - parseFloat(css.paddingTop) - parseFloat(css.paddingBottom);
  return {
    cols: Math.max(24, Math.min(240, Math.floor(width / (cell.width / 100)))),
    rows: Math.max(4, Math.min(200, Math.floor(height / cell.height))),
  };
}

function watchPane(url, screen, onClosed, status) {
  const history = screen.querySelector('.term-history');
  const grid = screen.querySelector('#term-grid');
  const cursor = screen.querySelector('.term-cursor');
  let stream, size, resizeTimer, paintID;
  const frames = new Map();
  let follow = true;
  const moveToBottom = () => {
    if (paintID) return;
    follow = follow || screen.scrollHeight - screen.clientHeight - screen.scrollTop < 25;
    paintID = requestAnimationFrame(() => {
      if (follow) screen.scrollTop = screen.scrollHeight;
      follow = false;
      paintID = 0;
    });
  };
  function connect() {
    if (!screen.isConnected || !screen.clientWidth) return;
    const {cols, rows} = measurePane(screen);
    if (size === cols + 'x' + rows) return;
    size = cols + 'x' + rows;
    stream?.close();
    const es = new EventSource(url + '/screen?frame=1&cols=' + cols + '&rows=' + rows);
    stream = es;
    es.onopen = () => { if (stream === es) status(''); };
    es.onerror = () => { if (stream === es) status('Reconnecting…'); };
    function listen(type, update) {
      es.addEventListener(type, event => {
        if (stream !== es) return;
        let value;
        try { value = JSON.parse(event.data); } catch { return; }
        update(value);
      });
    }
    function paint(el, text) {
      if (frames.get(el) === text) return;
      moveToBottom();
      frames.set(el, text);
      el.classList.remove('muted');
      el.innerHTML = ansiToHtml(text);
    }
    listen('history', text => paint(history, text));
    listen('screen', text => paint(grid, text));
    listen('cursor', ({x, y, visible}) => {
      // One cursor box is one measured cell. Translate relative to its
      // own size, independent of the surrounding UI font and line height.
      cursor.style.transform = 'translate(' + x * 100 + '%, ' + y * 100 + '%)';
      cursor.classList.toggle('visible', visible);
    });
    listen('closed', onClosed);
  }
  const observer = new ResizeObserver(() => {
    clearTimeout(resizeTimer);
    resizeTimer = setTimeout(connect, 100);
  });
  observer.observe(screen);
  connect();
  return {close() {
    observer.disconnect();
    clearTimeout(resizeTimer);
    cancelAnimationFrame(paintID);
    stream?.close();
    stream = null;
  }};
}

export function setupTerminal(id, session, chat) {
  const toggle = document.getElementById('term-toggle');
  if (!toggle || !session.terminal_available) return;
  const url = '/api/sessions/' + encodeURIComponent(id) + '/terminal';
  const panel = document.getElementById('term-panel');
  const screen = panel.querySelector('.term-screen');
  const keyboard = panel.querySelector('#term-keyboard');
  const direct = panel.querySelector('#term-direct');
  const command = panel.querySelector('#term-input');
  const run = panel.querySelector('#term-send');
  const status = panel.querySelector('.term-status');
  const expand = panel.querySelector('#term-expand');
  const ctrl = panel.querySelector('#term-ctrl-toggle');
  const menu = panel.querySelector('#term-ctrl-menu');
  const head = panel.querySelector('.term-head');
  const keys = panel.querySelectorAll('[data-control]');
  const writer = terminalWriter(url, message => {
    if (ready && (message || status.textContent.startsWith('Input failed:'))) showStatus(message);
  });
  let alive = !!session.terminal_open, ready = false, sending = false, requestID;
  let virtual = matchMedia('(pointer: coarse)').matches;

  function showStatus(text) {
    status.textContent = text;
    status.title = text;
  }
  function showMenu(show) {
    menu.hidden = !show;
    ctrl.setAttribute('aria-expanded', String(show));
  }
  function paintControls() {
    toggle.setAttribute('aria-pressed', panel.hidden ? (alive ? 'mixed' : 'false') : 'true');
    panel.classList.toggle('virtual', virtual);
    keyboard.setAttribute('aria-pressed', String(virtual));
    direct.disabled = !ready || virtual;
    command.disabled = run.disabled = !ready || !virtual || sending;
    for (const key of keys) key.disabled = !ready;
    showMenu(false);
  }
  function focusShell() {
    if (!direct.disabled) direct.focus({preventScroll: true});
  }
  function hide() {
    writer.flush();
    closeTerminalES();
    panel.hidden = true;
    ready = false;
    paintControls();
    toggle.focus({preventScroll: true});
  }
  function closed() {
    closeTerminalES();
    alive = ready = false;
    panel.querySelector('.term-cursor').classList.remove('visible');
    showStatus('Shell exited');
    paintControls();
  }
  toggle.addEventListener('click', async () => {
    if (!panel.hidden) { hide(); return; }
    const stick = isNearBottom(chat);
    toggle.disabled = true;
    panel.hidden = false;
    paintControls();
    showStatus('Connecting…');
    if (stick) chat.scrollTop = chat.scrollHeight;
    try {
      const res = await fetch(url, {
        method: 'POST', headers: {'Content-Type': 'application/json'},
        body: JSON.stringify(measurePane(screen)),
      });
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new Error(body.error || 'HTTP ' + res.status);
      }
      if (!panel.isConnected) return;
      alive = true;
      if (panel.hidden) return;
      ready = true;
      setCurrentTerminalES(watchPane(url, screen, closed, showStatus));
    } catch (err) {
      showStatus('Could not open shell: ' + err.message);
    } finally {
      toggle.disabled = false;
      paintControls();
      focusShell();
    }
  });
  panel.querySelector('#term-hide').addEventListener('click', hide);
  keyboard.addEventListener('click', () => {
    virtual = !virtual;
    paintControls();
    if (virtual) command.focus({preventScroll: true});
    else focusShell();
  });
  wireDirectInput(direct, screen, writer);
  ctrl.addEventListener('click', () => showMenu(menu.hidden));
  panel.addEventListener('focusout', event => {
    if (!menu.hidden && event.relatedTarget !== ctrl && !menu.contains(event.relatedTarget)) showMenu(false);
  });
  for (const button of keys) {
    button.addEventListener('click', () => {
      showMenu(false);
      writer.control(button.dataset.control);
    });
  }
  command.addEventListener('input', () => { requestID = null; });
  async function submit() {
    if (!command.value || run.disabled) return;
    requestID ||= globalThis.crypto?.randomUUID?.() || Date.now() + '-' + Math.random().toString(16).slice(2);
    sending = run.disabled = command.disabled = true;
    if (await writer.submit(command.value, requestID)) {
      command.value = '';
      requestID = null;
    }
    sending = false;
    run.disabled = command.disabled = !ready || !virtual;
    if (!panel.hidden) command.focus({preventScroll: true});
  }
  run.addEventListener('click', submit);
  command.addEventListener('keydown', e => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      submit();
    }
  });
  expand.addEventListener('click', () => {
    const tall = panel.classList.toggle('term-panel--tall');
    expand.setAttribute('aria-expanded', String(tall));
    focusShell();
  });
  let drag;
  head.addEventListener('pointerdown', e => {
    if (e.button !== 0 || e.target.closest('button')) return;
    e.preventDefault();
    drag = {y: e.clientY, height: screen.getBoundingClientRect().height};
    head.setPointerCapture(e.pointerId);
  });
  head.addEventListener('pointermove', e => {
    if (!drag || !head.hasPointerCapture(e.pointerId)) return;
    panel.classList.remove('term-panel--tall');
    expand.setAttribute('aria-expanded', 'false');
    screen.style.height = Math.max(0, Math.round(drag.height + drag.y - e.clientY)) + 'px';
  });
  head.addEventListener('lostpointercapture', () => { drag = null; focusShell(); });
}

// ansiToHtml converts a `capture-pane -e` frame (plain text + SGR colour
// escapes) into HTML spans. We style SGR (`ESC [ … m`): bold/dim/italic/
// underline/inverse, the 16 base colours, 256-colour, and truecolour. Inverse
// swaps fg/bg — that's how a TUI paints its selected menu row, the whole reason
// this mirror exists. OSC sequences (e.g. OSC 8 hyperlinks) also slip into the
// frame; we strip those whole rather than render them.
export function ansiToHtml(s) {
  const str = String(s);
  let fg = null, bg = null, bold = false, dim = false, ital = false, ul = false, inv = false;
  let out = '', open = false;
  const closeSpan = () => { if (open) { out += '</span>'; open = false; } };
  const openSpan = () => {
    let f = fg, b = bg;
    if (inv) { f = bg === null ? TERM_BG : bg; b = fg === null ? TERM_FG : fg; }
    const st = [];
    if (f !== null) st.push('color:' + f);
    if (b !== null) st.push('background:' + b);
    if (bold) st.push('font-weight:600');
    if (dim) st.push('opacity:0.6');
    if (ital) st.push('font-style:italic');
    if (ul) st.push('text-decoration:underline');
    if (!st.length) return;
    out += '<span style="' + st.join(';') + '">';
    open = true;
  };
  const esc1 = (c) => (c === '&' ? '&amp;' : c === '<' ? '&lt;' : c === '>' ? '&gt;' : c);
  let i = 0;
  while (i < str.length) {
    const ch = str[i];
    if (ch === '\x1b' && str[i + 1] === '[') {
      const m = /^\x1b\[([0-9;]*)m/.exec(str.slice(i));
      if (m) {
        closeSpan();
        const ps = m[1] === '' ? [0] : m[1].split(';').map(Number);
        for (let k = 0; k < ps.length; k++) {
          const p = ps[k];
          if (p === 0) { fg = bg = null; bold = dim = ital = ul = inv = false; }
          else if (p === 1) bold = true;
          else if (p === 2) dim = true;
          else if (p === 3) ital = true;
          else if (p === 4) ul = true;
          else if (p === 7) inv = true;
          else if (p === 22) bold = dim = false;
          else if (p === 23) ital = false;
          else if (p === 24) ul = false;
          else if (p === 27) inv = false;
          else if (p >= 30 && p <= 37) fg = ANSI_COLORS[p - 30];
          else if (p >= 40 && p <= 47) bg = ANSI_COLORS[p - 40];
          else if (p >= 90 && p <= 97) fg = ANSI_COLORS[p - 90 + 8];
          else if (p >= 100 && p <= 107) bg = ANSI_COLORS[p - 100 + 8];
          else if (p === 39) fg = null;
          else if (p === 49) bg = null;
          else if (p === 38 || p === 48) {
            const mode = ps[k + 1];
            if (mode === 5) { const col = color256(ps[k + 2]); if (p === 38) fg = col; else bg = col; k += 2; }
            else if (mode === 2) { const col = `rgb(${ps[k + 2] || 0},${ps[k + 3] || 0},${ps[k + 4] || 0})`; if (p === 38) fg = col; else bg = col; k += 4; }
          }
        }
        openSpan();
        i += m[0].length;
        continue;
      }
    }
    if (ch === '\x1b' && str[i + 1] === ']') {
      // OSC (e.g. OSC 8 hyperlinks): skip through the string terminator (BEL or ESC\).
      // capture-pane keeps these even though we only style SGR — strip whole, keep text.
      const mo = /^\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)/.exec(str.slice(i));
      if (mo) { i += mo[0].length; continue; }
    }
    if (ch === '\x1b') { i++; continue; } // drop a stray/unrecognised escape
    out += esc1(ch);
    i++;
  }
  closeSpan();
  return out;
}
