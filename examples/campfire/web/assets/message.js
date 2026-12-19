import {copyButton} from "./copy.js"
import {shareButton} from "./viewer.js"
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
    // A live edit can add, replace or remove the file behind an open menu.
    const menu = this.closest("article")?.querySelector("message-actions:popover-open")
    if (menu && (this.querySelector("message-file") || menu.querySelector("a[download]"))) menu.hidePopover()
    // A cached message is shared. Match the resolved identity here, even
    // when an edit replaces only the body and leaves the article in place.
    const viewer = this.closest("[data-viewer]")?.dataset.viewer
    this.classList.toggle("message--mentioned", !!viewer && !!this.querySelector(`[data-mention="${viewer}"]`))
    for (const link of this.querySelectorAll("a[href]")) {
      link.target = link.origin === location.origin ? "_top" : "_blank"
    }
    if (this.closest("[data-stream]")) {
      for (const block of this.querySelectorAll("pre")) formatCode(block)
    }
  }
})

// Lexxy uses breaks, older posts use newlines. Leave rich content intact.
async function formatCode(block) {
  for (const br of block.querySelectorAll("br")) br.replaceWith("\n")
  if (block.childElementCount || block.dataset.highlighted) return
  const module = await import("./highlight.min.js").catch(() => null)
  if (!module || !block.isConnected || block.dataset.highlighted) return
  const hljs = module.default
  const language = block.dataset.language
  if (language && hljs.getLanguage(language)) block.classList.add("language-" + language)
  hljs.highlightElement(block)
}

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
      if (event.newState === "closed") return this.dispose?.()
      const article = this.closest("article")
      if (!this.querySelector("form")) {
        this.append(document.getElementById("quick-boosts").content.cloneNode(true))
        const menu = this.querySelector(".message__actions-menu")
        menu.append(...this.querySelectorAll(":scope > a"))
        const form = menu.querySelector("form")
        const list = article.querySelector("[data-boosts]")
        form.dataset.turboFrame = list.id
        form.action = list.dataset.boosts
        const add = list.querySelector(".boost-add")
        const boost = form.querySelector(".new-boost")
        boost.href = add.href
        boost.dataset.turboFrame = add.dataset.turboFrame
        form.onsubmit = () => this.hidePopover()
      }
      const copy = this.querySelector(".copy-link")
      const reset = copyButton(copy, article.querySelector(".permalink"))
      this.dispose = reset
      const file = article.querySelector("message-file a.message-file")
      if (file) {
        const download = document.createElement("a")
        download.href = file.href
        download.download = file.download
        download.textContent = "Download"
        copy.after(download)
        const cancel = shareButton(download, "Share", file.closest("message-file").dataset.type)
        this.dispose = () => {
          reset()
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
