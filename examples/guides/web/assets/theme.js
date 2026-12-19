// Choose the canvas color before the browser can paint the page.
{
  const root = document.documentElement
  const system = matchMedia("(prefers-color-scheme: dark)")
  let preference
  try { preference = localStorage.getItem("grail-theme") } catch {}
  function apply() {
    root.dataset.theme = preference || (system.matches ? "dark" : "light")
    root.style.colorScheme = root.dataset.theme
    document.querySelector("#theme")?.setAttribute("aria-pressed", String(root.dataset.theme === "dark"))
  }
  apply()
  system.onchange = apply
  document.addEventListener("DOMContentLoaded", () => {
    const button = document.querySelector("#theme")
    button.hidden = false
    apply()
    button.onclick = () => {
      preference = root.dataset.theme === "dark" ? "light" : "dark"
      apply()
      try { localStorage.setItem("grail-theme", preference) } catch {}
    }
  })
}
