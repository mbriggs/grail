import "./audio.js"
import "./boosts.js"

// History, cable replacements and the detail page all mount this element.
// Message links navigate outside the editing frame.
customElements.define("message-content", class extends HTMLElement {
  connectedCallback() {
    for (const link of this.querySelectorAll("a[href]")) {
      link.target = link.origin === location.origin ? "_top" : "_blank"
    }
  }
})

// The browser owns dismissal, focus restoration and positioning. A message
// carries no reaction forms until its options are requested.
customElements.define("message-actions", class extends HTMLElement {
  connectedCallback() {
    this.onclick = event => {
      if (event.target.matches(".reply, .edit-message, .new-boost")) this.hidePopover()
    }
    this.onbeforetoggle = event => {
      if (event.newState === "closed") return this.dispose?.()
      const article = this.closest("article")
      if (!this.querySelector("form")) {
        this.append(document.getElementById("quick-boosts").content.cloneNode(true))
        const menu = this.querySelector(".message__actions-menu")
        menu.append(this.querySelector(".edit-message"))
        if (article.querySelector("message-file")) menu.querySelector(".reply").remove()
        const form = menu.querySelector("form")
        form.dataset.turboFrame = "boosting_message_" + article.dataset.messageId
        form.action = "/messages/" + article.dataset.messageId + "/boosts"
        const boost = form.querySelector(".new-boost")
        boost.href = form.action + "/new"
        boost.dataset.turboFrame = "new_boost_message_" + article.dataset.messageId
        form.onsubmit = () => this.hidePopover()
      }
      const copy = this.querySelector(".copy-link")
      copy.textContent = "Copy link"
      copy.onclick = async () => {
        const link = article.querySelector(".permalink")
        try {
          await navigator.clipboard.writeText(link.href)
          copy.textContent = "Copied"
        } catch {
          window.prompt("Copy link", link.href)
        }
      }
      const file = article.querySelector("message-file a.message-file")
      if (file) {
        const download = document.createElement("a")
        download.href = file.href
        download.download = file.download
        download.textContent = "Download"
        copy.after(download)
        const cancel = shareButton(download, "Share", file.closest("message-file").dataset.type)
        this.dispose = () => {
          cancel?.()
          download.remove()
        }
      }
    }
  }

  disconnectedCallback() {
    this.dispose?.()
  }
})

// Leave the download link usable without script or a native share sheet.
customElements.define("message-file", class extends HTMLElement {
  connectedCallback() {
    const link = this.querySelector("a[download]")
    if (link.querySelector("img")) {
      link.onclick = event => {
        event.preventDefault()
        const dialog = document.querySelector("#image-viewer").content.firstElementChild.cloneNode(true)
        const image = dialog.querySelector("img")
        image.alt = link.download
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

function shareButton(link, label, type = link.closest("message-file").dataset.type) {
  const name = link.download
  if (!navigator.canShare?.({files:[new File([], name, {type})]})) return

  const button = document.createElement("button")
  button.type = "button"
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
      await navigator.share({files:[file]})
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
