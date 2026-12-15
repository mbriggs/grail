// Apply the browser preference before the first paint, including on pages
// without profile controls. Keep it independent of the signed-in account.
(() => {
  function restore() {
    const scheme = document.cookie.match(/(?:^|; *)color_scheme=(light|dark)(?:;|$)/)?.[1]
    const root = document.documentElement
    if (scheme) root.dataset.colorScheme = scheme
    else delete root.dataset.colorScheme
    for (const meta of document.querySelectorAll('meta[name="theme-color"][data-scheme]')) {
      const name = meta.dataset.scheme
      meta.media = !scheme ? "(prefers-color-scheme: " + name + ")" : scheme === name ? "all" : "not all"
    }
    for (const radio of document.querySelectorAll("#appearance input")) {
      radio.checked = radio.value === (scheme || "auto")
    }
  }

  restore()
  window.addEventListener("pageshow", restore)
  document.addEventListener("visibilitychange", restore)
  document.addEventListener("DOMContentLoaded", () => {
    const group = document.getElementById("appearance")
    if (!group) return
    restore()
    group.hidden = false
    group.addEventListener("change", event => {
      document.cookie = "color_scheme=" + encodeURIComponent(event.target.value) + "; Path=/; Max-Age=630720000; SameSite=Lax"
      restore()
    })
  })
})()
