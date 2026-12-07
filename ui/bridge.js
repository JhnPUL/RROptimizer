// Lite build: connect the UI to the native host (Go + WebView2) instead of Electron.
(function () {
  if (window.api) return; // Electron build
  // every native function takes a fixed number of arguments: always pass exactly that many
  const call = (name, n) => (...a) => {
    const f = window[name];
    if (typeof f !== 'function') return Promise.resolve(null);
    const args = Array.from({ length: n }, (_, i) => (a[i] === undefined ? null : a[i]));
    return f(...args).catch((e) => { console.error(name, e); return null; });
  };
  window.api = {
    engine: call('go_engine', 2),
    getConfig: async () => (await call('go_getConfig', 0)()) || {},
    setConfig: call('go_setConfig', 1),
    win: call('ui_win', 1),
    pickExe: call('go_pickExe', 1),
    showFile: call('go_showFile', 1),
    launch: async (e) => (await call('go_launch', 1)(e)) || { ok: false, msg: 'Could not start it.' },
    minimize: call('go_minimize', 0),
    onTop: call('go_onTop', 1),
    running: async (e) => (await call('go_running', 1)(e)) || {},
    ping: call('go_ping', 2),
    setAutoStart: call('go_setAutoStart', 1),
    getAutoStart: call('go_getAutoStart', 0),
    checkUpdate: call('go_checkUpdate', 0),
    applyUpdate: call('go_applyUpdate', 0),
    nvidia: call('go_nvidia', 2),
    detectNative: call('go_detectNative', 0),
    lastBoost: call('go_lastBoost', 0),
    openUrl: call('go_openUrl', 1),
    appInfo: call('go_appInfo', 0),
    quit: call('go_quit', 0),
    matchReport: call('go_matchReport', 1),
    log: call('go_log', 2),
    overlayApply: call('go_overlayApply', 0),
    logTail: async (n) => (await call('go_logTail', 1)(n)) || '',
    saveReport: call('go_saveReport', 2),
    openLogs: call('go_openLogs', 0),
    crashes: call('go_crashes', 0),
    pickSave: call('go_pickSave', 1),
    pickOpen: call('go_pickOpen', 0),
    lite: true
  };
  // drag the borderless window by the top bar
  document.addEventListener('mousedown', (e) => {
    if (e.button !== 0) return;
    if (e.target.closest('.drag, .logo')) { e.preventDefault(); call('ui_drag', 0)(); }
  });
  document.documentElement.classList.add('lite');
  // send UI errors to the log file
  window.addEventListener('error', (e) => window.api.log('ERROR', `${e.message} @ ${e.filename}:${e.lineno}`));
  window.addEventListener('unhandledrejection', (e) => window.api.log('ERROR', 'promise: ' + (e.reason && (e.reason.message || e.reason))));
})();
