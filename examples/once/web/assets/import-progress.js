import {cable} from "./frames.js"

const status = document.querySelector("[data-import-status]")
const consumer = await cable.getConsumer()
let fetching = false, dirty = false

// Read again on confirmation to close the gap between rendering the
// page and subscribing. Collapse bursts without losing the last update.
async function refresh() {
  dirty = true
  if (fetching) return
  fetching = true
  try {
    while (dirty) {
      dirty = false
      const response = await fetch(location.href, {cache:"no-store"})
      if (response.redirected || !response.ok) return location.reload()
      const doc = new DOMParser().parseFromString(await response.text(), "text/html")
      const next = doc.querySelector("[data-import-status]")
      if (next?.dataset.importStatus !== status.dataset.importStatus) return location.reload()
      status.textContent = next.textContent
      status.dataset.connected = ""
    }
  } catch {
    // The page refresh timer covers a dropped connection or stalled job.
  } finally {
    fetching = false
  }
}

consumer.subscriptions.create("ImportsChannel", {
  connected: refresh,
  received: refresh,
  disconnected() { delete status.dataset.connected },
  rejected() { location.reload() }
})
addEventListener("pagehide", () => consumer.disconnect())
