import {copyButton} from "./copy.js"

for (const field of document.querySelectorAll("[data-copy-field]")) {
  const input = field.querySelector("input[readonly]")
  copyButton(field.querySelector("[data-copy]"), input)

  const button = field.querySelector("[data-share]")
  if (!button || !navigator.share) continue
  const {title, text} = button.dataset
  const data = {title, text, url:input.value}
  if (navigator.canShare && !navigator.canShare(data)) continue

  const failure = field.querySelector("output")
  button.hidden = false
  button.onclick = async () => {
    if (button.ariaBusy === "true") return
    button.ariaBusy = "true"
    failure.hidden = true
    try {
      await navigator.share(data)
    } catch (error) {
      if (error.name !== "AbortError") failure.hidden = false
    } finally {
      button.ariaBusy = "false"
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
