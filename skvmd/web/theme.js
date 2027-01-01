'use strict';

// Loaded before the page is drawn, so that it opens at once in the colours
// chosen in Settings (viewer.js). Anything else than light or dark means the
// colours of the device.
function setTheme(theme) {
  if (theme === 'light' || theme === 'dark') document.documentElement.dataset.theme = theme;
  else delete document.documentElement.dataset.theme;
}
try { setTheme(JSON.parse(localStorage.getItem('skvm-viewer')).theme); } catch { /* nothing saved */ }
