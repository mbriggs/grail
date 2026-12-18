import "./audio.js"

// Leave the download link usable without script or a native share sheet.
customElements.define("message-file", class extends HTMLElement {
  connectedCallback() {
    // A streamed replacement invalidates the open menu's download and share targets.
    this.closest("article")?.querySelector("message-actions:popover-open")?.hidePopover()
    const link = this.querySelector("a[download]")
    const preview = link.querySelector("img")
    if (preview) {
      link.onclick = event => {
        event.preventDefault()
        const dialog = document.querySelector("#image-viewer").content.firstElementChild.cloneNode(true)
        const image = dialog.querySelector("img")
        image.alt = link.download
        // Some browsers can display only the processed preview (e.g. TIFF).
        image.addEventListener("error", () => { image.src = preview.src }, {once:true})
        image.src = link.href
        const download = dialog.querySelector("a")
        download.href = link.href
        download.download = link.download
        this.append(dialog)
        const dispose = shareButton(download, "Share file")
        dialog.onclose = () => {
          dispose?.()
          dialog.remove()
        }
        dialog.showModal()
      }
    } else {
      this.dispose = shareButton(link, "Share " + link.download)
    }
  }

  disconnectedCallback() {
    this.querySelector("dialog")?.close()
    this.dispose?.()
  }
})

export function shareButton(link, label, type = link.closest("message-file").dataset.type) {
  const name = link.download
  const payload = file => ({title:name, files:[file]})
  if (!navigator.canShare?.(payload(new File([], name, {type})))) return

  const button = document.createElement("button")
  button.type = "button"
  button.className = "share-file"
  button.textContent = label
  link.after(button)
  const lifetime = new AbortController()
  let ready
  let busy = false
  button.onclick = async () => {
    if (busy) return
    busy = true
    const retry = !!ready
    let file = ready
    ready = null
    try {
      if (!retry) {
        button.ariaBusy = "true"
        button.textContent = "Downloading…"
        const parts = await download(link.href, lifetime.signal, percent => {
          button.textContent = "Downloading… " + percent + "%"
        })
        file = new File(parts, name, {type})
      }
      if (!button.getClientRects().length) return
      button.ariaBusy = "false"
      button.textContent = label
      await navigator.share(payload(file))
    } catch (error) {
      if (file && !retry && error.name === "NotAllowedError" && button.getClientRects().length) {
        ready = file
        button.textContent = "Ready, tap to share"
      } else {
        button.textContent = error.name === "AbortError" ? label : "Couldn't share this file"
      }
    } finally {
      busy = false
      button.ariaBusy = "false"
    }
  }
  return () => {
    lifetime.abort()
    ready = null
    button.remove()
  }
}

async function download(url, signal, progress) {
  const response = await fetch(url, {signal, mode:"same-origin", redirect:"error"})
  if (response.status !== 200 || response.headers.get("Content-Type") !== "application/octet-stream") {
    throw new Error("Download failed")
  }
  const size = Number(response.headers.get("Content-Length"))
  const reader = response.body.getReader()
  const parts = []
  let received = 0
  for (;;) {
    const {done, value} = await reader.read()
    if (done) return parts
    parts.push(value)
    received += value.length
    if (size) progress(Math.min(100, Math.floor(100 * received / size)))
  }
}
