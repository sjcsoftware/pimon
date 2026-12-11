// Applied synchronously in <head> so the saved colors are used before first paint.
(function () {
  function lum(hex) {
    var n = parseInt(hex.slice(1), 16), c = [(n >> 16) & 255, (n >> 8) & 255, n & 255].map(function (v) {
      v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4);
    });
    return 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2];
  }
  window.applyTheme = function (s) {
    if (!s || !/^#[0-9a-f]{6}$/i.test(s.bg) || !/^#[0-9a-f]{6}$/i.test(s.accent)) return;
    var r = document.documentElement, light = lum(s.bg) > 0.4;
    r.style.setProperty('--bg', s.bg);
    r.style.setProperty('--accent', s.accent);
    r.style.setProperty('--fg', light ? '#17191d' : '#e7e8ea');
    r.style.setProperty('--accent-fg', lum(s.accent) > 0.45 ? '#111' : '#fff');
    r.classList.toggle('light', light);
    try { localStorage.setItem('pimon.theme', JSON.stringify(s)); } catch (e) {}
  };
  try { applyTheme(JSON.parse(localStorage.getItem('pimon.theme'))); } catch (e) {}
})();
