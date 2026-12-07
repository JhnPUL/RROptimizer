'use strict';
const $ = (s) => document.querySelector(s);
const $$ = (s) => Array.from(document.querySelectorAll(s));
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const asList = (r) => (Array.isArray(r) ? r : r && typeof r === 'object' && r.ok === undefined ? [r] : []);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

let cfg = {};
let sys = null;
let detected = { editions: [], games: [], launchers: [] };
let busy = false;
let tips = [];
let tipIdx = 0;
let logN = 0;

const TOGGLES = [
  { id: 'gpu', title: 'FAST GPU', desc: 'Forces the game onto your dedicated graphics card.', rec: true },
  { id: 'power', title: 'MAX POWER PLAN', desc: 'High / Ultimate performance so the CPU never slows down.', rec: true },
  { id: 'gamebar', title: 'KILL RECORDING', desc: 'Turns off Game Bar background capture that causes stutter.', rec: true },
  { id: 'pcores', title: 'FAST CORES ONLY', desc: 'Keeps ROS on the fast P-cores of your CPU. ROS leans on one core, so this targets your real bottleneck.', rec: true },
  { id: 'cpumax', title: 'CPU FULL POWER', desc: 'CPU never slows down and no cores sleep while you play (on the power plan the boost uses). ROS leans on one CPU core, so this helps most. Laptop runs warmer; back to normal when ROS closes (Auto mode) or on Undo.', rec: true },
  { id: 'nothrottle', title: 'NO POWER THROTTLING', desc: 'Windows 11 can quietly slow a game down or push it to slow cores to save power. This tells Windows: never for ROS. Only the game process, ends when it closes.', rec: true },
  { id: 'pausebg', title: 'PAUSE BACKGROUND JOBS', desc: 'Windows Search indexing and update downloads wait until the match ends - no sudden stutters or ping spikes. Resumes right after. Needs a one-time admin OK.', rec: true },
  { id: 'timer', title: 'TIMER BOOST', desc: 'Windows timer at 0.5 ms while ROS runs, so frames come out more evenly. Back to normal when ROS closes. Needs a one-time admin OK.', rec: true },
  { id: 'memclean', title: 'RAM CLEANER', desc: 'If free RAM gets low mid-match, empties the Windows standby cache to stop hitches. Only drops cached files, never your data. Needs a one-time admin OK.', rec: true },
  { id: 'gamemode', title: 'GAME MODE', desc: 'Windows puts the game first and pauses background work.', rec: true },
  { id: 'wifi', title: 'WI-FI FULL POWER', desc: 'Stops Wi-Fi power saving, a common cause of ping spikes and jitter on laptops.', rec: true },
  { id: 'downloaders', title: 'PAUSE DOWNLOADERS', desc: 'Closes OneDrive, Steam, Epic, torrents and updaters that eat bandwidth mid-match.', rec: true },
  { id: 'fso', title: 'NO FULLSCREEN OPTIMIZATIONS', desc: 'Can cut input delay. Turn off if the game looks wrong.' },
  { id: 'temp', title: 'CLEAN TEMP FILES', desc: 'Deletes leftover temporary files. Files in use are skipped.' }
];
const PRESETS = {
  max: { gpu: true, power: true, gamebar: true, pcores: true, cpumax: true, nothrottle: true, pausebg: true, timer: true, memclean: true, gamemode: true, wifi: true, downloaders: true, fso: true, temp: false },
  safe: { gpu: true, power: false, gamebar: false, pcores: false, cpumax: false, nothrottle: true, pausebg: false, timer: true, memclean: false, gamemode: true, wifi: true, downloaders: false, fso: false, temp: false }
};

/* ---------- helpers ---------- */
function log(msg, cls) {
  if (window.api && window.api.log && cls === 'err') window.api.log('WARN', msg);
  const d = document.createElement('div');
  const t = new Date().toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' });
  d.innerHTML = `<span class="t">${t}</span><span class="${cls || ''}">${esc(msg)}</span>`;
  $('#log').prepend(d);
  $('#logCount').textContent = ++logN;
}
let toastTimer;
function toast(msg, err) {
  const t = $('#toast');
  t.textContent = msg; t.className = 'toast show' + (err ? ' err' : '');
  clearTimeout(toastTimer); toastTimer = setTimeout(() => (t.className = 'toast'), 3600);
}
function save() { window.api.setConfig(cfg); }
function setBusy(on, status) {
  busy = on;
  $('.status').classList.toggle('busy', on);
  $('#btnPlay').disabled = on; $('#btnOptimize').disabled = on;
  if (status) $('#barStatus').textContent = status.toUpperCase();
}
const dirOf = (p) => (p ? p.replace(/[\\/][^\\/]+$/, '') : '');
function shortPath(p) { const parts = (p || '').split('\\'); return parts.length > 3 ? '…\\' + parts.slice(-3).join('\\') : p; }
function setBar(id, pct, warn) { const el = $(id); el.style.width = Math.max(3, Math.min(100, pct)) + '%'; el.classList.toggle('warn', !!warn); }

/* ---------- nav / window ---------- */
$$('.tab').forEach((b) => b.addEventListener('click', () => {
  $$('.tab').forEach((x) => x.classList.toggle('active', x === b));
  $$('.page').forEach((p) => p.classList.toggle('active', p.id === 'page-' + b.dataset.page));
  if (b.dataset.page === 'boost') loadApps();
  if (b.dataset.page === 'launcher') loadLauncher();
  if (b.dataset.page === 'network') { loadNet(); drawPing(); }
  if (b.dataset.page === 'clean') loadClean();
  if (b.dataset.page === 'report') loadReports();
}));
$$('[data-win]').forEach((b) => b.addEventListener('click', () => window.api.win(b.dataset.win)));
$('#logBtn').addEventListener('click', () => $('#drawer').classList.toggle('open'));
$('#clearLog').addEventListener('click', () => { $('#log').innerHTML = ''; logN = 0; $('#logCount').textContent = 0; });
document.addEventListener('keydown', (e) => { if (e.key === 'Escape') $('#drawer').classList.remove('open'); });

/* ---------- toggles ---------- */
const toggleAvailable = (id) => !(id === 'gpu' && sys && !sys.Hybrid) && !(id === 'pcores' && sys && !sys.HybridCpu) && !(id === 'wifi' && netInfo && !netInfo.OnWifi);
function renderToggles() {
  const box = $('#toggles');
  box.innerHTML = '';
  for (const t of TOGGLES) {
    const avail = toggleAvailable(t.id);
    const on = avail && !!cfg.toggles[t.id];
    const badge = !avail ? `<span class="badge grey">NOT NEEDED · ${t.id === 'pcores' ? 'ALL CORES SAME' : t.id === 'wifi' ? 'ON CABLE' : '1 GPU'}</span>` : t.rec ? '<span class="badge">RECOMMENDED</span>' : '<span class="badge grey">OPTIONAL</span>';
    const el = document.createElement('div');
    el.className = 'toggle' + (on ? ' on' : '') + (avail ? '' : ' disabled');
    el.innerHTML = `<div class="sw"></div><div class="tt">${esc(t.title)}</div><div class="td">${esc(t.desc)}</div>${badge}`;
    if (avail) el.addEventListener('click', () => { cfg.toggles[t.id] = !cfg.toggles[t.id]; save(); renderToggles(); });
    box.appendChild(el);
  }
  const match = (p) => TOGGLES.every((t) => !toggleAvailable(t.id) || !!cfg.toggles[t.id] === !!p[t.id]);
  $$('#page-boost .preset').forEach((b) => b.classList.toggle('sel', match(PRESETS[b.dataset.preset])));
}
$$('#page-boost .preset').forEach((b) => b.addEventListener('click', () => {
  cfg.toggles = { ...PRESETS[b.dataset.preset] }; save(); renderToggles();
  toast(b.textContent + ' PROFILE');
}));

/* ---------- apps to close ---------- */
async function loadApps() {
  const box = $('#appList');
  box.innerHTML = '<div class="muted">Loading…</div>';
  const apps = asList(await window.api.engine('apps'));
  if (!apps.length) { box.innerHTML = '<div class="muted">No other apps open.</div>'; return; }
  box.innerHTML = '';
  for (const a of apps) {
    const on = (cfg.close || []).includes(a.Name);
    const el = document.createElement('div');
    el.className = 'app-item' + (on ? ' on' : '');
    el.innerHTML = `<span class="x">✕</span><span class="an" title="${esc(a.Label)}">${esc(a.Label)}</span><span class="am">${a.MemMB} MB</span>`;
    el.addEventListener('click', () => {
      const set = new Set(cfg.close || []);
      set.has(a.Name) ? set.delete(a.Name) : set.add(a.Name);
      cfg.close = [...set]; save(); el.classList.toggle('on', set.has(a.Name));
    });
    box.appendChild(el);
  }
}
$('#refreshApps').addEventListener('click', loadApps);

/* ---------- game detection ---------- */
function fillSelect(sel, items, current, emptyText) {
  sel.innerHTML = '';
  if (current && !items.some((i) => i.Exe.toLowerCase() === current.toLowerCase())) items = [{ Exe: current, Source: 'Chosen by you' }, ...items];
  if (!items.length) { sel.innerHTML = `<option value="">${esc(emptyText)}</option>`; return; }
  for (const i of items) {
    const o = document.createElement('option');
    o.value = i.Exe; o.textContent = `${i.Exe}   (${i.Source})`;
    if (current && i.Exe.toLowerCase() === current.toLowerCase()) o.selected = true;
    sel.appendChild(o);
  }
}
function renderGame() {
  fillSelect($('#gameSelect'), detected.games, cfg.gameExe, 'Game not found - use Browse');
  fillSelect($('#launcherSelect'), detected.launchers, cfg.launcherExe, 'No launcher (game starts directly)');
  const chip = $('#gameChip');
  if (cfg.gameExe) { chip.className = 'gamechip ok'; $('#gameChipText').textContent = 'READY · ' + shortPath(cfg.gameExe); chip.title = cfg.gameExe; }
  else { chip.className = 'gamechip bad'; $('#gameChipText').textContent = 'GAME NOT FOUND · SET IT IN SETTINGS'; }
}
function renderEditions() {
  const box = $('#editions');
  const eds = detected.editions;
  box.innerHTML = '';
  if (eds.length > 1) {
    for (const ed of eds) {
      const b = document.createElement('button');
      b.className = 'edition' + (ed.Name === cfg.edition ? ' sel' : '');
      b.innerHTML = (ed.Running ? '<i></i>' : '') + esc(ed.Name);
      b.title = ed.Exe || ed.Launcher;
      b.addEventListener('click', () => selectEdition(ed, true));
      box.appendChild(b);
    }
  }
  const name = cfg.edition || 'RULES OF SURVIVAL';
  $('#title').textContent = name; $('#title').dataset.text = name;
  $('#title').style.fontSize = name.length > 12 ? '64px' : '';
}
function selectEdition(ed, announce) {
  cfg.edition = ed.Name;
  cfg.gameExe = ed.Exe || ''; cfg.launcherExe = ed.Launcher || '';
  cfg.gameManual = false; cfg.launcherManual = false;
  save(); renderGame(); renderEditions();
  if (announce) { toast(ed.Name + ' SELECTED'); log('Switched to ' + ed.Name, 'ok'); loadSys(); loadLauncher(); }
}
let engineOk = true;
async function detectGame(manual) {
  setBusy(true, 'Scanning');
  const r = await window.api.engine('detect');
  setBusy(false, 'Ready');
  if (r && r.warn && asList(r.warn).length && window.api.log) asList(r.warn).forEach((w) => window.api.log('WARN', 'detect step ' + w));
  let res = r;
  if (!r || r.ok === false || !asList(r.editions).length) {
    // backup finder without PowerShell (antivirus / policy blocking it, or nothing found)
    const n = window.api.detectNative ? await window.api.detectNative() : null;
    if (n && asList(n.editions).length) {
      res = n;
      if (!r || r.ok === false) log(`Game detection had a problem (${(r && r.msg) || 'no reply'}) - found the game with the backup finder instead.`, 'warn');
    } else if (!r || r.ok === false) {
      log(`The optimizer's engine (PowerShell) did not answer: ${(r && r.msg) || 'no reply'}. Antivirus or a Windows policy may be blocking it - boosts can't run. Press NEED HELP? and send it.`, 'err');
      toast('ENGINE BLOCKED? · PRESS NEED HELP?', true);
    }
  }
  engineOk = !!(r && r.ok !== false);
  if (!engineOk) { const h = await window.api.engine('hello'); engineOk = !!(h && h.ok !== false); } // detect failed, but does the engine itself run?
  detected = { editions: asList(res && res.editions), games: asList(res && res.games), launchers: asList(res && res.launchers) };
  const eds = detected.editions;
  if (eds.length) {
    const keep = !manual && cfg.edition && eds.find((e) => e.Name === cfg.edition);
    if (keep && (cfg.gameManual || cfg.launcherManual)) { renderGame(); renderEditions(); }
    else selectEdition(keep || eds[0], false);
    log(`Found ${eds.length} ROS version${eds.length > 1 ? 's' : ''}: ${eds.map((e) => e.Name).join(', ')}`, 'ok');
  } else {
    renderGame(); renderEditions();
    log('No Rules of Survival version found. Choose it in Settings.', 'err');
  }
  renderStatus();
  checkRepair();
}

