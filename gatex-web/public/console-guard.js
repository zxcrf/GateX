/* GateX console guard. UX guard only: the real boundary is the backend admin auth.
 * Runs before the upstream SPA boots on every /console/* page, and again on every client-side
 * navigation (popstate, history.pushState, history.replaceState). ES5, no modules, never throws. */
(function () {
  'use strict';

  // Pages that must work without an admin session. Segment boundaries: an entry matches the exact
  // path or path + '/...'; an entry ending in '/' is prefix-only. '/console/setupx' is NOT allowed.
  var ALLOW = [
    '/console/setup',
    '/console/auth/',
    '/console/legal/',
    '/console/key-usage',
    '/console/reset-password',
    '/console/forgot-password',
    '/console/email-verify',
    '/console/oauth/mcp/authorize',
    '/console/payment/'
  ];

  function allowed(path) {
    for (var i = 0; i < ALLOW.length; i++) {
      var entry = ALLOW[i];
      if (entry.charAt(entry.length - 1) === '/') {
        if (path.indexOf(entry) === 0) return true;
      } else if (path === entry || path.indexOf(entry + '/') === 0) {
        return true;
      }
    }
    return false;
  }

  // The GateX app's base ("/gatex/" by default, see gatex.context_path): this file is one of its
  // files, so it is the directory this script was loaded from.
  var BASE = '/';
  try {
    var self = typeof document !== 'undefined' && document.currentScript;
    if (self && self.src) BASE = new URL('.', self.src).pathname;
  } catch (e) {
    /* keep "/" */
  }

  function toLogin() {
    location.replace(
      BASE + 'login?redirect=' + encodeURIComponent(location.pathname + location.search + location.hash)
    );
  }

  function check() {
    try {
      var path = location.pathname;
      if (path !== '/console' && path.indexOf('/console/') !== 0) return;
      if (allowed(path)) return;
      var token = localStorage.getItem('auth_token');
      var raw = localStorage.getItem('auth_user');
      if (!token || !raw) return toLogin();
      var user = JSON.parse(raw);
      if (!user || typeof user !== 'object') return toLogin();
      if (user.role !== 'admin') location.replace(BASE + '403?from=console');
    } catch (e) {
      try {
        toLogin();
      } catch (e2) {
        /* nothing more to do */
      }
    }
  }

  // The original runs first (the upstream router must not break); the guard checks the result.
  function wrap(name) {
    try {
      var original = history[name];
      if (typeof original !== 'function') return;
      history[name] = function () {
        var result = original.apply(this, arguments);
        check();
        return result;
      };
    } catch (e) {
      /* history not wrappable: the load/popstate checks still apply */
    }
  }

  check();
  try {
    window.addEventListener('popstate', check);
  } catch (e) {
    /* ignore */
  }
  wrap('pushState');
  wrap('replaceState');
})();
