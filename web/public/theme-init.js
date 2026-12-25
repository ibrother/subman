;(function () {
  try {
    var saved = localStorage.getItem('subman-theme')
    if (saved === 'light' || saved === 'dark') {
      document.documentElement.setAttribute('data-theme', saved)
      var cs = document.querySelector('meta[name="color-scheme"]')
      if (cs) cs.setAttribute('content', saved + ' only')
      var color = saved === 'dark' ? '#09090b' : '#f6f8f7'
      var metas = document.querySelectorAll('meta[name="theme-color"]')
      for (var i = 0; i < metas.length; i++) {
        metas[i].setAttribute('content', color)
      }
    }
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
