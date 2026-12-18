function restore() {
  const saved = document.cookie.split("; ").find(pair => pair.startsWith("color_scheme="))
  const value = saved?.slice("color_scheme=".length)
  const scheme = value === "light" || value === "dark" ? value : "auto"
  const root = document.documentElement
  if (scheme === "auto") delete root.dataset.colorScheme
  else root.dataset.colorScheme = scheme

  for (const meta of document.head.querySelectorAll("meta[name=theme-color][data-color-scheme]")) {
    const color = meta.dataset.colorScheme
    meta.media = scheme === "auto" ? `(prefers-color-scheme: ${color})` : color === scheme ? "all" : "not all"
  }
  for (const option of document.querySelectorAll(".color-scheme input")) {
    option.checked = option.value === scheme
  }
}

document.addEventListener("change", ({target}) => {
  if (!target.matches('.color-scheme input[name="color_scheme"]')) return
  document.cookie = `color_scheme=${encodeURIComponent(target.value)}; Path=/; Max-Age=630720000; SameSite=Lax`
  restore()
})
document.addEventListener("visibilitychange", restore)
document.addEventListener("turbo:load", restore)
window.addEventListener("pageshow", restore)
restore()
