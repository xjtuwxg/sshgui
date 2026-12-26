// Shortcuts that need more than passing keys on: copy and paste between the two
// machines, and switching windows from a Mac.
import KeyTable from '../core/input/keysym.js';

export const isMac = /Mac/.test(navigator.platform);

const XK_ISO_Left_Tab = 0xfe20; // Shift+Tab; not in noVNC's table

const MODIFIERS = {
  ControlLeft: KeyTable.XK_Control_L,
  ControlRight: KeyTable.XK_Control_R,
  ShiftLeft: KeyTable.XK_Shift_L,
  ShiftRight: KeyTable.XK_Shift_R,
};

const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));

async function api(path, options) {
  const r = await fetch(path, { cache: 'no-store', signal: AbortSignal.timeout(6000), ...options });
  if (!r.ok) throw new Error(await r.text());
  return r.json();
}

// writeLocal puts text in this computer's clipboard. navigator.clipboard would
// need HTTPS; this only needs a recent key press or click.
function writeLocal(text) {
  const span = document.createElement('span');
  span.textContent = text;
  span.style.cssText = 'position:fixed;top:0;left:-9999px;white-space:pre;user-select:text';
  document.body.append(span);
  const selection = getSelection();
  selection.removeAllRanges();
  const range = document.createRange();
  range.selectNodeContents(span);
  selection.addRange(range);
  const setText = e => {
    e.clipboardData.setData('text/plain', text);
    e.preventDefault();
    e.stopImmediatePropagation();
  };
  addEventListener('copy', setText, true);
  const ok = document.execCommand('copy');
  removeEventListener('copy', setText, true);
  selection.removeAllRanges();
  span.remove();
  return ok;
}

