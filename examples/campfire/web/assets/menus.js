function closeMenus(outside) {
  for (const menu of document.querySelectorAll("details[open]")) {
    if (outside && menu.contains(outside)) continue
    // Closing hides what had the focus.
    if (!outside && menu.contains(document.activeElement)) menu.querySelector("summary").focus()
    menu.open = false
  }
}
document.addEventListener("keydown", event => {
  if (event.key === "Escape") closeMenus()
})
document.addEventListener("click", event => closeMenus(event.target))
