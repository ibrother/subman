;(function () {
  try {
    var saved = localStorage.getItem('subman-theme')
    var dark = saved ? saved === 'dark' : window.matchMedia('(prefers-color-scheme: dark)').matches
    document.documentElement.classList.toggle('dark', dark)
    var meta = document.querySelector('meta[name="theme-color"]')
    if (meta) meta.setAttribute('content', dark ? '#09090b' : '#f6f8f7')
  } catch (e) {}
  try {
    // Early parallel /api/me prefetch on the warm initial HTTP/2/3 connection so
    // high-latency CDN cold starts save an entire serial RTT while JS chunks download.
    if (typeof fetch === 'function') {
      var tz = -new Date().getTimezoneOffset()
      var url = '/api/me?tz_offset=' + tz
      var p = fetch(url, {
        credentials: 'same-origin',
        redirect: 'manual',
        headers: { Accept: 'application/json' },
      })
      // Prevent unhandled rejection noise if network drops before Svelte mounts;
      // awaiting `p` in client.ts still receives the original rejection cleanly.
      p.catch(function () {})
      var cleanupTimer = setTimeout(function () {
        try {
          if (window.__SUBMAN_ME_PREFETCH__ && window.__SUBMAN_ME_PREFETCH__.promise === p) {
            delete window.__SUBMAN_ME_PREFETCH__
          }
        } catch (e) {}
      }, 15000)
      window.__SUBMAN_ME_PREFETCH__ = {
        url: url,
        promise: p,
        cleanupTimer: cleanupTimer,
      }
    }
  } catch (e) {}
})()