export function handleKeys({ screen, rfb, switchWindows, onText }) {
  // What is physically held down, as far as the remote machine knows.
  const held = { ctrl: false, shift: false };
  // Which of the two keys it is: letting go of the other one does nothing, and
  // pressing it would leave it down.
  const codes = { ctrl: 'ControlLeft', shift: 'ShiftLeft' };
  // On a Mac, noVNC sends left ⌘ as Alt and right ⌘ as Super. We hold them back
  // until it is clear that they are not part of ⌘C or ⌘V, because programs open
  // their menus on a lone Alt.
  const commandKeys = {
    MetaLeft: { keysym: KeyTable.XK_Alt_L, code: 'AltLeft' },
    MetaRight: { keysym: KeyTable.XK_Super_L, code: 'MetaLeft' },
  };
  let waiting = null; // a held-back ⌘
  let sent = null; // a ⌘ that was passed on after all
  let switching = false; // Alt is down for the window switcher

  const send = (keysym, code, down) => rfb()?.sendKey(keysym, code, down);

  const sendModifier = (name, down) => send(MODIFIERS[codes[name]], codes[name], down);

  // chord types one key with exactly these modifiers, whatever is held.
  function chord({ ctrl = false, shift = false }, keysym, code) {
    const from = { ...held };
    if (ctrl !== from.ctrl) sendModifier('ctrl', ctrl);
    if (shift !== from.shift) sendModifier('shift', shift);
    send(keysym, code);
    if (shift !== held.shift) sendModifier('shift', held.shift);
    if (ctrl !== held.ctrl) sendModifier('ctrl', held.ctrl);
  }
  const letter = (char, shift) =>
    chord({ ctrl: true, shift }, (shift ? char.toUpperCase() : char).charCodeAt(0), `Key${char.toUpperCase()}`);

  // ---- Remote to local

  // unless: the stamp of a clipboard that is already known.
  async function fetchRemote({ style = '', unless = null } = {}) {
    const { text, stamp } = await api(`clipboard?style=${style}`);
    if (!text || stamp === unless) return;
    onText(text);
    writeLocal(text);
  }

  let notify = null;
  function copied() {
    if (notify) notify();
    else fetchRemote().catch(console.warn);
  }

  async function copy(char) {
    const { style, stamp } = await api('focus');
    if (style === 'xterm') return fetchRemote({ style });
    if (char === 'x' && style === 'terminal') return; // nothing to cut there
    // The machine reports new text, but not when the same text is copied again.
    // The stamp tells that apart from nothing being selected.
    const changed = new Promise(resolve => { notify = () => resolve(true); });
    letter(char, style === 'terminal');
    const isNew = await Promise.race([changed, sleep(600)]);
    notify = null;
    return fetchRemote({ unless: isNew ? null : stamp });
  }

  // ---- Local to remote

  const sendText = text => api('clipboard', { method: 'POST', body: text });

  let pasteWithShift = false;
  async function paste(text) {
    const withShift = pasteWithShift;
    const { style } = await sendText(text);
    if (style === 'xterm') chord({ shift: true }, KeyTable.XK_Insert, 'Insert');
    else letter('v', withShift || style === 'terminal');
  }

  // ---- Keys. Captured on the way down, before noVNC sees them.

  const isOption = e => isMac && (e.code === 'AltLeft' || e.code === 'AltRight');
  const onDesktop = () => screen.contains(document.activeElement);
  const swallow = e => { e.stopImmediatePropagation(); e.preventDefault(); };

  function dropCommand() {
    if (sent) send(sent.keysym, sent.code, false);
    waiting = sent = null;
  }

  function releaseAll() {
    dropCommand();
    if (switching) send(KeyTable.XK_Alt_L, 'AltLeft', false);
    switching = held.ctrl = held.shift = false;
  }

  addEventListener('keydown', e => {
    if (!onDesktop()) return;
    if (e.code in MODIFIERS) codes[e.code.startsWith('Shift') ? 'shift' : 'ctrl'] = e.code;
    held.ctrl = e.ctrlKey;
    held.shift = e.shiftKey;
    const command = isMac ? e.metaKey : e.ctrlKey;

    if (isMac && e.code in commandKeys) {
      if (!e.repeat) waiting = commandKeys[e.code];
      return swallow(e);
    }
    if (command && !e.altKey && e.code === 'KeyV') {
      // Not cancelled: the browser answers with a paste event.
      dropCommand();
      pasteWithShift = e.shiftKey;
      e.stopImmediatePropagation();
      return;
    }
    if (isMac && command && !e.altKey && !e.ctrlKey && (e.code === 'KeyC' || e.code === 'KeyX')) {
      swallow(e);
      dropCommand();
      if (!e.repeat) copy(e.code === 'KeyC' ? 'c' : 'x').catch(console.warn);
      return;
    }
    if (isOption(e) && switchWindows()) {
      // ⌥ alone means nothing yet. With a letter it makes a special character,
      // which is sent as such.
      return swallow(e);
    }
    if (isMac && e.altKey && !command && e.code === 'Tab' && switchWindows()) {
      swallow(e);
      if (!switching) {
        // Alt has to go down before Shift. The other way round x11vnc uses a
        // different key for Alt, openbox does not notice that one's release,
        // and its switcher eats the next letter.
        if (e.shiftKey) sendModifier('shift', false);
        send(KeyTable.XK_Alt_L, 'AltLeft', true);
        if (e.shiftKey) sendModifier('shift', true);
        switching = true;
      }
      // With a plain Tab, x11vnc would let go of Shift.
      send(e.shiftKey ? XK_ISO_Left_Tab : KeyTable.XK_Tab, 'Tab');
      return;
    }
    if (waiting) {
      send(waiting.keysym, waiting.code, true);
      sent = waiting;
      waiting = null;
    }
  }, true);

  addEventListener('keyup', e => {
    held.ctrl = e.ctrlKey;
    held.shift = e.shiftKey;
    if (switching && isOption(e)) {
      send(KeyTable.XK_Alt_L, 'AltLeft', false);
      switching = false;
    }
    if (isMac && e.code in commandKeys) {
      // Right ⌘ alone opens the overview, like the Super key.
      if (waiting === commandKeys.MetaRight && onDesktop()) send(waiting.keysym, waiting.code);
      dropCommand();
      if (onDesktop()) swallow(e);
    }
  }, true);

  addEventListener('blur', releaseAll);

  addEventListener('paste', e => {
    if (!onDesktop()) return;
    e.preventDefault();
    const text = e.clipboardData.getData('text/plain');
    if (text) paste(text).catch(console.warn);
  }, true);

  return { copied, send: sendText };
}
