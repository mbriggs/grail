for (const button of document.querySelectorAll("[data-copy]")) {
  button.onclick = async () => {
    const field = button.dataset.copy ? document.getElementById(button.dataset.copy) : button.previousElementSibling
    try {
      await navigator.clipboard.writeText(field.value || field.href)
      button.textContent = "Copied"
    } catch {
      if (field.select) field.select()
      else window.getSelection().selectAllChildren(field)
      button.textContent = "Copy selection"
    }
  }
}
for (const link of document.querySelectorAll("[data-qr]")) {
  link.onclick = event => {
    event.preventDefault()
    const dialog = document.createElement("dialog")
    const image = new Image(384,384)
    image.style.cssText = "max-width:75vw;height:auto"
    image.alt = link.textContent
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
  button.hidden = false
  button.onclick = async () => {
    const field = document.getElementById(button.dataset.share)
    const text = field.href ? "Hit this link to join me in Campfire and start chatting." : "This private link signs you in to Campfire. Do not share it with anyone else."
    try {
      await navigator.share({text,url:field.value || field.href})
    } catch (error) {
      if (error.name !== "AbortError") button.textContent = "Couldn't share. Try copying the link."
    }
  }
}
