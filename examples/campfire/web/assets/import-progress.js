import {consumer} from "./connection.js"

const status = document.querySelector("[data-import-status]")
let fetching = false, dirty = false, retrying = false

// A retry redirects back here and broadcasts before the redirect arrives.
// Only the other tabs need to reload in response to that broadcast.
status.closest("section").addEventListener("submit", event => {
  retrying = !event.defaultPrevented
})

function reload() {
  if (!retrying) location.reload()
}

// Read again on confirmation to close the gap between rendering the
// page and subscribing. Collapse bursts without losing the last update.
async function refresh() {
  dirty = true
  if (fetching || retrying) return
  fetching = true
  try {
    while (dirty) {
      dirty = false
      const response = await fetch(location.href, {cache:"no-store"})
      if (response.redirected || !response.ok) return reload()
      const doc = new DOMParser().parseFromString(await response.text(), "text/html")
      const next = doc.querySelector("[data-import-status]")
      if (next?.dataset.importStatus !== status.dataset.importStatus) return reload()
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
  rejected: reload
})