/* ---------- ROS Reborn launcher: repair a self-update that broke halfway ---------- */
let repair = null;
async function checkRepair() {
  repair = null;
  if (!cfg.launcherExe || !/reborn/i.test(cfg.launcherExe)) return;
  const r = await window.api.engine('launcherrepaircheck', { launcherExe: cfg.launcherExe });
  if (r && r.needed) { repair = r; log(`The ROS launcher update stopped halfway (${asList(r.files).length} file(s) are still old). Press REPAIR LAUNCHER on Home.`, 'warn'); }
  renderStatus();
}
async function doRepair() {
  const b = $('#repairBtn'); if (b) { b.disabled = true; b.textContent = 'REPAIRING… ALLOW THE ADMIN PROMPT'; }
  const r = await window.api.engine('launcherrepair', { launcherExe: cfg.launcherExe });
  if (r && r.ok) { log(r.msg, 'ok'); toast('ROS LAUNCHER REPAIRED · PRESS PLAY'); recordChange('ROS launcher update repaired'); }
  else { log('Repair: ' + ((r && r.msg) || 'failed'), 'err'); toast(((r && r.msg) || 'REPAIR FAILED').toUpperCase(), true); }
  await checkRepair();
}

/* ---------- HOME status: shows at a glance whether the optimizer is really working ---------- */
async function renderStatus() {
  const box = $('#statusRow'); if (!box) return;
  const parts = [];
  if (repair && repair.needed) parts.push(`<span class="bad">ROS launcher update <b>BROKEN</b> <button class="sbtn hot" id="repairBtn">REPAIR LAUNCHER</button></span>`);
  parts.push(cfg.gameExe ? `<span>Game <b>${esc(cfg.edition || 'found')}</b></span>` : `<span class="bad">Game <b>NOT FOUND</b> - press SMART SETUP or choose it in Settings</span>`);
  if (!engineOk) parts.push(`<span class="bad">Engine <b>BLOCKED</b> - boosts can't run, press NEED HELP?</span>`);
  parts.push(cfg.autoMode ? `<span>Auto mode <b>ON</b></span>` : `<span class="warn">Auto mode <b>OFF</b> - boost only when you press PLAY</span>`);
  const lb = window.api.lastBoost ? await window.api.lastBoost() : null;
  if (lb && lb.t) {
    const d = new Date(lb.t * 1000), today = new Date().toDateString() === d.toDateString();
    const n = (cfg.lastBoostSet || '').split(',').filter((x) => x.trim()).length;
    parts.push(`<span>Last boost <b>${today ? 'today' : d.toLocaleDateString()} ${d.toTimeString().slice(0, 5)}</b>${n ? ` · ${n} boosts` : ''}</span>`);
  } else parts.push(`<span class="warn">Not boosted yet - press PLAY</span>`);
  box.innerHTML = parts.join('');
  const rb = $('#repairBtn'); if (rb) rb.addEventListener('click', doRepair);
}

$('#gameSelect').addEventListener('change', (e) => { cfg.gameExe = e.target.value; cfg.gameManual = true; save(); renderGame(); loadSys(); });
$('#launcherSelect').addEventListener('change', (e) => { cfg.launcherExe = e.target.value; cfg.launcherManual = true; save(); renderGame(); });
$('#browseGame').addEventListener('click', async () => { const p = await window.api.pickExe('Choose the game program (ros64.exe)'); if (p) { cfg.gameExe = p; cfg.gameManual = true; save(); renderGame(); loadSys(); } });
$('#browseLauncher').addEventListener('click', async () => { const p = await window.api.pickExe('Choose the game launcher'); if (p) { cfg.launcherExe = p; cfg.launcherManual = true; save(); renderGame(); } });
$('#rescan').addEventListener('click', () => detectGame(true));
$('#openFolder').addEventListener('click', () => cfg.gameExe && window.api.showFile(cfg.gameExe));

/* ---------- system + boost level ---------- */
function setGauge(pct) {
  const arc = 433.5;
  $('#gFill').style.strokeDasharray = `${(arc * pct) / 100} 578`;
  const n = $('#gNum'); const start = +n.textContent || 0; const t0 = performance.now();
  (function step(now) {
    const k = Math.min(1, (now - t0) / 1200); const e = 1 - Math.pow(1 - k, 3);
    n.textContent = Math.round(start + (pct - start) * e);
    if (k < 1) requestAnimationFrame(step);
  })(t0);
  $('#gauge').classList.toggle('full', pct >= 100);
  $('#gLbl').textContent = pct >= 100 ? 'FULLY BOOSTED' : pct >= 50 ? 'BOOST LEVEL' : 'NEEDS BOOST';
}

async function loadSys() {
  const r = await window.api.engine('sysinfo', { gameExe: cfg.gameExe });
  if (!r || r.ok === false) { log('Could not read system info: ' + (r && r.msg), 'err'); return; }
  sys = r; sys.Gpus = asList(sys.Gpus);
  const disc = sys.Gpus.find((g) => g.Discrete);
  const main = disc || sys.Gpus[0];
  const clean = (n) => (n || '').replace(/\(R\)|\(TM\)|NVIDIA |GeForce |Laptop GPU|Graphics/g, '').replace(/\s+/g, ' ').trim();

  // HUD
  $('#hGpu').textContent = main ? clean(main.Name) || main.Name : 'UNKNOWN';
  $('#hGpuTag').textContent = disc ? 'DEDICATED' : 'BUILT-IN';
  setBar('#hGpuBar', disc ? (sys.GpuPrefSet || !sys.Hybrid ? 100 : 55) : 35, !disc);
  const used = Math.max(0, sys.RamGB - sys.RamFreeGB);
  $('#hRam').textContent = `${sys.RamFreeGB} GB FREE`;
  $('#hRamTag').textContent = `${sys.RamGB} GB`;
  setBar('#hRamBar', (used / sys.RamGB) * 100, sys.RamFreeGB < 3);
  const highPlan = /high|ultimate|performance/i.test(sys.PowerPlan || '');
  $('#hPow').textContent = /ultimate/i.test(sys.PowerPlan) ? 'ULTIMATE' : /high/i.test(sys.PowerPlan) ? 'HIGH' : (sys.PowerPlan || 'POWER MODE').toUpperCase();
  $('#hPowTag').textContent = sys.Laptop ? (sys.OnBattery ? 'BATTERY!' : 'PLUGGED') : 'DESKTOP';
  setBar('#hPowBar', sys.OnBattery ? 25 : highPlan ? 100 : 55, sys.OnBattery);
  const hz = Math.max(0, ...sys.Gpus.map((g) => g.Refresh || 0));
  $('#hHz').textContent = hz ? `${hz} HZ` : '—';
  $('#hHzTag').textContent = hz > 60 ? 'HIGH HZ' : 'STANDARD';
  setBar('#hHzBar', hz ? Math.min(100, (hz / 240) * 100) : 0);

  // real boost level = how many boosts are actually active right now
  const checks = [
    { pip: '#pipGpu', on: sys.GpuPrefSet, applies: sys.Hybrid },
    { pip: '#pipPow', on: highPlan, applies: true },
    { pip: '#pipMode', on: sys.GameModeOn, applies: true },
    { pip: '#pipRec', on: !sys.GameDvrOn, applies: true }
  ];
  checks.forEach((c) => { $(c.pip).classList.toggle('on', !!c.on && c.applies); $(c.pip).classList.toggle('na', !c.applies); });
  const ap = checks.filter((c) => c.applies);
  let pct = Math.round((ap.filter((c) => c.on).length / ap.length) * 100);
  if (sys.OnBattery) pct = Math.min(pct, 60);
  setGauge(pct);

  // tips
  tips = [];
  const R = (k, t) => tips.push({ k, t });
  if (sys.Hybrid && disc) R('i', `Two graphics chips found. FAST GPU forces the game onto the ${disc.Name}.`);
  else if (disc) R('good', `Dedicated graphics: ${disc.Name}.`);
  else R('warn', 'Only built-in graphics. Use low graphics and lower resolution in-game.');
  if (sys.Laptop && sys.OnBattery) R('warn', 'On battery - plug in the charger for full speed.');
  else if (sys.Laptop) R('good', 'Set your laptop app (OMEN Gaming Hub, Armoury Crate, Vantage…) to Performance mode.');
  if (sys.RamGB <= 8.5) R('warn', `${sys.RamGB} GB RAM is tight - kill browsers and Discord in BOOST.`);
  else if (sys.RamFreeGB < 3) R('warn', `Only ${sys.RamFreeGB} GB RAM free - kill some apps in BOOST.`);
  if (hz > 60) R('i', `Your screen is ${hz} Hz - set the in-game Frame Rate to the highest option.`);
  if (sys.HybridCpu) R('i', `Your CPU has ${sys.FastThreads} fast P-core threads. FAST CORES ONLY keeps ROS on them.`);
  R('i', 'ROS Reborn launcher: turn on GPU Boost (DXVK) - it takes load off the CPU, the real bottleneck.');
  R('i', 'ROS Reborn launcher: turn off "Show other players\' skins" for more FPS in crowds.');
  R('i', 'ROS is CPU-limited: if GPU usage is low in-game, you can raise graphics quality for free.');
  R('i', 'Low on disk space? CLEAN frees temp files and caches safely.');
  R('i', 'Laggy or rubber-banding? Open NETWORK to watch your ping and jitter live.');
  if (sys.GameDvrOn) R('i', 'Game Bar recording is on - OPTIMIZE turns it off.');
  if (pct >= 100) R('good', 'Fully boosted. Undo anytime in SETTINGS.');
  $('#recs').innerHTML = tips.map((x) => `<li><i class="${x.k}"></i><span>${esc(x.t)}</span></li>`).join('');
  tipIdx = 0; showTip();

  // specs
  const rows = [
    ['WINDOWS', `${sys.Os} (build ${sys.Build})`],
    ['CPU', `${sys.Cpu} · ${sys.Cores}C / ${sys.Threads}T`],
    ...sys.Gpus.map((g, i) => [sys.Gpus.length > 1 ? `GPU ${i + 1}` : 'GPU', `${g.Name} (${g.Discrete ? 'dedicated' : 'built-in'})${g.Refresh ? ' · ' + g.Refresh + ' Hz' : ''}`]),
    ['RAM', `${sys.RamGB} GB · ${sys.RamFreeGB} GB free`],
    ['TYPE', sys.Laptop ? `Laptop · ${sys.OnBattery ? 'on battery' : 'plugged in'}` : 'Desktop'],
    ['POWER', sys.PowerPlan || 'Windows power mode'],
    ['GAME MODE', sys.GameModeOn ? 'On' : 'Off'],
    ['RECORDING', sys.GameDvrOn ? 'On' : 'Off']
  ];
  $('#specs').innerHTML = rows.map(([k, v]) => `<div class="spec"><span>${esc(k)}</span><div>${esc(v)}</div></div>`).join('');
  renderToggles();
}
function showTip() {
  if (!tips.length) return;
  const el = $('#ticker'); el.style.opacity = 0;
  setTimeout(() => { el.textContent = tips[tipIdx % tips.length].t; el.style.opacity = 1; tipIdx++; }, 300);
}
setInterval(showTip, 6000);
$('#refreshSys').addEventListener('click', loadSys);


/* ---------- ROS Reborn launcher settings: pick the best for this device ---------- */
const LROWS = [
  { k: 'gpuBoost', name: 'GPU BOOST (DXVK)', desc: 'Draws the game through Vulkan. Takes load off the CPU, the main ROS bottleneck.', type: 'bool' },
  { k: 'fpsCap', name: 'FPS CAP', desc: 'Frame limit the game holds. Match monitor = your screen refresh rate.', type: 'cap' },
  { k: 'fpsBoost', name: 'FPS BOOST', desc: 'Frame pacing and simpler cosmetic extras.', type: 'bool' },
  { k: 'smoothTimer', name: '1 MS WINDOWS TIMER', desc: 'Evens out frame timing (part of Smooth mode).', type: 'bool' },
  { k: 'smoothPriority', name: 'ABOVE NORMAL PRIORITY', desc: 'Game ahead of background apps (part of Smooth mode).', type: 'bool' },
  { k: 'showOtherSkins', name: "OTHER PLAYERS' SKINS", desc: 'Off = plain outfits on others in YOUR view only. Big FPS gain in crowds.', type: 'bool' }
];
const CAPS = [[0, 'Off'], [60, '60'], [90, '90'], [120, '120'], [144, '144'], [240, '240'], [360, '360'], ['monitor', 'Match monitor'], ['unlimited', 'Unlimited']];
const capLabel = (v) => (CAPS.find((c) => String(c[0]) === String(v)) || [0, v ?? '—'])[1];
let lcur = null, lpend = {}, lprof = 'best';

