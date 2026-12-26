import RFB from '../core/rfb.js';
import { handleKeys, isMac } from './keys.js';

const $ = id => document.getElementById(id);

// width: the machine shrinks wider desktops to this before sending them.
// quality and compression: VNC "tight" levels, 0 to 9.
const MODES = {
  sharp: {
    name: 'Sharp',
    help: 'Clear picture, for a fast connection.',
    width: 2560, quality: 6, compression: 2,
  },
  saver: {
    name: 'Data Saver',
    help: 'Smaller, more compressed picture. Uses about a quarter of the data and reacts faster on a slow connection.',
    width: 1600, quality: 3, compression: 6,
  },
};

// ---- Settings, kept in this browser

const saved = (() => {
  try { return JSON.parse(localStorage.getItem('sshgui')) || {}; } catch { return {}; }
})();
const settings = {
  mode: saved.mode in MODES ? saved.mode : 'sharp',
  pinned: saved.pinned === true,
  stats: saved.stats === true,
  switchWindows: saved.switchWindows !== false,
  custom: { sharp: { ...saved.custom?.sharp }, saver: { ...saved.custom?.saver } },
};
const save = () => {
  try { localStorage.setItem('sshgui', JSON.stringify(settings)); } catch { /* private window */ }
};
const picture = () => ({ ...MODES[settings.mode], ...settings.custom[settings.mode] });

// ---- Connection

let rfb = null;
let connectedWidth = null; // the width the current connection was made with
let received = 0;
let retry = 0;

function connect() {
  clearTimeout(retry);
  const { width, quality, compression } = picture();
  connectedWidth = width;

  const url = new URL('websockify', location.href);
  url.protocol = url.protocol.replace('http', 'ws');
  url.searchParams.set('width', width);
  const socket = new WebSocket(url, ['binary']);
  socket.binaryType = 'arraybuffer';
  socket.addEventListener('message', e => { received += e.data.byteLength; });

  const target = document.createElement('div');
  $('screen').append(target);
  const session = new RFB(target, socket, { shared: true });
  rfb = session;
  session.background = 'transparent'; // shows the frozen picture until ours arrives
  session.scaleViewport = true;
  session.qualityLevel = quality;
  session.compressionLevel = compression;

  session.addEventListener('connect', () => {
    if (session !== rfb) return;
    $('dot').classList.add('on');
    say('');
    setTimeout(() => { if (session === rfb) thaw(); }, 4000);
    if (!openPanel) session.focus();
  });
  session.addEventListener('desktopname', e => {
    $('name').textContent = e.detail.name;
    document.title = e.detail.name;
  });
  // Something was copied on the machine. The event's own text is Latin-1 only.
  session.addEventListener('clipboard', () => keys.copied());
  session.addEventListener('disconnect', () => {
    target.remove();
    if (session !== rfb) return; // replaced by a newer connection
    rfb = null;
    $('dot').classList.remove('on');
    explainAndRetry();
  });
}

async function explainAndRetry() {
  let text = 'Connection lost. Reconnecting…';
  try {
    const r = await fetch('ping', { cache: 'no-store', signal: AbortSignal.timeout(5000) });
    if (r.status === 403) {
      say('The link is no longer valid.\nRun "sshgui url" on the remote machine and open the URL it prints.');
      return;
    }
  } catch {
    text = 'The remote machine cannot be reached. Retrying…';
  }
  if (rfb) return;
  say(text);
  retry = setTimeout(connect, 2000);
}

// reconnect starts over with new settings, keeping the last picture on screen
// so that switching does not flash.
function reconnect() {
  freeze();
  const old = rfb;
  rfb = null;
  $('dot').classList.remove('on');
  connect();
  old?.disconnect();
}

function freeze() {
  const live = $('screen').querySelector(':scope > :not(.frozen) canvas');
  if (!live?.width) return;
  thaw();
  const copy = document.createElement('canvas');
  copy.width = live.width;
  copy.height = live.height;
  copy.getContext('2d').drawImage(live, 0, 0);
  const box = live.getBoundingClientRect();
  copy.style.width = `${box.width}px`;
  const holder = document.createElement('div');
  holder.className = 'frozen';
  holder.append(copy);
  $('screen').prepend(holder);
}

const thaw = () => $('screen').querySelector('.frozen')?.remove();

function say(text) {
  $('message').textContent = text;
  $('message').hidden = !text;
}

// ---- Toolbar: slides away when unused, unless pinned

let openPanel = null;
let hideTimer = 0;

function showBar() {
  $('dock').classList.remove('away');
  hideSoon();
}

function hideSoon(delay = 2000) {
  clearTimeout(hideTimer);
  hideTimer = setTimeout(() => {
    if (settings.pinned || openPanel) return;
    const inUse = $('dock').matches(':hover') || $('handle').matches(':hover') ||
      $('bar').querySelector(':focus-visible');
    if (inUse) hideSoon(); else $('dock').classList.add('away');
  }, delay);
}

