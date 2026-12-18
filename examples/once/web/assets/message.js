import "./audio.js"
import "./boosts.js"

const clock = new Intl.DateTimeFormat(undefined, {timeStyle:"short"})
const day = new Intl.DateTimeFormat(undefined, {dateStyle:"long"})
const dateTime = new Intl.DateTimeFormat(undefined, {dateStyle:"short", timeStyle:"short"})

// The browser owns the time zone, including for posts received over Cable.
customElements.define("message-meta", class extends HTMLElement {
  connectedCallback() {
    const stamp = this.querySelector("time")
    const sent = new Date(stamp.dateTime)
    stamp.textContent = clock.format(sent)
    stamp.title = dateTime.format(sent)
    const post = this.closest("article")
    post.classList.toggle("message--me", post.dataset.creator === post.parentElement.dataset.viewer)
    if (!post.parentElement.hasAttribute("data-stream")) return
    post.dataset.day = day.format(sent)
    post.querySelector(".message__day-separator span").textContent = post.dataset.day
    post.dataset.sent = sent.getTime()
    group(post)
    group(post.nextElementSibling)
  }
})

export function group(post) {
  if (!post?.dataset.sent) return
  const previous = post.previousElementSibling?.dataset
  post.classList.toggle("message--first-of-day", previous?.day !== post.dataset.day)
  post.classList.toggle("message--threaded", previous?.creator === post.dataset.creator &&
    Math.abs(post.dataset.sent - previous.sent) <= 300000)
}

// History, cable replacements and the detail page all mount this element.
// Message links navigate outside the editing frame.
customElements.define("message-content", class extends HTMLElement {
  connectedCallback() {
    for (const link of this.querySelectorAll("a[href]")) {
      link.target = link.origin === location.origin ? "_top" : "_blank"
    }
  }
})

customElements.define("message-sound", class extends HTMLElement {
  connectedCallback() {
    this.querySelector("button").onclick = () => this.play()
  }

  play() {
    // Browsers can block autoplay. The button still works on a user gesture.
    new Audio(this.dataset.src).play().catch(() => {})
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
      this.copyAttempt = null
      if (event.newState === "closed") return this.dispose?.()
      const article = this.closest("article")
      if (!this.querySelector("form")) {
        this.append(document.getElementById("quick-boosts").content.cloneNode(true))
        const menu = this.querySelector(".message__actions-menu")
        menu.append(...this.querySelectorAll(":scope > a"))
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
        const href = article.querySelector(".permalink").href
        const attempt = this.copyAttempt = Symbol()
        copy.textContent = "Copy link"
        try {
          await navigator.clipboard.writeText(href)
          if (this.copyAttempt === attempt) copy.textContent = "Copied"
        } catch {
          if (this.copyAttempt === attempt) window.prompt("Copy link", href)
        }
      }
      const file = article.querySelector("message-file a.message-file")
      if (file) {
        this.querySelector(".reply")?.remove()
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
    this.copyAttempt = null
    this.dispose?.()
  }
})

// Leave the download link usable without script or a native share sheet.
customElements.define("message-file", class extends HTMLElement {
  connectedCallback() {
    // A streamed replacement invalidates the open menu's download and share targets.
    this.closest("article")?.querySelector("message-actions:popover-open")?.hidePopover()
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