function deviceTier() {
  if (!sys) return { tier: 'MID', why: '' };
  const disc = sys.Gpus.find((g) => g.Discrete);
  const t = sys.Threads || 4, ram = sys.RamGB || 8;
  if (disc && ram >= 15 && t >= 12) return { tier: 'HIGH-END', why: `${disc.Name.replace(/NVIDIA |GeForce |\(R\)|\(TM\)/g, '')}, ${t} threads, ${ram} GB RAM. Plenty of power: keep visuals, uncap to your screen.` };
  if (disc || (ram >= 8 && t >= 8)) return { tier: 'MID-RANGE', why: `${disc ? disc.Name.replace(/NVIDIA |GeForce |\(R\)|\(TM\)/g, '') : 'Built-in graphics'}, ${t} threads, ${ram} GB RAM. Trim the heavy extras for steady FPS.` };
  return { tier: 'LOW-END', why: `Built-in graphics, ${t} threads, ${ram} GB RAM. A steady 60 FPS cap and no extras feels smoothest.` };
}
function recommendLauncher(profile) {
  const { tier } = deviceTier();
  const disc = sys && sys.Gpus.find((g) => g.Discrete);
  const hz = sys ? Math.max(0, ...sys.Gpus.map((g) => g.Refresh || 0)) : 60;
  const failed = lcur && Number(lcur.gpuBoostFailures) > 0;
  const r = { fpsBoost: true, smoothTimer: true, smoothPriority: true };
  // DXVK only on a dedicated NVIDIA/AMD card that hasn't crashed with it; otherwise keep what the player has
  r.gpuBoost = failed || cfg.noAutoDxvk ? false : disc && /nvidia|geforce|radeon/i.test(disc.Name) ? true : !!(lcur && lcur.gpuBoost);
  if (tier === 'HIGH-END') { r.fpsCap = 'monitor'; r.showOtherSkins = true; }
  else if (tier === 'MID-RANGE') { r.fpsCap = hz >= 144 ? 144 : 'monitor'; r.showOtherSkins = false; }
  else { r.fpsCap = 60; r.showOtherSkins = false; }
  if (profile === 'comp') { r.showOtherSkins = false; if (tier !== 'LOW-END') r.fpsCap = 'monitor'; }
  return r;
}
function curVal(k) { if (!lcur) return null; if (k === 'showOtherSkins') return lcur[k] !== false; return lcur[k]; }
function renderLauncher() {
  const box = $('#lRows');
  $$('#page-launcher .preset').forEach((b) => b.classList.toggle('sel', b.dataset.lprof === lprof));
  const dt = deviceTier(); $('#lTier').textContent = dt.tier; $('#lWhy').textContent = dt.why;
  if (!lcur || !lcur.found) {
    box.innerHTML = `<div class="muted">ROS Reborn launcher settings not found. This tab works with the ROS Reborn launcher - open it once, then press RELOAD here.</div>`;
    $('#lState').textContent = 'NOT FOUND'; $('#lApply').disabled = true; return;
  }
  $('#lApply').disabled = false;
  const rec = recommendLauncher(lprof);
  let diffs = 0;
  box.innerHTML = '';
  for (const row of LROWS) {
    const cur = curVal(row.k), pend = lpend[row.k];
    const diff = String(cur) !== String(pend); if (diff) diffs++;
    const isRec = String(pend) === String(rec[row.k]);
    const el = document.createElement('div');
    el.className = 'lrow' + (diff ? ' diff' : '');
    const curTxt = row.type === 'cap' ? capLabel(cur) : cur ? 'ON' : 'OFF';
    el.innerHTML = `<div><div class="ln">${row.name}${isRec ? '<span class="rec">BEST</span>' : ''}</div><div class="ld">${esc(row.desc)}</div></div><div class="lcur">NOW<b>${esc(curTxt)}</b></div><div class="lctl"></div>`;
    const ctl = el.querySelector('.lctl');
    if (row.type === 'bool') {
      const sw = document.createElement('div'); sw.className = 'lsw' + (pend ? ' on' : '');
      sw.addEventListener('click', () => { lpend[row.k] = !lpend[row.k]; renderLauncher(); });
      ctl.appendChild(sw);
    } else {
      const sel = document.createElement('select');
      sel.innerHTML = CAPS.map(([v, l]) => `<option value="${v}" ${String(v) === String(pend) ? 'selected' : ''}>${l}</option>`).join('');
      sel.addEventListener('change', () => { const v = sel.value; lpend[row.k] = /^\d+$/.test(v) ? +v : v; renderLauncher(); });
      ctl.appendChild(sel);
    }
    box.appendChild(el);
  }
  $('#lState').textContent = diffs ? `${diffs} TO CHANGE` : 'ALL SET';
  $('#lState').className = 'fovstate' + (diffs ? '' : ' on');
  $('#lApply').textContent = diffs ? `APPLY ${diffs} CHANGE${diffs > 1 ? 'S' : ''}` : 'APPLIED ✓';
}
async function loadLauncher() {
  lcur = await window.api.engine('launcherget');
  if (!sys) await loadSys();
  lpend = { ...recommendLauncher(lprof) };
  renderLauncher();
  loadDxvk(); loadGfx(); loadSmooth(); loadNv();
}

/* ---------- DXVK tuning ---------- */
let dx = null;
function capNum() {
  if (cfg.smoothCap > 0) return cfg.smoothCap;
  const v = lcur && lcur.found ? lcur.fpsCap : 'monitor';
  if (v === 'monitor') return sys ? Math.max(60, ...sys.Gpus.map((g) => g.Refresh || 0)) : 144;
  return /^\d+$/.test(String(v)) ? +v : 0;
}
async function loadDxvk() {
  if (!cfg.gameExe) { $('#dxInfo').textContent = 'Game not found.'; return; }
  dx = await window.api.engine('dxvkget', { gameExe: cfg.gameExe });
  const st = $('#dxState'), info = $('#dxInfo');
  if (!dx || !dx.found) { st.textContent = '—'; info.textContent = 'Game folder not found.'; return; }
  const boost = lcur && lcur.found ? !!lcur.gpuBoost : dx.dll;
  $('#dxHud').checked = dx.ours ? !!dx.hud : !!cfg.dxHud;
  if (dx.ours) { st.textContent = 'TUNED'; st.className = 'fovstate on'; }
  else { st.textContent = dx.exists ? 'NOT TUNED' : 'DEFAULT'; st.className = 'fovstate'; }
  info.innerHTML = [
    boost ? 'GPU Boost (DXVK) is <b>on</b> in the launcher.' : 'GPU Boost (DXVK) is <b>off</b> - this only takes effect when you turn it on in LAUNCHER (needs a dedicated graphics card).',
    dx.ours ? `Optimizer config active · cap ${dx.cap ? dx.cap + ' FPS' : 'off'}${dx.hud ? ' · FPS counter on' : ''}.` : dx.by ? `Current config made by: ${esc(dx.by)}.` : dx.exists ? 'Current config: the launcher default.' : 'No DXVK config yet.',
  ].join(' ');
  $('#dxRestore').style.display = dx.ours || dx.backup ? '' : 'none';
}
async function applyDxvk(quiet) {
  const r = await window.api.engine('dxvkset', { gameExe: cfg.gameExe, cap: capNum(), hud: $('#dxHud').checked });
  if (r && r.ok) { cfg.dxHud = $('#dxHud').checked; save(); recordChange('DXVK tuned' + (cfg.dxHud ? ' + FPS counter' : '')); log(r.msg, 'ok'); if (!quiet) toast('DXVK TUNED'); }
  else if (!quiet) { log('DXVK: ' + ((r && r.msg) || 'failed'), 'err'); toast(((r && r.msg) || 'DXVK FAILED').toUpperCase(), true); }
  loadDxvk();
}
$('#dxApply').addEventListener('click', () => applyDxvk(false));
$('#dxHud').addEventListener('change', () => { if (dx && dx.ours) applyDxvk(true); });
$('#dxRestore').addEventListener('click', async () => {
  const r = await window.api.engine('dxvkrestore', { gameExe: cfg.gameExe });
  if (r && r.ok) { recordChange('DXVK config restored'); log(r.msg, 'ok'); toast('DXVK CONFIG RESTORED'); } else toast(((r && r.msg) || 'COULD NOT RESTORE').toUpperCase(), true);
  loadDxvk();
});


/* ---------- Smooth FPS cap (from the player's own matches) ---------- */
const CAP_STEPS = [30, 40, 45, 50, 60, 72, 75, 90, 100, 120, 144, 165, 180, 240];
const LAUNCHER_CAPS = [60, 90, 120, 144, 240, 360];
let smooth = null;
async function smoothCalc() {
  if (!cfg.gameExe || !window.api.matchReport) return null;
  const m = await window.api.matchReport(cfg.gameExe);
  const perf = asList(m && m.matches).filter((x) => x.hasPerf && x.fps > 0).slice(0, 8);
  if (perf.length < 2) return { enough: false, n: perf.length };
  const fps = perf.map((x) => x.fps).sort((a, b) => a - b), med = fps[Math.floor(fps.length / 2)];
  const lows = perf.map((x) => x.low1 || 0).filter((x) => x > 0).sort((a, b) => a - b), lowMed = lows.length ? lows[Math.floor(lows.length / 2)] : 0;
  const hz = sys ? Math.max(60, ...sys.Gpus.map((g) => g.Refresh || 0)) : 240;
  const want = Math.min(med * 0.9, hz);
  const cap = CAP_STEPS.filter((c) => c <= want).pop() || 30;
  return { enough: true, n: perf.length, med: Math.round(med), low: Math.round(lowMed), cap, driving: perf.every((x) => x.perfSrc === 'driving') };
}
async function loadSmooth() {
  smooth = await smoothCalc();
  const st = $('#capState'), info = $('#capInfo');
  if (!smooth || !smooth.enough) {
    info.textContent = `Play ${2 - ((smooth && smooth.n) || 0)} more match${(smooth && smooth.n) === 1 ? '' : 'es'} with some driving - newer ROS only records its frame rate in vehicles, so that is what the optimizer measures.`;
    st.textContent = 'NEEDS MATCHES'; st.className = 'fovstate'; $('#capApply').disabled = true; return;
  }
  $('#capApply').disabled = false;
  info.innerHTML = `In your last ${smooth.n} matches ROS ran at about <b>${smooth.med} FPS</b>${smooth.low ? ` (worst moments ${smooth.low})` : ''}${smooth.driving ? ' while driving' : ''}. A steady <b>${smooth.cap}</b> will feel smoother than jumping around.`;
  st.textContent = cfg.smoothCap ? `ON · ${cfg.smoothCap}` : 'OFF'; st.className = 'fovstate' + (cfg.smoothCap ? ' on' : '');
}
async function applySmooth(quiet) {
  if (!smooth || !smooth.enough) return false;
  const cap = smooth.cap, tuned = dx && dx.ours;
  // with our DXVK config the exact cap goes into DXVK and the launcher cap stays out of the way;
  // without it, the closest launcher cap that is not above the target
  const lc = tuned ? LAUNCHER_CAPS.find((c) => c >= cap) || 'unlimited' : LAUNCHER_CAPS.filter((c) => c <= cap).pop() || 60;
  if (lcur && lcur.found) await applyLauncher({ fpsCap: lc }, true);
  cfg.smoothCap = tuned ? cap : lc; save();
  if (tuned) await applyDxvk(true);
  recordChange(`Smooth FPS cap ${cfg.smoothCap}`);
  log(`Smooth FPS cap: ${cfg.smoothCap} (your PC holds about ${smooth.med}).`, 'ok');
  if (!quiet) toast(`SMOOTH CAP ${cfg.smoothCap} FPS`);
  loadSmooth(); return true;
}
$('#capApply').addEventListener('click', () => applySmooth(false));
$('#capOff').addEventListener('click', async () => {
  cfg.smoothCap = 0; save();
  const v = recommendLauncher(cfg.lprof || 'best');
  if (lcur && lcur.found) await applyLauncher({ fpsCap: v.fpsCap }, true);
  if (dx && dx.ours) await applyDxvk(true);
  toast('NORMAL FPS CAP'); loadSmooth();
});

/* ---------- NVIDIA profile (helper process, time-limited) ---------- */
const hasNvidia = () => !!(sys && sys.Gpus.some((g) => /nvidia|geforce|rtx|gtx/i.test(g.Name)));
let nv = null;
async function loadNv() {
  const st = $('#nvState'), info = $('#nvInfo');
  if (!hasNvidia()) { st.textContent = 'NOT NEEDED'; info.textContent = 'No NVIDIA graphics card in this PC - nothing to do here.'; $('#nvApply').disabled = true; $('#nvRestore').style.display = 'none'; return; }
  if (!window.api.nvidia || !cfg.gameExe) return;
  info.textContent = 'Asking the NVIDIA driver…';
  nv = await window.api.nvidia('status', cfg.gameExe);
  if (!nv || !nv.ok) {
    st.textContent = 'UNAVAILABLE'; st.className = 'fovstate';
    info.textContent = `The NVIDIA driver didn't answer, so this was skipped and nothing was changed. Updating the NVIDIA driver usually fixes it.`;
    if (nv && nv.msg) window.api.log && window.api.log('WARN', 'nvidia status: ' + nv.msg);
    $('#nvApply').disabled = true; $('#nvRestore').style.display = 'none'; return;
  }
  $('#nvApply').disabled = !!nv.applied;
  $('#nvRestore').style.display = nv.ours ? '' : 'none';
  st.textContent = nv.applied ? 'SET' : 'NOT SET'; st.className = 'fovstate' + (nv.applied ? ' on' : '');
  info.textContent = nv.applied ? `ROS uses its own driver settings${nv.profile ? ' (profile "' + nv.profile + '")' : ''}: full GPU speed + threaded optimization.` : nv.found ? `ROS has an NVIDIA profile${nv.profile ? ' ("' + nv.profile + '")' : ''} but with default settings.` : 'ROS has no NVIDIA profile yet - the optimizer will make one just for ros64.exe.';
}
async function nvRun(mode) {
  $('#nvApply').disabled = true; $('#nvInfo').textContent = mode === 'apply' ? 'Setting the NVIDIA profile - allow the admin prompt…' : 'Restoring…';
  const r = await window.api.nvidia(mode, cfg.gameExe);
  if (r && r.ok) { recordChange(mode === 'apply' ? 'NVIDIA profile for ROS set' : 'NVIDIA profile restored'); log(mode === 'apply' ? 'NVIDIA profile set for ROS: full GPU speed + threaded optimization.' : 'NVIDIA driver settings for ROS restored.', 'ok'); toast(mode === 'apply' ? 'NVIDIA PROFILE SET' : 'NVIDIA RESTORED'); }
  else { log('NVIDIA: ' + ((r && r.msg) || 'failed') + '. Nothing was changed.', 'warn'); toast('NVIDIA: ' + ((r && r.msg) || 'FAILED').toUpperCase(), true); }
  loadNv();
}
$('#nvApply').addEventListener('click', () => nvRun('apply'));
$('#nvRestore').addEventListener('click', () => nvRun('restore'));

/* ---------- in-game graphics: Max FPS preset ---------- */
const GFX = [['GRAPHIC_LEVEL', 'Quality', (v) => ['LOWEST', 'LOW', 'MEDIUM', 'HIGH', 'ULTRA'][v] || v, (v) => v === 0],
  ['CSM_LEVEL', 'Shadows', (v) => (v ? 'LEVEL ' + v : 'OFF'), (v) => !v], ['IS_MSAA_ON', 'Anti-aliasing', (v) => (v ? 'ON' : 'OFF'), (v) => !v],
  ['USE_NEXT_GEN_BAKE', 'HD lighting', (v) => (v ? 'ON' : 'OFF'), (v) => !v], ['FRAME_RATE_LEVEL', 'Frame rate', (v) => 'LEVEL ' + v, (v) => v >= 3],
  ['AOI_8K_LEVEL', 'Player view distance', (v) => 'LEVEL ' + v + ' (kept)', () => false]];
