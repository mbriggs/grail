const input = document.querySelector('input[type=file]')
const preview = document.querySelector('#preview')
const original = preview.src
input.addEventListener("change", () => {
  const file = input.files[0]
  if (!file) {
    preview.src = original
    return
  }
  const url = URL.createObjectURL(file)
  preview.src = url
  preview.decode().catch(() => {
    if (preview.src === url) preview.src = original
  }).finally(() => URL.revokeObjectURL(url))
})
function closeMenus(outside) {
  for (const menu of document.querySelectorAll("details[open]")) {
    if (!outside || !menu.contains(outside)) menu.open = false
  }
}
document.addEventListener("keydown", event => {
  if (event.key === "Escape") closeMenus()
})
document.addEventListener("click", event => closeMenus(event.target))
