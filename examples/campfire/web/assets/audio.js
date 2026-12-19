// Timelines can contain an entire page of recordings. Only ask for
// duration when a player enters view, including newly streamed messages.
const visiblePlayers = new IntersectionObserver(entries => {
  for (const {target, isIntersecting} of entries) {
    if (!isIntersecting || !target.isConnected) continue
    visiblePlayers.unobserve(target)
    const audio = target.querySelector("audio")
    audio.preload = "metadata"
    const source = audio.querySelector("source")
    if (source && audio.readyState === 0 && audio.paused) {
      audio.load()
    }
  }
})

export function audioTime(seconds) {
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor(seconds / 60) % 60
  const pad = n => String(n).padStart(2, "0")
  return (hours ? hours + ":" + pad(minutes) : minutes) + ":" + pad(Math.floor(seconds % 60))
}

customElements.define("campfire-audio", class extends HTMLElement {
  connectedCallback() {
    const audio = this.querySelector("audio")
    // WebKit needs a typed source for fragmented MP4. Let the browser
    // sniff types it doesn't recognize (e.g. audio/wave in Chromium).
    const source = audio.querySelector("source")
    if (source?.type && !audio.canPlayType(source.type)) source.removeAttribute("type")
    const measured = Number(this.dataset.duration) || 0
    if (!measured) visiblePlayers.observe(this)
    if (!audio.controls) return

    const toggle = document.createElement("button")
    toggle.type = "button"
    toggle.className = "btn btn--icon"
    const name = document.createElement("bdi")
    name.textContent = name.title = this.dataset.name
    const position = document.createElement("input")
    position.type = "range"
    position.step = "any"
    position.ariaLabel = "Position in " + this.dataset.name
    const time = document.createElement("span")
    this.append(toggle, name, time, position)

    const label = () => {
      toggle.classList.toggle("playing", !audio.paused)
      toggle.ariaLabel = (audio.paused ? "Play " : "Pause ") + this.dataset.name
    }
    const showPosition = () => {
      position.value = audio.currentTime
      time.textContent = position.ariaValueText = audioTime(audio.currentTime)
    }
    const showDuration = () => {
      const duration = Number.isFinite(audio.duration) ? audio.duration : measured
      position.max = duration
      showPosition()
      if (!audio.currentTime) time.textContent = audioTime(duration)
    }
    toggle.onclick = () => {
      if (audio.paused) audio.play().catch(label)
      else audio.pause()
    }
    position.oninput = () => {
      audio.currentTime = Number(position.value)
      showPosition()
    }
    audio.onplay = audio.onpause = label
    audio.ontimeupdate = showPosition
    audio.ondurationchange = showDuration
    audio.onerror = () => { this.hidden = true }
    audio.controls = false
    label()
    showDuration()
  }

  disconnectedCallback() {
    const audio = this.querySelector("audio")
    visiblePlayers.unobserve(this)
    audio.pause()
  }
})