async function loadGfx() {
  if (!cfg.gameExe) return;
  const g = await window.api.engine('gfxget', { gameExe: cfg.gameExe });
  const box = $('#gfxRows'), st = $('#gfxState');
  if (!g || !g.found) { box.innerHTML = '<div class="muted">Graphics settings not found - start ROS once.</div>'; st.textContent = '—'; $('#gfxApply').disabled = true; return; }
  $('#gfxApply').disabled = false;
  box.innerHTML = GFX.filter(([k]) => g[k] !== undefined).map(([k, n, f, lo]) => `<div><span>${n}</span><b class="${lo(g[k]) ? 'lo' : ''}">${esc(String(f(g[k])))}</b></div>`).join('');
  st.textContent = g.maxed ? 'MAX FPS' : 'CAN GO FASTER'; st.className = 'fovstate' + (g.maxed ? ' on' : '');
}
$('#gfxApply').addEventListener('click', async () => {
  const r = await window.api.engine('fpspreset', { gameExe: cfg.gameExe });
  if (r && r.ok) { recordChange('In-game graphics: Max FPS preset'); log(r.msg, 'ok'); toast('MAX FPS PRESET APPLIED'); }
  else { log('Max FPS preset: ' + ((r && r.msg) || 'failed'), 'err'); toast(((r && r.msg) || 'FAILED').toUpperCase(), true); }
  loadGfx();
});
$('#gfxUndo').addEventListener('click', async () => {
  const r = await window.api.engine('profilerestore', { gameExe: cfg.gameExe });
  if (r && r.ok) { recordChange('In-game graphics restored'); log(r.msg, 'ok'); toast('OLD GRAPHICS BACK'); } else toast(((r && r.msg) || 'NOTHING TO UNDO').toUpperCase(), true);
  loadGfx();
});
$$('#page-launcher .preset').forEach((b) => b.addEventListener('click', () => { lprof = b.dataset.lprof; cfg.lprof = lprof; save(); lpend = { ...recommendLauncher(lprof) }; renderLauncher(); }));
async function applyLauncher(values, quiet) {
  const diffs = lcur && lcur.found ? LROWS.filter((row) => values[row.k] !== undefined && String(curVal(row.k)) !== String(values[row.k])) : [];
  const r = await window.api.engine('launcherset', { values });
  if (r && r.ok && diffs.length) recordChange('Launcher: ' + diffs.map((row) => `${row.name.toLowerCase()} ${row.type === 'cap' ? capLabel(values[row.k]) : values[row.k] ? 'on' : 'off'}`).join(', '));
  if (r && r.ok) { log(r.msg, 'ok'); if (!quiet) toast(r.msg.toUpperCase()); lcur = await window.api.engine('launcherget'); renderLauncher(); if (dx && dx.ours && dx.cap !== capNum()) applyDxvk(true); }
  else { log('Launcher: ' + (r && r.msg), 'err'); if (!quiet) toast((r && r.msg) || 'Could not save launcher settings', true); }
  return r && r.ok;
}
$('#lApply').addEventListener('click', () => { if (String(lpend.fpsCap) !== String(cfg.smoothCap)) cfg.smoothCap = 0; });
$('#lApply').addEventListener('click', async () => { setBusy(true, 'Saving'); await applyLauncher(lpend); setBusy(false, 'Ready'); });
$('#lRestore').addEventListener('click', async () => {
  const r = await window.api.engine('launcherrestore');
  if (r && r.ok) { toast(r.msg.toUpperCase()); log(r.msg, 'ok'); loadLauncher(); } else toast((r && r.msg) || 'Failed', true);
});
$('#optAutoLauncher').addEventListener('change', (e) => { cfg.autoLauncher = e.target.checked; save(); });


/* ---------- network: live ping + jitter to the game server ---------- */
let netInfo = null; let pings = []; let pingBusy = false;
async function loadNet() {
  const r = await window.api.engine('netinfo');
  if (!r || r.ok === false) return;
  netInfo = r; netInfo.Adapters = asList(r.Adapters); netInfo.Downloaders = asList(r.Downloaders);
  const sv = netInfo.Server;
  $('#netServer').textContent = sv ? `${sv.Name} (${sv.Host})` : 'game server not found';
  const w = netInfo.Wifi;
  $('#netType').textContent = netInfo.OnCable ? 'LAN CABLE' : netInfo.OnWifi ? 'WI-FI' : 'UNKNOWN';
  const rows = [];
  if (w) rows.push(['NETWORK', w.Ssid || '—'], ['BAND', w.Band || '—'], ['SIGNAL', w.Signal != null ? w.Signal + '%' : '—'], ['WI-FI TYPE', w.Radio || '—']);
  netInfo.Adapters.forEach((a) => rows.push([a.Wifi ? 'ADAPTER' : 'CABLE', `${a.Desc} · ${a.Speed}`]));
  rows.push(['WI-FI POWER', netInfo.WifiPowerAc === 0 ? 'Full power' : netInfo.WifiPowerAc == null ? '—' : 'Power saving']);
  $('#netSpecs').innerHTML = rows.map(([k, v]) => `<div class="spec"><span>${esc(k)}</span><div>${esc(v)}</div></div>`).join('');
  const T = [];
  if (netInfo.OnWifi && !netInfo.OnCable) T.push(['warn', 'You are on Wi-Fi. A LAN cable is the #1 fix for jitter - it removes most spikes.']);
  if (w && /2\.4/.test(w.Band || '')) T.push(['warn', 'Wi-Fi is on 2.4 GHz (crowded, more jitter). Connect to your router\'s 5 GHz network if it has one.']);
  if (w && w.Signal != null && w.Signal < 70) T.push(['warn', `Wi-Fi signal is ${w.Signal}%. Move closer to the router or remove walls between.`]);
  if (netInfo.OnWifi && netInfo.WifiPowerAc !== 0) T.push(['i', 'Wi-Fi power saving is on. FIX JITTER turns it off.']);
  if (netInfo.Downloaders.length) T.push(['warn', 'Using bandwidth now: ' + netInfo.Downloaders.join(', ') + '. FIX JITTER pauses them.']);
  T.push(['i', 'Someone streaming or downloading on the same Wi-Fi also causes spikes.']);
  if (!T.some((x) => x[0] === 'warn')) T.unshift(['good', 'Connection setup looks good.']);
  $('#netTips').innerHTML = T.map(([k, t]) => `<li><i class="${k}"></i><span>${esc(t)}</span></li>`).join('');
  renderToggles();
}
function pingStats() {
  const last = pings.slice(-60);
  const ok = last.filter((p) => p != null);
  if (!ok.length) return null;
  const avg = ok.reduce((a, b) => a + b, 0) / ok.length;
  const diffs = []; for (let i = 1; i < last.length; i++) if (last[i] != null && last[i - 1] != null) diffs.push(Math.abs(last[i] - last[i - 1]));
  const jit = diffs.length ? diffs.reduce((a, b) => a + b, 0) / diffs.length : 0;
  const min = Math.min(...ok);
  return { now: last[last.length - 1], avg, jit, spikes: ok.filter((p) => p > min + 50).length, loss: ((last.length - ok.length) / last.length) * 100, n: last.length };
}
function drawPing() {
  const c = $('#pingChart'); if (!c || !c.offsetWidth) return;
  const dpr = window.devicePixelRatio || 1, W = c.offsetWidth, H = c.offsetHeight;
  c.width = W * dpr; c.height = H * dpr; const x = c.getContext('2d'); x.setTransform(dpr, 0, 0, dpr, 0, 0);
  const data = pings.slice(-120); const ok = data.filter((p) => p != null);
  const top = Math.max(100, ...ok) * 1.15;
  x.font = '10px Bahnschrift, Segoe UI'; x.fillStyle = '#5d6476'; x.strokeStyle = 'rgba(255,255,255,.06)';
  for (const v of [50, 100, 150, 200, 300].filter((v) => v < top)) { const y = H - (v / top) * H; x.beginPath(); x.moveTo(0, y); x.lineTo(W, y); x.stroke(); x.fillText(v + ' ms', 4, y - 3); }
  if (data.length < 2) return;
  const step = W / 119, off = W - (data.length - 1) * step;
  const g = x.createLinearGradient(0, 0, 0, H); g.addColorStop(0, 'rgba(255,170,30,.35)'); g.addColorStop(1, 'rgba(255,170,30,0)');
  x.beginPath(); let started = false;
  data.forEach((p, i) => { if (p == null) return; const X = off + i * step, Y = H - (p / top) * H; started ? x.lineTo(X, Y) : (x.moveTo(X, Y), started = true); });
  x.strokeStyle = '#ffc21f'; x.lineWidth = 2; x.shadowColor = 'rgba(255,170,30,.8)'; x.shadowBlur = 8; x.stroke(); x.shadowBlur = 0;
  x.lineTo(W, H); x.lineTo(off, H); x.closePath(); x.fillStyle = g; x.fill();
  data.forEach((p, i) => { if (p == null) { x.fillStyle = '#ff3b3b'; x.fillRect(off + i * step - 1, 0, 2, H); } });
}
async function pingTick() {
  if (pingBusy || !netInfo || !netInfo.Server || !window.api.ping) return;
  pingBusy = true;
  const r = await window.api.ping(netInfo.Server.Host, netInfo.Server.Port);
  pingBusy = false;
  pings.push(r && r.ms != null ? Math.round(r.ms) : null); if (pings.length > 600) pings.shift();
  const st = pingStats(); if (!st) { $('#stripPing').querySelector('b').textContent = '--'; return; }
  const cls = (v, a, b) => (v <= a ? 'ok' : v <= b ? 'mid' : 'bad');
  $('#stripPing').querySelector('b').textContent = st.now != null ? st.now : 'LOST';
  if (!$('#page-network').classList.contains('active')) return;
  const set = (id, v, c) => { const el = $(id); el.textContent = v; el.className = c || ''; };
  set('#nNow', st.now != null ? st.now + ' ms' : 'LOST', st.now != null ? cls(st.now, 60, 100) : 'bad');
  set('#nAvg', Math.round(st.avg) + ' ms', cls(st.avg, 60, 100));
  set('#nJit', st.jit.toFixed(1) + ' ms', cls(st.jit, 5, 15));
  set('#nSpk', String(st.spikes), st.spikes ? (st.spikes > 3 ? 'bad' : 'mid') : 'ok');
  set('#nLoss', st.loss.toFixed(0) + '%', st.loss ? 'bad' : 'ok');
  const grade = st.n < 10 ? 'MEASURING…' : st.jit < 5 && !st.loss ? 'GREAT' : st.jit < 15 && st.loss < 2 ? 'OK' : 'JITTERY';
  $('#netGrade').textContent = grade; $('#netGrade').className = 'fovstate' + (grade === 'GREAT' ? ' on' : grade === 'JITTERY' ? ' bad' : '');
  drawPing();
}
setInterval(pingTick, 1000);
$('#netRefresh').addEventListener('click', loadNet);
$('#netFix').addEventListener('click', async () => {
  setBusy(true, 'Fixing jitter');
  const r = await window.api.engine('optimize', { gameExe: cfg.gameExe, wifi: !!(netInfo && netInfo.OnWifi), downloaders: true });
  setBusy(false, 'Ready');
  if (r && r.ok) { (r.log || []).forEach((l) => log(l, 'ok')); toast('JITTER FIXES APPLIED'); recordChange('Fix Jitter (Wi-Fi full power + downloaders paused)'); pings = []; loadNet(); }
  else toast((r && r.msg) || 'Failed', true);
});


