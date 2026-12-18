import {Turbo, cable} from "./turbo.min.js"

// Keep normal navigation outside Turbo frames.
Turbo.session.drive = false

// Only visibility changes reach the sidebar stream. Tell sibling tabs
// which bell to refresh, leaving the server to supply its current state.
const session = document.querySelector('meta[name="session"]')?.content
if (session && window.BroadcastChannel) {
  const bells = new BroadcastChannel("involvement:" + session)
  document.addEventListener("turbo:submit-end", event => {
    const frame = event.target.closest("turbo-frame.involvement")
    if (frame && event.detail.success) bells.postMessage(frame.id)
  })
  bells.onmessage = ({data}) => {
    const frame = document.getElementById(data)
    const form = frame?.querySelector("form")
    if (form && frame.matches("turbo-frame.involvement")) frame.src = form.action
  }
}

export {Turbo, cable}