function toggle(panel) {
  openPanel = openPanel === panel ? null : panel;
  for (const name of ['mode', 'clipboard']) {
    $(`${name}-panel`).hidden = openPanel !== name;
    $(`${name}-button`).setAttribute('aria-expanded', openPanel === name);
  }
  if (openPanel === 'clipboard') $('clipboard').focus();
  if (!openPanel) {
    rfb?.focus();
    hideSoon();
  }
}

$('handle').addEventListener('pointerenter', showBar);
$('handle').addEventListener('click', showBar);
$('dock').addEventListener('pointerleave', () => hideSoon());
$('mode-button').addEventListener('click', () => toggle('mode'));
$('clipboard-button').addEventListener('click', () => toggle('clipboard'));
// Capture, because noVNC keeps clicks on the desktop to itself.
$('screen').addEventListener('pointerdown', () => { if (openPanel) toggle(openPanel); }, true);
$('dock').addEventListener('keydown', e => { if (e.key === 'Escape' && openPanel) toggle(openPanel); });

$('pin').addEventListener('click', () => {
  settings.pinned = !settings.pinned;
  save();
  render();
  rfb?.focus();
  hideSoon();
});

$('fullscreen').addEventListener('click', async () => {
  try {
    if (document.fullscreenElement) await document.exitFullscreen();
    else await document.documentElement.requestFullscreen();
  } catch { /* refused by the browser */ }
  rfb?.focus();
});

// ---- Clipboard and keyboard

const keys = handleKeys({
  screen: $('screen'),
  rfb: () => rfb,
  switchWindows: () => settings.switchWindows,
  onText: text => { if (openPanel !== 'clipboard') $('clipboard').value = text; },
});

let sending = 0;
$('clipboard').addEventListener('input', () => {
  clearTimeout(sending);
  sending = setTimeout(() => keys.send($('clipboard').value).catch(() => {}), 300);
});
$('clipboard-help').textContent = isMac
  ? 'Copy and paste work directly with ⌘C and ⌘V. You can also exchange text here.'
  : 'Copy and paste work directly with Ctrl+C and Ctrl+V. You can also exchange text here.';
$('switch-row').hidden = !isMac;
$('switch-choice').addEventListener('change', e => {
  settings.switchWindows = e.target.value === 'on';
  save();
  render();
});

// ---- Picture settings

function apply() {
  save();
  render();
  const { width, quality, compression } = picture();
  if (rfb && width === connectedWidth) {
    rfb.qualityLevel = quality;
    rfb.compressionLevel = compression;
  } else {
    // The machine can only change the size with a new connection.
    reconnect();
  }
}

$('mode').addEventListener('change', e => { settings.mode = e.target.value; apply(); });
for (const key of ['width', 'quality']) {
  $(key).addEventListener('change', e => {
    settings.custom[settings.mode][key] = Number(e.target.value);
    apply();
  });
}
$('reset').addEventListener('click', () => { settings.custom[settings.mode] = {}; apply(); });
$('stats-choice').addEventListener('change', e => {
  settings.stats = e.target.value === 'on';
  before = { bytes: received, time: performance.now() };
  save();
  render();
});

function render() {
  const mode = MODES[settings.mode];
  const { width, quality } = picture();
  $('mode-name').textContent = mode.name;
  $('mode-help').textContent = mode.help;
  document.querySelector(`[name=mode][value=${settings.mode}]`).checked = true;
  document.querySelector(`[name=stats][value=${settings.stats ? 'on' : 'off'}]`).checked = true;
  document.querySelector(`[name=switch][value=${settings.switchWindows ? 'on' : 'off'}]`).checked = true;
  $('width').value = width;
  $('quality').value = quality;
  $('pin').setAttribute('aria-pressed', settings.pinned);
  $('stats').hidden = !settings.stats;
}

// ---- Statistics

let before = { bytes: 0, time: performance.now() };
setInterval(async () => {
  if (!settings.stats || document.hidden) return;
  const now = { bytes: received, time: performance.now() };
  const rate = (now.bytes - before.bytes) / (now.time - before.time); // bytes/ms = kB/s
  before = now;
  let delay = 'no answer';
  try {
    const start = performance.now();
    await fetch('ping', { cache: 'no-store', signal: AbortSignal.timeout(1900) });
    delay = `${Math.round(performance.now() - start)} ms`;
  } catch { /* keep "no answer" */ }
  const canvas = $('screen').querySelector(':scope > :not(.frozen) canvas');
  $('stats').textContent = [
    `picture   ${canvas ? `${canvas.width}x${canvas.height}` : '-'}`,
    `data      ${rate.toFixed(0)} kB/s, ${(received / 1e6).toFixed(1)} MB in total`,
    `latency   ${delay}`,
  ].join('\n');
}, 2000);

render();
showBar();
hideSoon(5000);
connect();