/* ---------- CLEAN: free up space ---------- */
let cleanScan = null; const cleanSel = new Set(['temp', 'shader', 'dumps', 'roslogs']);
const fmtMB = (mb) => (mb >= 1024 ? (mb / 1024).toFixed(1) + ' GB' : Math.round(mb) + ' MB');
const BIG_TIPS = {
  docker: 'Docker\'s virtual disk only grows. In a terminal: <code>docker system df</code>, then <code>docker builder prune -a</code> and <code>docker image prune -a</code> (keeps your volumes). Then quit Docker, run <code>wsl --shutdown</code> and compact the disk with diskpart (<code>compact vdisk</code>). Back up project databases first.',
  mapprofiles: 'An extra copy of the game the ROS Reborn launcher keeps for old maps. Ask the launcher devs before deleting.',
  hiber: 'Used for hibernation / Fast Startup. Run <code>powercfg /h off</code> in an admin terminal to remove it if you never hibernate.',
  android: 'Android Studio emulator images. Remove unused ones in Android Studio > Device Manager / SDK Manager.',
  downloads: 'Old installers and zips you already used. Sort by size and delete what you don\'t need.'
};
async function loadClean() {
  $('#cleanList').innerHTML = '<div class="muted">Scanning…</div>'; $('#bigList').innerHTML = '';
  const r = await window.api.engine('cleanscan', { gameExe: cfg.gameExe });
  if (!r || r.ok === false) { $('#cleanList').innerHTML = `<div class="muted">${esc((r && r.msg) || 'Scan failed')}</div>`; return; }
  cleanScan = r; r.items = asList(r.items); r.big = asList(r.big);
  const used = r.totalGB - r.freeGB, pct = r.totalGB ? (used / r.totalGB) * 100 : 0;
  $('#diskFill').style.width = pct + '%'; $('#diskFill').classList.toggle('full', r.freeGB < 20);
  $('#diskFree').textContent = r.freeGB + ' GB'; $('#diskTotal').textContent = r.totalGB + ' GB';
  $('#diskState').textContent = r.freeGB < 10 ? 'ALMOST FULL' : r.freeGB < 25 ? 'GETTING FULL' : 'OK';
  $('#diskState').className = 'fovstate' + (r.freeGB < 10 ? ' bad' : r.freeGB >= 25 ? ' on' : '');
  renderClean();
  $('#bigList').innerHTML = r.big.filter((b) => b.mb > 500).map((b) => `<div class="bigitem"><div class="bn">${esc(b.name)}<b>${fmtMB(b.mb)}</b></div><div class="bt">${BIG_TIPS[b.kind] || ''}</div></div>`).join('') || '<div class="muted">Nothing unusually big found.</div>';
}
function renderClean() {
  const box = $('#cleanList'); box.innerHTML = '';
  let total = 0;
  for (const it of cleanScan.items) {
    const on = cleanSel.has(it.id); if (on) total += it.mb;
    const el = document.createElement('div');
    el.className = 'citem' + (on ? ' on' : '');
    el.innerHTML = `<span class="x"></span><div><div class="cn">${esc(it.name)}</div><div class="cd">${esc(it.desc)}</div></div><div class="cm">${fmtMB(it.mb)}</div>`;
    el.addEventListener('click', () => { cleanSel.has(it.id) ? cleanSel.delete(it.id) : cleanSel.add(it.id); renderClean(); });
    box.appendChild(el);
  }
  $('#cleanRun').textContent = total > 1 ? `CLEAN ${fmtMB(total)}` : 'NOTHING TO CLEAN';
}
$('#cleanRescan').addEventListener('click', loadClean);
$('#cleanRun').addEventListener('click', async () => {
  if (!cleanSel.size) return;
  setBusy(true, 'Cleaning');
  const r = await window.api.engine('cleanrun', { ids: [...cleanSel], gameExe: cfg.gameExe });
  setBusy(false, 'Ready');
  if (r && r.ok) { asList(r.log).forEach((l) => log(l, 'ok')); toast(`FREED ${fmtMB(r.freedMB || 0)}`); loadClean(); }
  else toast((r && r.msg) || 'Cleaning failed', true);
});


/* ---------- change timeline, before/after, suggestions ---------- */
function recordChange(what) {
  cfg.changes = (cfg.changes || []).filter((c) => c.what !== what || Date.now() / 1000 - c.t > 3600);
  cfg.changes.push({ t: Math.round(Date.now() / 1000), what });
  if (cfg.changes.length > 40) cfg.changes = cfg.changes.slice(-40);
  save();
}
function changeTimeline(crashInfo) {
  const ev = [...(cfg.changes || [])];
  asList(crashInfo && crashInfo.dxvk).forEach((d) => ev.push({ t: d.unix, what: d.on ? 'GPU Boost (DXVK) turned on' : 'GPU Boost (DXVK) turned off' }));
  return ev.sort((a, b) => b.t - a.t);
}
function avgOf(ms, k) { const v = ms.map((m) => m[k]).filter((x) => x != null && !isNaN(x)); return v.length ? v.reduce((a, b) => a + b, 0) / v.length : null; }
function renderBench(ms) {
  const box = $('#benchBox'), st = $('#benchState');
  const off = ms.filter((m) => m.boost === 'off').slice(0, 5), on = ms.filter((m) => m.boost === 'on').slice(0, 5);
  const steps = `<ol class="bench-steps"><li>Press <b>UNDO</b> in BOOST and play a match (boost off)${off.length ? ' ✓' : ''}.</li><li>Press <b>BOOST</b> (or turn on Auto mode) and play a match${on.length ? ' ✓' : ''}.</li><li>Come back here: the optimizer compares them. Same map and time of day gives the fairest result.</li></ol>`;
  if (!off.length || !on.length) {
    st.textContent = `${off.length} OFF · ${on.length} ON`; st.className = 'fovstate';
    box.innerHTML = `<div class="muted">Prove the boost works on your PC with 2 matches:</div>${steps}`;
    return;
  }
  const perf = off.some((m) => m.hasPerf) && on.some((m) => m.hasPerf);
  const rows = [];
  if (perf) rows.push(['AVG FPS', 'fps', '', false], ['1% LOW FPS', 'low1', '', false], ['STUTTERS / MATCH', 'stutters', '', true]);
  rows.push(['AVG PING', 'pingAvg', ' ms', true], ['JITTER', 'jitter', ' ms', true], ['SPIKES / MATCH', 'spikes', '', true]);
  let score = 0, counted = 0;
  const html = rows.map(([label, k, unit, lowerBetter]) => {
    const b = avgOf(off.filter((m) => k === 'fps' || k === 'low1' || k === 'stutters' ? m.hasPerf : true), k), a = avgOf(on.filter((m) => k === 'fps' || k === 'low1' || k === 'stutters' ? m.hasPerf : true), k);
    if (b == null || a == null) return '';
    const d = a - b, rel = b ? Math.abs(d) / Math.abs(b) : 0, good = lowerBetter ? d < 0 : d > 0, fmt = (v) => (Math.abs(v) >= 10 ? Math.round(v) : v.toFixed(1));
    if (rel >= 0.05) { score += good ? 1 : -1; } counted++;
    const pct = b ? ` (${d > 0 ? '+' : ''}${Math.round((d / b) * 100)}%)` : '';
    return `<div class="cmprow"><span>${label}</span><b>${fmt(b)}${unit}</b><b>${fmt(a)}${unit}</b><em class="${rel < 0.05 ? '' : good ? 'good' : 'bad'}">${d > 0 ? '+' : ''}${fmt(d)}${pct}</em></div>`;
  }).join('');
  const few = off.length < 2 || on.length < 2;
  const verdict = score >= 2 ? ['good', 'The boost is helping on this PC.'] : score <= -2 ? ['bad', 'Boost on was worse. Try the SAFE preset, or turn off one switch at a time to find the one that hurts.'] : ['', 'No clear difference yet - ROS is mostly limited by its own engine. Play a few more matches for a fairer picture.'];
  st.textContent = verdict[0] === 'good' ? 'BOOST HELPS' : verdict[0] === 'bad' ? 'CHECK SETTINGS' : 'NO CLEAR CHANGE';
  st.className = 'fovstate' + (verdict[0] === 'good' ? ' on' : verdict[0] === 'bad' ? ' bad' : '');
  box.innerHTML = `<div class="cmprow cmphead"><span>${off.length} OFF · ${on.length} ON (last 5 each)</span><span>BOOST OFF</span><span>BOOST ON</span><span>CHANGE</span></div>${html}
    <div class="bench-verdict ${verdict[0]}">${verdict[1]}${few ? ' Only 1 match on one side - one more each makes it more reliable.' : ''}${perf ? (off.concat(on).some((m) => m.perfSrc === 'driving') ? ' FPS is measured while driving (newer ROS only records it in vehicles).' : '') : ' FPS shows once both kinds of matches have some driving in them (newer ROS only records frame rate in vehicles).'}</div>`;
}
function renderCompare(ms, events) {
  const sel = $('#cmpSel'), box = $('#cmpBox');
  const usable = events.filter((e) => ms.some((m) => m.start > e.t) && ms.filter((m) => m.end < e.t).length >= 1);
  if (!usable.length) { sel.style.display = 'none'; box.innerHTML = '<div class="muted">Needs at least one match before and one after a change (boost, launcher settings, DXVK, Wi-Fi fix). Keep playing!</div>'; return; }
  sel.style.display = '';
  const cur = sel.value;
  sel.innerHTML = usable.map((e, i) => `<option value="${i}">${esc(e.what)} · ${new Date(e.t * 1000).toLocaleDateString([], { month: 'short', day: 'numeric' })}</option>`).join('');
  if (cur && +cur < usable.length) sel.value = cur;
  const e = usable[+sel.value || 0];
  const before = ms.filter((m) => m.end < e.t).slice(0, 8), after = ms.filter((m) => m.start > e.t).slice(0, 8);
  const rows = [['AVG PING', 'pingAvg', ' ms', true], ['JITTER', 'jitter', ' ms', true], ['SPIKES / MATCH', 'spikes', '', true], ['WORST PING', 'pingMax', ' ms', true], ['KILLS / MATCH', 'kills', '', false]];
  if (before.some((m) => m.hasPerf) && after.some((m) => m.hasPerf)) rows.push(['FPS', 'fps', '', false], ['1% LOW', 'low1', '', false]);
  box.innerHTML = `<div class="cmprow cmphead"><span>${before.length} BEFORE · ${after.length} AFTER</span><span>BEFORE</span><span>AFTER</span><span>CHANGE</span></div>` + rows.map(([label, k, unit, lowerBetter]) => {
    const b = avgOf(before, k), a = avgOf(after, k);
    if (b == null || a == null) return '';
    const d = a - b, good = lowerBetter ? d < 0 : d > 0, fmt = (v) => (Math.abs(v) >= 10 ? Math.round(v) : v.toFixed(1));
    return `<div class="cmprow"><span>${label}</span><b>${fmt(b)}${unit}</b><b>${fmt(a)}${unit}</b><em class="${Math.abs(d) < 0.5 ? '' : good ? 'good' : 'bad'}">${d > 0 ? '+' : ''}${fmt(d)}</em></div>`;
  }).join('');
}
$('#cmpSel').addEventListener('change', () => { if (lastReport) renderCompare(lastReport.ms, lastReport.ev); });
function renderSuggestions(ms, crashInfo) {
  const S = []; const add = (k, t) => S.push(`<li><i class="${k}"></i><span>${t}</span></li>`);
  const recent = ms.slice(0, 8);
  if (recent.length >= 3) {
    const jit = avgOf(recent, 'jitter'), ping = avgOf(recent, 'pingAvg'), spk = avgOf(recent, 'spikes');
    const hour = (m) => new Date(m.start * 1000).getHours();
    const night = ms.filter((m) => hour(m) >= 18 || hour(m) < 2), day = ms.filter((m) => hour(m) >= 6 && hour(m) < 18);
    if (night.length >= 2 && day.length >= 2) {
      const jn = avgOf(night, 'jitter'), jd = avgOf(day, 'jitter');
      if (jn > jd * 1.5 && jn - jd > 4) add('warn', `Your connection is shakier at night: jitter ${jn.toFixed(0)} ms vs ${jd.toFixed(0)} ms in the day. Others on your network are likely streaming then - play on a cable, or ask them to pause big downloads.`);
    }
    if (jit > 12) add('warn', `Average jitter in your last matches is ${jit.toFixed(0)} ms (good is under 5).${netInfo && netInfo.OnWifi && !netInfo.OnCable ? ' You are on Wi-Fi - a LAN cable is the biggest fix.' : ''} Open NETWORK > FIX JITTER.`);
    else if (jit <= 6) add('good', `Your connection is steady: ${jit.toFixed(0)} ms average jitter in recent matches.`);
    if (spk >= 4) add('warn', `About ${Math.round(spk)} ping spikes per match. Turn on PAUSE DOWNLOADERS in BOOST so updaters and cloud sync stop during games.`);
    if (ping > 110) add('i', `Your average ping is ${Math.round(ping)} ms - mostly distance to the server. Steady ping matters more than low ping: keep jitter down.`);
    const perf = recent.filter((m) => m.hasPerf);
    if (perf.length >= 2) {
      const fps = avgOf(perf, 'fps'), low = avgOf(perf, 'low1');
      if (low && fps && low < fps * 0.5) add('warn', `Your 1% lows (${Math.round(low)}) are under half your average FPS (${Math.round(fps)}) - that is stutter. In LAUNCHER, turn off other players' skins and keep the FPS cap at your monitor.`);
    }
  }
  const cs = asList(crashInfo && crashInfo.crashes);
  const recentCr = cs.filter((c) => Date.now() / 1000 - c.unix < 7 * 86400);
  if (recentCr.length >= 2 && recentCr.every((c) => c.dxvk)) add('warn', `${recentCr.length} crashes this week, all with GPU Boost (DXVK) on. Turn it off in LAUNCHER or with the button in Crash guard.`);
  if (cleanScan && cleanScan.freeGB < 10) add('warn', `Only ${cleanScan.freeGB} GB free on C:. A nearly full drive causes stutters - use CLEAN.`);
  if (sys && sys.OnBattery) add('warn', 'You are on battery. Plug in before playing.');
  const gauge = +($('#gNum').textContent || 0);
  if (gauge && gauge < 100) add('i', `Boost level is ${gauge}%. Press OPTIMIZE (or turn on Auto mode) before you play.`);
  if (!S.length) add('good', 'Nothing to fix right now. GLHF!');
  $('#sugList').innerHTML = S.join('');
}
let lastReport = null;

