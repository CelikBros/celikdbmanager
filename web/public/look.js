/* The look, the density and the language, set on <html> before the first paint.
   A same-origin blocking script: the Content-Security-Policy allows no inline
   script. The rule is the one in src/lib/look.ts (effectiveLook,
   effectiveDensity and effectiveLang); src/lib/look.test.ts runs this file and
   compares the two. Nothing here reads or writes anything but the three
   choices. */
(function () {
  var root = document.documentElement;
  var look = null;
  var lang = null;
  var density = null;
  try {
    look = window.localStorage.getItem('cdm.look');
    lang = window.localStorage.getItem('cdm.lang');
    density = window.localStorage.getItem('cdm.density');
  } catch (e) {
    look = null;
    lang = null;
    density = null;
  }
  if (density !== 'roomy') density = 'dense';
  if (look !== 'light' && look !== 'dark') {
    var dark = false;
    try {
      dark = window.matchMedia('(prefers-color-scheme: dark)').matches;
    } catch (e) {
      dark = false;
    }
    look = dark ? 'dark' : 'light';
  }
  if (lang !== 'en' && lang !== 'tr') {
    var browser = '';
    try {
      browser = String(window.navigator.language || '').toLowerCase();
    } catch (e) {
      browser = '';
    }
    lang = browser.indexOf('tr') === 0 ? 'tr' : 'en';
  }
  root.setAttribute('data-look', look);
  root.setAttribute('data-density', density);
  root.setAttribute('lang', lang);
})();
