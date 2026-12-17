import "./avatar-preview.js"

function closeMenus(outside) {
  for (const menu of document.querySelectorAll("details[open]")) {
    if (!outside || !menu.contains(outside)) menu.open = false
  }
}
document.addEventListener("keydown", event => {
  if (event.key === "Escape") closeMenus()
})
document.addEventListener("click", event => closeMenus(event.target))