/* ---------- REPORTS: matches + crash guard ---------- */
const g3 = (v, a, b) => (v <= a ? 'ok' : v <= b ? 'mid' : 'bad');
async function loadReports() {
  const [m, c] = await Promise.all([window.api.matchReport ? window.api.matchReport(cfg.gameExe) : null, window.api.crashes ? window.api.crashes() : null]);
  const ms = m && m.ok ? asList(m.matches) : [];
  if (!ms.length) $('#matchList').innerHTML = `<div class="muted">${esc((m && m.msg) || 'No matches in the game log yet - play one and come back.')}</div>`;
  else {
    const anyPerf = ms.some((x) => x.hasPerf);
    $('#repState').textContent = `${ms.length} MATCHES`;
    $('#matchList').innerHTML = ms.map((x) => {
      const d = new Date(x.start * 1000), mins = Math.max(1, Math.round((x.end - x.start) / 60));
      const when = d.toLocaleDateString([], { month: 'short', day: 'numeric' }) + ' ' + d.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
      const rank = x.finished && x.rank ? `#${x.rank}<small>OF ${x.total}</small>` : `—<small>LEFT</small>`;
      const perf = x.hasPerf ? `<span>FPS <b>${Math.round(x.fps)}</b></span><span>1% LOW <b>${Math.round(x.low1)}</b></span><span>STUTTERS <b class="${g3(x.stutters, 3, 15)}">${x.stutters}</b></span>` : '';
      return `<div class="mcard"><div class="mrank ${x.rank === 1 ? 'win' : ''}">${rank}</div><div>
        <div class="mhead">${esc(x.map || 'Match')}${x.mode ? ' · ' + esc(x.mode.replace(',', ' · ')) : ''}${x.boost ? `<i class="mtag ${x.boost === 'on' ? 'on' : ''}">BOOST ${x.boost.toUpperCase()}</i>` : ''}<span>${esc(when)} · ${mins} min</span></div>
        <div class="mstats"><span>KILLS <b>${x.kills}</b></span><span>PING <b class="${g3(x.pingAvg, 70, 110)}">${Math.round(x.pingAvg)} ms</b></span><span>JITTER <b class="${g3(x.jitter, 5, 15)}">${x.jitter} ms</b></span><span>SPIKES <b class="${g3(x.spikes, 1, 5)}">${x.spikes}</b></span><span>WORST <b>${Math.round(x.pingMax)} ms</b></span>${perf}</div>
      </div></div>`;
    }).join('') + (anyPerf ? '' : '<p class="muted tiny">FPS per match shows here once the game writes performance lines to its log (the launcher\'s Performance log uses the same data).</p>');
  }
  renderBench(ms);
  const cs = c && c.ok ? asList(c.crashes) : [];
  $('#crashState').textContent = cs.length ? `${cs.length} CRASH${cs.length > 1 ? 'ES' : ''}` : 'NO CRASHES';
  $('#crashState').className = 'fovstate' + (cs.length ? ' bad' : ' on');
  $('#crashList').innerHTML = cs.length ? cs.map((x) => `<div class="ccard"><div class="ch">${esc(x.time)}<b>${esc(x.code)}</b></div><div class="cx">${esc(x.hint)}</div></div>`).join('') : '<div class="muted">No game crashes in the launcher log. </div>';
  const dx = cs.length && cs[0].dxvk;
  let lnow = lcur; if (dx && !lnow) lnow = await window.api.engine('launcherget');
  $('#crashFix').style.display = dx && lnow && lnow.gpuBoost ? '' : 'none';
  const ev = changeTimeline(c);
  lastReport = { ms, ev };
  renderCompare(ms, ev);
  renderSuggestions(ms, c);
}
$('#reportRefresh').addEventListener('click', loadReports);
$('#crashFix').addEventListener('click', async () => {
  const ok = await applyLauncher({ gpuBoost: false });
  if (ok) { toast('GPU BOOST (DXVK) TURNED OFF'); $('#crashFix').style.display = 'none'; }
});
window.hostCrash = async (cr) => {
  log(`The game ${cr.atStart ? 'failed to start' : 'crashed'} (${cr.code}). ${cr.hint}`, 'err');
  if (cr.dxvk && (cfg.edition || '').includes('REBORN')) {
    // GPU Boost (DXVK) is the usual reason ROS Reborn won't start on a PC - turn it off by itself
    const r = await window.api.engine('launcherset', { values: { gpuBoost: false } });
    if (r && r.ok) {
      cfg.noAutoDxvk = true; save();
      recordChange('Launcher: GPU Boost (DXVK) turned off after a crash');
      log('GPU Boost (DXVK) turned off - this PC\'s graphics don\'t run it well. Press PLAY again.', 'ok');
      toast('GPU BOOST OFF · PRESS PLAY AGAIN', true);
      lcur = await window.api.engine('launcherget'); renderLauncher();
      return;
    }
  }
  if (cfg.uiMode === 'simple') { toast(cr.atStart ? 'THE GAME DID NOT START · PRESS NEED HELP?' : 'THE GAME CRASHED · PRESS NEED HELP?', true); return; }
  toast(cr.atStart ? 'THE GAME DID NOT START · SEE REPORTS' : 'THE GAME CRASHED · SEE REPORTS', true);
  $$('.tab').find((t) => t.dataset.page === 'report').click();
};


/* ---------- SMART SETUP: match everything to this PC ---------- */
function pcClass() {
  if (!sys) return { tier: 'MID-RANGE', label: 'PC' };
  let { tier } = deviceTier();
  const t = sys.Threads || 4, ram = sys.RamGB || 8;
  if (tier === 'LOW-END' && (ram <= 6 || t <= 4)) tier = 'POTATO';
  const kind = sys.Laptop ? 'LAPTOP' : 'DESKTOP';
  return { tier, kind, battery: !!(sys.Laptop && sys.OnBattery), label: `${tier} ${kind}` };
}
function smartPlan(sm) {
  const pc = pcClass(), weak = pc.tier === 'LOW-END' || pc.tier === 'POTATO';
  const items = [];
  // boosts
  const tg = {};
  for (const t of TOGGLES) tg[t.id] = toggleAvailable(t.id);
  tg.cpumax = !pc.battery && !(weak && sys && sys.Laptop); // thin weak laptops throttle when held at full power
  items.push({ k: 'boost', t: 'Boosts: ' + TOGGLES.filter((t) => tg[t.id]).map((t) => t.title.toLowerCase()).join(', '),
    d: tg.cpumax ? '' : pc.battery ? 'CPU full power off - you are on battery.' : 'CPU full power off - a weak laptop runs hot and slows itself down when forced.' });
  items.push({ k: 'auto', t: 'Auto mode on: boosts by itself whenever ROS starts, undoes when it closes.' });
  // launcher + smooth cap
  let lv = null;
  const lfound = !!(lcur && lcur.found);
  if (lfound) {
    lv = recommendLauncher('best');
    if (pc.tier === 'POTATO' || pc.battery) { lv.fpsCap = 60; lv.showOtherSkins = false; }
    if (weak) lv.gpuBoost = false;
  }
  const doDx = !!(lv && lv.gpuBoost);
  let smoothCap = 0;
  if (sm && sm.enough && !pc.battery) {
    smoothCap = doDx ? sm.cap : LAUNCHER_CAPS.filter((c) => c <= sm.cap).pop() || 60;
    if (lv) lv.fpsCap = doDx ? LAUNCHER_CAPS.find((c) => c >= sm.cap) || 'unlimited' : smoothCap;
  }
  if (lv) items.push({ k: 'launcher', t: `Launcher: FPS cap ${capLabel(lv.fpsCap)}, GPU Boost (DXVK) ${lv.gpuBoost ? 'on' : 'off'}, other players' skins ${lv.showOtherSkins ? 'on' : 'off'}, FPS boost + smooth mode on.`,
      d: pc.tier === 'POTATO' ? 'A steady 60 feels smoother than jumping between 30 and 70.' : lv.gpuBoost ? '' : 'No DXVK: built-in graphics run it badly or not at all.' });
  else items.push({ k: 'launcher', t: 'Launcher settings: skipped (ROS Reborn launcher not found).', skip: true });
  items.push(smoothCap ? { k: 'smooth', t: `Smooth FPS cap: ${smoothCap} - your PC holds about ${sm.med} FPS in real matches.`, d: 'Steady frames feel smoother than a number that keeps jumping.' }
    : { k: 'smooth', t: pc.battery ? 'Smooth FPS cap: skipped on battery (60 cap instead).' : 'Smooth FPS cap: after 2 matches - press SMART SETUP again then.', skip: true });
  // dxvk
  items.push(doDx ? { k: 'dxvk', t: 'DXVK tuning: shaders on all cores, VSync off, same FPS cap.', d: 'Your old DXVK config is backed up.' } : { k: 'dxvk', t: 'DXVK tuning: skipped (GPU Boost off on this PC).', skip: true });
  // in-game graphics
  const doGfx = pc.tier !== 'HIGH-END';
  items.push(doGfx ? { k: 'gfx', t: 'In-game graphics: Max FPS preset (lowest quality, no shadows, no anti-aliasing). Player view distance kept.', d: pc.tier === 'POTATO' ? 'Still under 60? Also lower Resolution in the game settings.' : '' }
    : { k: 'gfx', t: 'In-game graphics: kept as they are - your graphics card is not what limits ROS, so lowering quality gains nothing.', skip: true });
  // nvidia
  const doNv = hasNvidia();
  items.push(doNv ? { k: 'nv', t: 'NVIDIA profile for ROS: full GPU speed + threaded optimization.', d: 'If the NVIDIA driver does not answer, this step is skipped and nothing changes.' } : { k: 'nv', t: 'NVIDIA profile: not needed (no NVIDIA card).', skip: true });
  return { pc, tg, lv, doDx, doGfx, doNv, smoothCap, items };
}
let smartP = null;
function renderSmartTier() { if (sys) $('#smartTier').textContent = pcClass().label + (pcClass().battery ? ' · ON BATTERY' : ''); }
async function openSmart() {
  if (!sys) await loadSys();
  if (!lcur) lcur = await window.api.engine('launcherget');
  smartP = smartPlan(await smoothCalc());
  const g = (sys.Gpus || []).map((x) => x.Name.replace(/NVIDIA |GeForce |\(R\)|\(TM\)|Laptop GPU/g, '').trim()).join(' + ');
  $('#smartPc').innerHTML = `Your PC: <b>${esc(smartP.pc.label)}</b> · ${esc(g)} · ${sys.Threads} threads · ${sys.RamGB} GB RAM${smartP.pc.battery ? ' · <b>ON BATTERY</b>' : ''}`;
  $('#smartList').innerHTML = smartP.items.map((i) => `<li class="${i.skip ? 'skip' : ''}" data-k="${i.k}">${esc(i.t)}${i.d ? `<em>${esc(i.d)}</em>` : ''}</li>`).join('');
  $('#smartNote').textContent = (smartP.pc.battery ? 'Plug in your charger for the best FPS. ' : '') + 'Everything stays changeable, and Undo puts it all back. Windows asks for admin once.';
  $('#smartApply').disabled = false; $('#smartApply').textContent = 'SET UP MY PC';
  $('#smartScreen').hidden = false;
}
async function applySmart() {
  const P = smartP; if (!P) return;
  const mark = (k, cls, extra) => { const li = $(`#smartList li[data-k="${k}"]`); if (li) { li.className = cls; if (extra) li.insertAdjacentHTML('beforeend', `<em>${esc(extra)}</em>`); } };
  const res = (k, r) => mark(k, r && r.ok ? 'done' : 'fail', r && r.ok ? '' : ((r && r.msg) || 'failed') + ' - skipped');
  $('#smartApply').disabled = true; $('#smartApply').textContent = 'SETTING UP…';
  const gameOn = (await window.api.running([cfg.gameExe]))[cfg.gameExe];
  cfg.toggles = { ...cfg.toggles, ...P.tg }; cfg.autoMode = true; cfg.autoLauncher = true; cfg.smartDone = 1; cfg.smoothCap = P.smoothCap;
  save(); renderToggles(); $('#optAuto').checked = true; $('#optAutoLauncher').checked = true;
  mark('auto', 'done');
  if (P.lv) { await applyLauncher(P.lv, true); mark('launcher', 'done'); }
  if (P.smoothCap) mark('smooth', 'done');
  // every admin step in ONE prompt
  const info = (window.api.appInfo && (await window.api.appInfo())) || {};
  const needPerf = !!(P.tg.timer || P.tg.memclean || P.tg.pausebg);
  const req = { gameExe: cfg.gameExe, perf: needPerf, dxvk: P.doDx && !gameOn, cap: capNum(), hud: !!cfg.dxHud, gfx: P.doGfx && !gameOn, nv: P.doNv, selfExe: info.exe || '' };
  if (gameOn) { if (P.doDx) mark('dxvk', 'fail', 'Close ROS and press SMART SETUP again for this one.'); if (P.doGfx) mark('gfx', 'fail', 'Close ROS and press SMART SETUP again for this one.'); }
  if (req.perf || req.dxvk || req.gfx || req.nv) {
    $('#smartApply').textContent = 'ALLOW THE ADMIN PROMPT…';
    const r = await window.api.engine('smartadmin', req);
    if (!r || r.ok === false) {
      const why = (r && r.msg) || 'admin OK was not given';
      ['dxvk', 'gfx', 'nv'].forEach((k) => req[k] && mark(k, 'fail', why + ' - press SMART SETUP again to retry'));
    } else {
      if (req.dxvk) res('dxvk', r.dxvk);
      if (req.gfx) res('gfx', r.gfx);
      if (req.nv) res('nv', r.nv);
    }
  }
  $('#smartApply').textContent = 'BOOSTING…';
  await optimize(true); mark('boost', 'done');
  recordChange(`Smart Setup for ${P.pc.label}`);
  log(`Smart Setup done for this ${P.pc.label.toLowerCase()}.`, 'ok');
  toast('SMART SETUP DONE · PRESS PLAY');
  $('#smartApply').textContent = 'DONE ✓';
  $('#smartLater').textContent = 'CLOSE';
  loadDxvk(); loadGfx(); loadSmooth(); loadNv();
}
$('#smartBtn').addEventListener('click', openSmart);
$('#helpBtn').addEventListener('click', async () => { await copyReport(); log('Paste it (Ctrl+V) in your clan Discord so someone can help.', 'ok'); });
/* simple / pro mode */
function applyMode() {
  const simple = cfg.uiMode === 'simple';
  document.body.classList.toggle('simple', simple);
  $('#modeBtn').textContent = simple ? 'PRO MODE' : 'SIMPLE MODE';
  $('#modeBtn').title = simple ? 'Show all tabs and settings' : 'Show only Home and PLAY';
  if (simple && !$('#page-home').classList.contains('active')) $$('.tab').find((t) => t.dataset.page === 'home').click();
}
$('#optAuto') && $('#optAuto').addEventListener('change', () => setTimeout(renderStatus, 300));
$('#modeBtn').addEventListener('click', () => {
  cfg.uiMode = cfg.uiMode === 'simple' ? 'pro' : 'simple'; save(); applyMode();
  toast(cfg.uiMode === 'simple' ? 'SIMPLE MODE · JUST PRESS PLAY' : 'PRO MODE · ALL SETTINGS SHOWN');
});
$('#smartApply').addEventListener('click', applySmart);
$('#smartLater').addEventListener('click', () => { $('#smartScreen').hidden = true; $('#smartLater').textContent = 'NOT NOW'; if (!cfg.smartDone) { cfg.smartDone = -1; save(); } });

