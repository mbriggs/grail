// Each opening owns its download and retry. Removing a card during a live
// edit also closes its viewer, even when the message ID stays the same.
customElements.define("campfire-picture", class extends HTMLElement {
  connectedCallback() {
    this.querySelector("a").onclick = event => {
      if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
      event.preventDefault()
      const viewer = document.querySelector("#picture-viewer").content.firstElementChild.cloneNode(true)
      const picture = this.querySelector("img")
      const url = this.dataset.file
      viewer.querySelector("img").src = picture.src
      viewer.querySelector("img").alt = picture.alt
      viewer.querySelector("a").href = url
      document.body.append(viewer)
      this.viewer = viewer
      const download = new AbortController()
      viewer.onclose = () => {
        download.abort()
        viewer.remove()
        if (this.viewer === viewer) this.viewer = null
      }
      viewer.showModal()
      enableSharing(viewer, url, picture.alt, download.signal)
    }
  }

  disconnectedCallback() {
    this.viewer?.close()
  }
})

function enableSharing(viewer, url, name, signal) {
  const types = {png: "image/png", jpg: "image/jpeg", jpeg: "image/jpeg", gif: "image/gif", webp: "image/webp"}
  const type = types[name.slice(name.lastIndexOf(".") + 1).toLowerCase()]
  if (typeof type !== "string" || !navigator.share || !navigator.canShare?.({files: [new File([], name, {type})]})) return

  const button = viewer.querySelector("button")
  button.hidden = false
  let ready
  button.onclick = async () => {
    if (button.disabled) return
    button.disabled = true
    button.ariaBusy = "true"
    let file = ready
    let label = "Share"
    try {
      if (!file) {
        button.textContent = "Downloading…"
        const response = await fetch(url, {signal, redirect: "error", mode: "same-origin"})
        if (response.status !== 200 || response.headers.get("X-File-Type") !== type) throw new Error("Invalid picture")
        file = new File([await response.blob()], name, {type})
      }
      if (!viewer.open) return
      button.textContent = "Sharing…"
      await navigator.share({files: [file]})
    } catch (error) {
      // A long download may outlive the browser's user activation.
      if (file && !ready && error.name === "NotAllowedError") {
        ready = file
        label = "Ready, tap to share"
        return
      }
      if (error.name !== "AbortError") label = "Couldn't share this file"
    } finally {
      button.textContent = label
      button.disabled = false
      button.ariaBusy = "false"
    }
    ready = null
  }
}
