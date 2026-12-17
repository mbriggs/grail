for (const button of document.querySelectorAll("[data-copy]")) {
  button.onclick = async () => {
    const field = button.dataset.copy ? document.getElementById(button.dataset.copy) : button.previousElementSibling
    const label = button.querySelector("span") || button
    try {
      await navigator.clipboard.writeText(field.value)
      button.classList.add("btn--success")
      label.textContent = "Copied"
    } catch {
      field.select()
      label.textContent = "Copy selection"
    }
  }
}
for (const link of document.querySelectorAll("[data-qr]")) {
  link.onclick = event => {
    event.preventDefault()
    const dialog = document.createElement("dialog")
    const image = new Image(384,384)
    image.style.cssText = "max-width:75vw;height:auto"
    image.alt = link.textContent.trim()
    image.src = link.href
    const close = document.createElement("button")
    close.textContent = "Close"
    close.onclick = () => dialog.close()
    dialog.onclose = () => dialog.remove()
    dialog.append(image,close)
    document.body.append(dialog)
    dialog.showModal()
  }
}
if (navigator.share) for (const button of document.querySelectorAll("[data-share]")) {
  const {share, title, text} = button.dataset
  const url = document.getElementById(share).value
  const data = {title, text, url}
  if (navigator.canShare && !navigator.canShare(data)) continue
  button.hidden = false
  button.onclick = async () => {
    try {
      await navigator.share(data)
    } catch (error) {
      if (error.name !== "AbortError") button.textContent = "Couldn't share. Try copying the link."
    }
  }
}