/* ---------- SELF-CHECK + report export ---------- */
let lastChecks = [];
async function runSelfCheck() {
  const list = $('#chkList'); list.innerHTML = '<div class="muted">Checking…</div>';
  $('#chkState').textContent = 'RUNNING'; $('#chkState').className = 'fovstate';
  const C = []; const add = (status, name, detail) => C.push({ status, name, detail });
  const info = (window.api.appInfo && (await window.api.appInfo())) || {};
  add(info.version ? 'ok' : 'warn', 'App', info.version ? `Version ${info.version}${info.installed ? ', installed' : ', not installed (running from download)'}` : 'Could not read app info');
  const t0 = performance.now();
  const st = await window.api.engine('selftest', { gameExe: cfg.gameExe });
  const ms = Math.round(performance.now() - t0);
  if (!st || st.ok === false) add('fail', 'Engine (PowerShell)', (st && st.msg) || 'No answer - PowerShell may be blocked by antivirus or policy.');
  else {
    add(ms < 3000 ? 'ok' : 'warn', 'Engine (PowerShell)', `PowerShell ${st.ps}, answered in ${ms} ms`);
    add(st.dataWritable ? 'ok' : 'fail', 'Optimizer data folder', st.dataWritable ? 'Can save settings and undo data' : 'Cannot write to %LOCALAPPDATA%\\ROS-Optimizer');
    add(st.wmi && st.powercfg ? 'ok' : 'fail', 'Windows tools', `WMI ${st.wmi ? 'ok' : 'FAILED'} · powercfg ${st.powercfg ? 'ok' : 'FAILED'}`);
    add(st.gameFound ? 'ok' : 'fail', 'Game found', st.gameFound ? cfg.gameExe : 'Not found - Settings > Auto-detect or Browse');
    add(st.gameSettings ? (st.gameSettingsWritable ? 'ok' : 'warn') : 'warn', 'Game settings files', st.gameSettings ? (st.gameSettingsWritable ? 'Readable and writable' : 'Read-only - profiles will ask for admin') : 'Not found yet - play once with this ROS version');
    add(st.launcherFile ? 'ok' : 'warn', 'ROS Reborn launcher settings', st.launcherFile ? 'Found' : 'Not found (only needed for ROS Reborn)');
    if (st.memIntegrity != null) add('ok', 'Memory integrity (Windows security)', st.memIntegrity ? 'On - protects against bad drivers; costs some games 5-10% FPS. The optimizer will not change it. Only turn it off yourself (Windows Security > Device security > Core isolation) if you accept less protection.' : 'Off');
    add(st.freeGB == null ? 'warn' : st.freeGB >= 15 ? 'ok' : st.freeGB >= 8 ? 'warn' : 'fail', 'Disk space (C:)', st.freeGB == null ? 'Unknown' : `${st.freeGB} GB free${st.freeGB < 15 ? ' - use CLEAN' : ''}`);
  }
  const run = await window.api.running([cfg.gameExe]);
  add(run ? 'ok' : 'fail', 'Process watcher', run ? 'Can see running programs (Auto mode works)' : 'Cannot list programs');
  if (netInfo && netInfo.Server) {
    const s = []; for (let i = 0; i < 4; i++) { const r = await window.api.ping(netInfo.Server.Host, netInfo.Server.Port); s.push(r && r.ms != null ? r.ms : null); }
    const ok = s.filter((x) => x != null);
    add(ok.length === 4 ? 'ok' : ok.length ? 'warn' : 'fail', 'Game server ping', ok.length ? `${ok.length}/4 replies, ${Math.round(ok.reduce((a, b) => a + b, 0) / ok.length)} ms avg` : 'No reply from the game server');
  } else add('warn', 'Game server ping', 'Server not known yet (needs the ROS Reborn launcher)');
  if (window.api.matchReport) { const m = await window.api.matchReport(cfg.gameExe); add(m && m.ok && asList(m.matches).length ? 'ok' : 'warn', 'Match log', m && m.ok ? `${asList(m.matches).length} matches readable` : (m && m.msg) || 'Not readable'); }
  lastChecks = C;
  const bad = C.filter((c) => c.status === 'fail').length, warn = C.filter((c) => c.status === 'warn').length;
  $('#chkState').textContent = bad ? `${bad} PROBLEM${bad > 1 ? 'S' : ''}` : warn ? `${warn} WARNING${warn > 1 ? 'S' : ''}` : 'ALL GOOD';
  $('#chkState').className = 'fovstate' + (bad ? ' bad' : warn ? '' : ' on');
  list.innerHTML = C.map((c) => `<div class="chk ${c.status}"><i></i><div><b>${esc(c.name)}</b><span>${esc(c.detail)}</span></div></div>`).join('');
  window.api.log && window.api.log('INFO', `self-check: ${bad} problems, ${warn} warnings`);
  return C;
}
$('#chkRun').addEventListener('click', runSelfCheck);
$('#chkLogs').addEventListener('click', () => window.api.openLogs && window.api.openLogs());
// short report that fits in one Discord message (2000 characters)
function copyText(t) {
  const ta = document.createElement('textarea'); ta.value = t; ta.style.position = 'fixed'; ta.style.opacity = '0';
  document.body.appendChild(ta); ta.select(); let ok = false; try { ok = document.execCommand('copy'); } catch {} ta.remove(); return ok;
}
async function discordReport() {
  if (!lastChecks.length) await runSelfCheck();
  const info = (window.api.appInfo && (await window.api.appInfo())) || {};
  const L = [`ROS Optimizer ${info.version || '?'} report`];
  if (sys) L.push(`Win ${sys.Build} | ${sys.Cpu} | ${(sys.Gpus || []).map((g) => g.Name).join(' + ')} | ${sys.RamGB} GB`);
  L.push(`Version: ${cfg.edition || 'none'}`, `Game: ${cfg.gameExe || 'NOT FOUND'}`, `Launcher: ${cfg.launcherExe || 'NOT FOUND'}`);
  const lb = window.api.lastBoost ? await window.api.lastBoost() : null;
  if (repair && repair.needed) L.push(`LAUNCHER UPDATE BROKEN: ${asList(repair.files).slice(0, 5).join(', ')} | ${(repair.error || '').slice(0, 160)}`);
  L.push(`Engine: ${engineOk ? 'ok' : 'BLOCKED'} | Auto mode: ${cfg.autoMode ? 'on' : 'off'} | Last boost: ${lb && lb.t ? new Date(lb.t * 1000).toLocaleString() : 'never'} | Smart Setup: ${cfg.smartDone === 1 ? 'done' : 'no'}`);
  if (detected.editions && detected.editions.length) L.push('Found: ' + detected.editions.map((e) => `${e.Name} [${e.Exe ? 'game' : 'NO GAME'}, ${e.Launcher ? 'launcher' : 'NO LAUNCHER'}]`).join('; '));
  const probs = lastChecks.filter((c) => c.status !== 'ok');
  L.push(probs.length ? 'Checks: ' + probs.map((c) => `${c.status.toUpperCase()} ${c.name}: ${c.detail}`).join(' / ') : 'Checks: all ok');
  const tail = ((await window.api.logTail(40)) || '').split(/\r?\n/).filter((l) => /WARN|ERROR|launch|engine|update|crash|start/i.test(l)).slice(-12).map((l) => l.slice(0, 160));
  if (tail.length) L.push('Log:', ...tail);
  let t = L.join('\n'); if (t.length > 1880) t = t.slice(0, 1880) + '…';
  return '```\n' + t + '\n```';
}
async function copyReport() {
  const t = await discordReport();
  if (copyText(t)) { toast('REPORT COPIED · PASTE IT IN DISCORD'); log('Report copied - paste it in Discord (Ctrl+V).', 'ok'); }
  else { toast('COULD NOT COPY · USE EXPORT REPORT', true); }
}
$('#chkCopy').addEventListener('click', copyReport);
$('#chkExport').addEventListener('click', async () => {
  if (!lastChecks.length) await runSelfCheck();
  const info = (window.api.appInfo && (await window.api.appInfo())) || {};
  const L = [];
  L.push('ROS Optimizer report', '====================', `Created: ${new Date().toLocaleString()}`, `Version: ${info.version || '?'}`, '');
  if (sys) L.push('PC', '--', `Windows: ${sys.Os} (${sys.Build})`, `CPU: ${sys.Cpu} (${sys.Cores}C/${sys.Threads}T)`, ...sys.Gpus.map((g) => `GPU: ${g.Name}${g.Discrete ? ' (dedicated)' : ''} ${g.Refresh || ''} Hz`), `RAM: ${sys.RamGB} GB (${sys.RamFreeGB} free)`, `Type: ${sys.Laptop ? 'laptop' : 'desktop'}${sys.OnBattery ? ', on battery' : ''}`, `Power plan: ${sys.PowerPlan}`, '');
  L.push('Game', '----', `Version: ${cfg.edition || '?'}`, `Game: ${cfg.gameExe || 'not found'}`, `Launcher: ${cfg.launcherExe || '-'}`, '');
  L.push('Self-check', '----------', ...lastChecks.map((c) => `[${c.status.toUpperCase()}] ${c.name}: ${c.detail}`), '');
  L.push('Settings', '--------', `Boosts: ${Object.entries(cfg.toggles || {}).filter(([, v]) => v).map(([k]) => k).join(', ')}`, `Auto mode: ${cfg.autoMode ? 'on' : 'off'}`, '');
  const st = pingStats(); if (st) L.push('Network (last minute)', '---------------------', `Ping ${Math.round(st.avg)} ms, jitter ${st.jit.toFixed(1)} ms, spikes ${st.spikes}, loss ${st.loss.toFixed(0)}%`, '');
  L.push('Recent log', '----------', (await window.api.logTail(60)) || '(empty)');
  const r = await window.api.saveReport(`ROS-Optimizer-report-${new Date().toISOString().slice(0, 10)}.txt`, L.join('\n'));
  if (r && r.ok) toast('REPORT SAVED TO YOUR DESKTOP'); else toast((r && r.msg) || 'Could not save the report', true);
});

/* ---------- optimize (with overlay) ---------- */
async function optimize(fromPlay) {
  setBusy(true, 'Boosting');
  const ov = $('#overlay'); const steps = $('#ovSteps');
  steps.innerHTML = ''; ov.className = 'overlay show'; $('#ovTitle').textContent = 'BOOSTING';
  window.bgBoost = 1;
  const t = cfg.toggles;
  const [r] = await Promise.all([
    window.api.engine('optimize', {
      gameExe: cfg.gameExe, gpu: !!t.gpu && toggleAvailable('gpu'), power: !!t.power, gamebar: !!t.gamebar,
      gamemode: !!t.gamemode, fso: !!t.fso, temp: !!t.temp, pcores: !!t.pcores && toggleAvailable('pcores'), wifi: !!t.wifi && toggleAvailable('wifi'), downloaders: !!t.downloaders, close: cfg.close || [],
      timer: !!t.timer, memclean: !!t.memclean, pausebg: !!t.pausebg, cpumax: !!t.cpumax, allowAdmin: !fromPlay
    }),
    sleep(900)
  ]);
  const lines = r && r.ok ? r.log || [] : ['Optimize failed: ' + (r && r.msg)];
  for (const l of lines) {
    const li = document.createElement('li'); li.textContent = l;
    if (!(r && r.ok)) li.className = 'err';
    steps.appendChild(li); log(l, r && r.ok ? 'ok' : 'err');
    await sleep(260);
  }
  if (r && r.ok) {
    const set = TOGGLES.filter((x) => t[x.id] && toggleAvailable(x.id)).map((x) => x.title).join(', ');
    if (set !== cfg.lastBoostSet) { cfg.lastBoostSet = set; recordChange('Boosts set: ' + (set || 'none')); }
    setTimeout(renderStatus, 500);
  }
  ov.classList.add('done'); $('#ovTitle').textContent = r && r.ok ? 'BOOSTED' : 'ERROR';
  window.bgBoost = 0;
  await sleep(1100);
  ov.className = 'overlay';
  setBusy(false, r && r.ok ? 'Boosted' : 'Error');
  loadSys();
  return r && r.ok;
}
$('#btnOptimize').addEventListener('click', async () => { if (!busy) await optimize(); });
const withTimeout = (p, ms) => Promise.race([p, sleep(ms).then(() => 'timeout')]);
let playing = false;
$('#btnPlay').addEventListener('click', async () => {
  if (playing) return;
  if (!cfg.gameExe && !cfg.launcherExe) { toast('GAME NOT FOUND - SET IT IN SETTINGS', true); return; }
  playing = true;
  try {
    // 1) boost - but never let it hold up the game (no admin prompts from PLAY, 12 s max)
    if (!busy) {
      const b = await withTimeout(optimize(true), 12000);
      if (b === 'timeout') log('Boost is still finishing - starting the game anyway.', 'warn');
    }
    const now = await window.api.running([cfg.gameExe, cfg.launcherExe]);
    if (now[cfg.gameExe]) { toast('RUNNING GAME BOOSTED'); return; }
    // 2) launcher settings (ROS Reborn) - also capped, and never turns GPU Boost on
    if (cfg.autoLauncher && (cfg.edition || '').includes('REBORN')) {
      await withTimeout((async () => {
        if (!lcur) lcur = await window.api.engine('launcherget');
        if (lcur && lcur.found) {
          const v = recommendLauncher(cfg.lprof || 'best');
          v.gpuBoost = !!lcur.gpuBoost && !cfg.noAutoDxvk;
          await applyLauncher(v, true);
        }
      })(), 8000);
    }
    // 3) start it - but never a second copy of an open launcher: restarting it can break its self-update
    if (cfg.launcherExe && now[cfg.launcherExe]) {
      log('The ROS launcher is already open - switch to it and press Play there.', 'ok');
      toast('LAUNCHER ALREADY OPEN · PRESS PLAY THERE');
      if (cfg.minimizeAfter) setTimeout(() => window.api.minimize(), 2500);
      return;
    }
    if (repair && repair.needed) {
      toast('THE ROS LAUNCHER UPDATE BROKE · PRESS REPAIR LAUNCHER ON HOME', true);
      log('The ROS launcher update stopped halfway, so the launcher may not open. Press REPAIR LAUNCHER on Home first.', 'err');
    }
    const needsLauncher = /REBORN|APEX/.test(cfg.edition || '') || /reborn/i.test(cfg.gameExe || '');
    if (needsLauncher && !cfg.launcherExe) {
      log('The launcher was not found. ROS Reborn only starts through its launcher - choose RosReborn.exe.', 'warn');
      toast('WHERE IS THE ROS LAUNCHER? · CHOOSE IT', true);
      const p = await window.api.pickExe('Choose the ROS launcher (RosReborn.exe)');
      if (!p) { log('No launcher chosen - open SETTINGS > Game to set it.', 'err'); return; }
      cfg.launcherExe = p; cfg.launcherManual = true; save(); renderGame();
    }
    // the game program alone can't start ROS Reborn, so only fall back to it for other versions
    const targets = (needsLauncher ? [cfg.launcherExe] : [cfg.launcherExe, cfg.gameExe]).filter(Boolean);
    let started = null, lastErr = '';
    for (const t of targets) {
      const r = await window.api.launch(t);
      if (r && r.ok) { started = t; break; }
      lastErr = (r && r.msg) || 'could not start';
      log(`Could not start ${t}: ${lastErr}`, 'warn');
    }
    if (!started) { toast('COULD NOT START THE GAME · ' + lastErr.toUpperCase(), true); log('Could not start the game. HOME > NEED HELP? and send it to get help.', 'err'); return; }
    log('Starting ' + started, 'ok');
    setBusy(false, 'Launching');
    toast('LAUNCHING ' + (cfg.edition || 'ROS') + ' · GLHF');
    if (cfg.minimizeAfter) setTimeout(() => window.api.minimize(), 4000);
    // 4) check it really opened
    for (let i = 0; i < 10; i++) {
      await sleep(2000);
      const r = await window.api.running([cfg.gameExe, cfg.launcherExe]);
      if (r[cfg.gameExe] || r[cfg.launcherExe]) { window.api.log && window.api.log('INFO', 'launch ok: ' + started); return; }
    }
    log(`${started} did not open. If Windows asked for permission, allow it. Otherwise check SETTINGS > Game (the path may be wrong), or HOME > NEED HELP? and send it.`, 'err');
    toast('THE LAUNCHER DID NOT OPEN · SEE LOG', true);
    window.api.log && window.api.log('WARN', 'launch did not open: ' + started);
  } finally { playing = false; }
});

$('#undoAll').addEventListener('click', async () => {
  setBusy(true, 'Undoing');
  const r = await window.api.engine('undo');
  setBusy(false, 'Ready');
  if (r && r.ok) { const m = r.count ? 'All tweaks undone.' : 'Nothing to undo.'; log(m, 'ok'); if (r.note) log(r.note, 'warn'); toast(m.toUpperCase()); loadSys(); }
  else toast('UNDO FAILED', true);
});
$('#optMinimize').addEventListener('change', (e) => { cfg.minimizeAfter = e.target.checked; save(); });
$('#optPriority').addEventListener('change', (e) => { cfg.priority = e.target.checked; save(); });
$('#optOnTop').addEventListener('change', (e) => { cfg.onTop = e.target.checked; save(); window.api.onTop(cfg.onTop); });

/* ---------- live game status (optimizer stays usable while launcher/game run) ---------- */
let lastRun = {};
async function pollRunning() {
  if (!window.api.running) return;
  const r = await window.api.running([cfg.gameExe, cfg.launcherExe]);
  const game = !!r[cfg.gameExe], launcher = !!r[cfg.launcherExe];
  if (!busy) $('#barStatus').textContent = game ? 'IN GAME' : launcher ? 'LAUNCHER OPEN' : 'READY';
  $('#btnPlay').querySelector('b').textContent = game ? 'BOOST' : 'PLAY';
  $('#btnPlay').querySelector('small').textContent = game ? 'BOOST THE RUNNING GAME' : 'OPTIMIZE & LAUNCH';
  if (game && !lastRun.game) { log('Game is running.', 'ok'); if (!cfg.autoMode && (cfg.priority || cfg.toggles.pcores)) window.api.engine('priority', { gameExe: cfg.gameExe, pcores: !!cfg.toggles.pcores && toggleAvailable('pcores') }).then((p) => { if (p && p.ok) log('Game set to Above Normal priority (same as the ROS launcher).', 'ok'); if (p && p.pcores && String(p.pcores).startsWith('ok')) log('Game locked to the fast P-cores.', 'ok'); }); }
  if (!game && lastRun.game) log('Game closed.');
  lastRun = { game, launcher };
}
setInterval(pollRunning, 4000);


/* ---------- auto mode, tray, updates (native host) ---------- */
async function initHost() {
  const lite = !!window.api.lite;
  ['#optAuto', '#optStartup', '#optTray', '#optAutoUpdate'].forEach((id) => { $(id).closest('label').style.display = lite ? '' : 'none'; });
  if (!lite) { $('#updText').textContent = 'Auto mode and updates need ROS Optimizer 2.0.'; $('#updCheck').style.display = 'none'; return; }
  $('#optAuto').checked = !!cfg.autoMode;
  $('#optTray').checked = cfg.trayOnClose !== false;
  if (cfg.trayOnClose === undefined) { cfg.trayOnClose = true; save(); }
  $('#optStartup').checked = !!(await window.api.getAutoStart());
  if (cfg.onTop) window.api.onTop(true);
  const info = (await window.api.appInfo()) || {};
  $('#updText').textContent = `Version ${info.version || '?'}${info.installed ? ' · installed' : ' · running without install'}`;
  $('#optAutoUpdate').checked = cfg.autoUpdate !== false;
  if (info.justUpdated) { toast('UPDATED TO ' + info.version + ' · READY'); log(`Updated to ${info.version}`, 'ok'); }
  checkUpdates(true);
}
$('#optAuto').addEventListener('change', (e) => { cfg.autoMode = e.target.checked; save(); toast(cfg.autoMode ? 'AUTO MODE ON · BOOSTS WHEN ROS STARTS' : 'AUTO MODE OFF'); });
$('#optTray').addEventListener('change', (e) => { cfg.trayOnClose = e.target.checked; save(); });
$('#optStartup').addEventListener('change', async (e) => { const ok = await window.api.setAutoStart(e.target.checked); if (!ok) { e.target.checked = !e.target.checked; toast('COULD NOT CHANGE STARTUP', true); } });
let updInfo = null;
async function checkUpdates(quiet) {
  const r = await window.api.checkUpdate();
  updInfo = r;
  if (!r || !r.enabled) { if (!quiet) toast('UPDATE CHECK IS NOT SET UP YET'); $('#updState').textContent = ''; return; }
  if (r.error) { $('#updState').textContent = 'OFFLINE'; if (!quiet) toast(r.error.toUpperCase(), true); return; }
  if (r.newer) {
    $('#updState').textContent = 'UPDATE ' + r.latest; $('#updState').className = 'fovstate on';
    $('#updGet').style.display = ''; log(`Update available: ${r.latest}${r.notes ? ' - ' + r.notes : ''}`, 'ok');
    if (quiet && cfg.autoUpdate === false) toast('ROS OPTIMIZER ' + r.latest + ' IS OUT · SETTINGS > UPDATE NOW');
  } else { $('#updState').textContent = 'UP TO DATE'; $('#updState').className = 'fovstate on'; if (!quiet) toast('YOU HAVE THE LATEST VERSION'); }
}
$('#updCheck').addEventListener('click', () => checkUpdates(false));
$('#updGet').addEventListener('click', () => startUpdate());
$('#optAutoUpdate').addEventListener('change', (e) => { cfg.autoUpdate = e.target.checked; save(); toast(cfg.autoUpdate ? 'AUTO UPDATE ON' : 'AUTO UPDATE OFF'); });
async function startUpdate() {
  if (!window.api.applyUpdate) { if (updInfo && updInfo.url) window.api.openUrl(updInfo.url); return; }
  showUpd('check', 0, 'Checking for the new version');
  const ok = await window.api.applyUpdate();
  if (ok === false) toast('UPDATE ALREADY RUNNING');
}
function showUpd(stage, pct, msg) {
  const sc = $('#updScreen');
  sc.hidden = false; sc.classList.toggle('err', stage === 'error'); sc.classList.toggle('ok', stage === 'restart' || stage === 'done');
  $('#updVer').textContent = (updInfo && updInfo.latest) || '';
  $('#updBar').style.width = (stage === 'error' ? 100 : pct) + '%';
  $('#updMsg').textContent = stage === 'error' ? 'Update failed: ' + msg + '. Nothing was changed.' : msg;
  $('#updClose').hidden = !(stage === 'error' || stage === 'done');
}
$('#updClose').addEventListener('click', () => { $('#updScreen').hidden = true; });
// progress from the native updater
window.hostUpdate = (stage, pct, msg) => {
  if (stage === 'check' && $('#updScreen').hidden && cfg.autoUpdate === false) return;
  showUpd(stage, pct, msg);
  if (stage === 'error') log('Update failed: ' + msg, 'warn');
};
window.hostUpdateReady = (v) => { $('#updState').textContent = 'UPDATE ' + v + ' AFTER THIS MATCH'; };
// calls from the native host
window.hostLog = (m, c) => log(m, c);
window.hostRefresh = () => { loadSys(); };
window.hostShown = () => { if ($('#page-network').classList.contains('active')) drawPing(); };
window.hostConfigChanged = async () => { const c = await window.api.getConfig(); cfg.autoMode = !!c.autoMode; cfg.overlayOn = !!c.overlayOn; $('#optAuto').checked = cfg.autoMode; renderOverlayOpts(); };


/* ---------- overlay settings ---------- */
async function saveOverlay() { await window.api.setConfig(cfg); if (window.api.overlayApply) window.api.overlayApply(); }
function renderOverlayOpts() {
  $('#optOverlay').checked = !!cfg.overlayOn;
  $('#optOverlayGame').checked = !cfg.overlayAlways;
  $('#optOverlayCorner').value = cfg.overlayCorner || 'bl';
  $('#optOverlaySize').value = cfg.overlaySize || 's';
  $('#optOverlayStats').checked = cfg.overlayStats !== false;
  $('#optOverlayClock').checked = !!cfg.overlayClock;
}
$('#optOverlaySize').addEventListener('change', (e) => { cfg.overlaySize = e.target.value; saveOverlay(); });
$('#optOverlayStats').addEventListener('change', (e) => { cfg.overlayStats = e.target.checked; saveOverlay(); });
$('#optOverlayClock').addEventListener('change', (e) => { cfg.overlayClock = e.target.checked; saveOverlay(); });
$('#optOverlay').addEventListener('change', (e) => { cfg.overlayOn = e.target.checked; saveOverlay(); toast(cfg.overlayOn ? (cfg.overlayAlways ? 'OVERLAY ON' : 'OVERLAY ON · SHOWS WHEN ROS RUNS') : 'OVERLAY OFF'); });
$('#optOverlayGame').addEventListener('change', (e) => { cfg.overlayAlways = !e.target.checked; saveOverlay(); });
$('#optOverlayCorner').addEventListener('change', (e) => { cfg.overlayCorner = e.target.value; saveOverlay(); });

/* ---------- start ---------- */
(async function init() {
  cfg = await window.api.getConfig();
  // everyone starts in Simple mode once (just PLAY); PRO MODE in the top bar shows everything again
  if (!cfg.uiMode) cfg.uiMode = 'simple';
  applyMode();
  cfg.toggles = cfg.toggles || { ...PRESETS.max };
  if (cfg.toggles.pcores === undefined) cfg.toggles.pcores = true;
  if (cfg.toggles.wifi === undefined) cfg.toggles.wifi = true;
  if (cfg.toggles.downloaders === undefined) cfg.toggles.downloaders = true;
  if (cfg.toggles.timer === undefined) cfg.toggles.timer = true;
  if (cfg.toggles.cpumax === undefined) cfg.toggles.cpumax = true;
  if (cfg.toggles.nothrottle === undefined) cfg.toggles.nothrottle = true;
  if (cfg.toggles.pausebg === undefined) cfg.toggles.pausebg = true;
  if (cfg.toggles.memclean === undefined) cfg.toggles.memclean = true;
  if (cfg.minimizeAfter === undefined || cfg.v < 13) cfg.minimizeAfter = false;
  cfg.v = 13;
  $('#optOnTop').checked = !!cfg.onTop;
  renderOverlayOpts();
  if (cfg.autoLauncher === undefined) cfg.autoLauncher = true;
  $('#optAutoLauncher').checked = cfg.autoLauncher;
  lprof = cfg.lprof || 'best';
  if (cfg.priority === undefined) cfg.priority = true;
  $('#optMinimize').checked = cfg.minimizeAfter;
  $('#optPriority').checked = cfg.priority;
  renderToggles(); renderGame();
  log('ROS Optimizer started.');
  await detectGame(false);
  await loadSys();
  renderSmartTier();
  initHost();
  // first time - and once more for everyone after 2.7.2: before it, broken detection often made Smart Setup skip or run without the game
  if (cfg.gameExe && (!cfg.smartDone || (cfg.smartVer || 0) < 2)) { cfg.smartVer = 2; save(); setTimeout(openSmart, 800); }
  renderStatus();
  loadNet();
  pollRunning();
})();
