import {cable} from "./frames.js"

export const consumer = await cable.getConsumer()
const {connection} = consumer
const {monitor} = connection

// A restored page has a closed socket and may have missed changes to
// both its data and the viewer's access while it was in browser history.
addEventListener("pagehide", () => consumer.disconnect())
addEventListener("pageshow", event => { if (event.persisted) location.reload() })

// The pinned Action Cable client queues a visibility check that can reopen
// a socket after a terminal disconnect. Install our check before the first
// subscription so the monitor registers and removes the same listener.
monitor.visibilityDidChange = () => {
  if (document.visibilityState === "visible") setTimeout(wake, 200)
}
addEventListener("online", wake)

function wake() {
  if (!monitor.isRunning() || document.visibilityState !== "visible") return
  if (!connection.isOpen()) consumer.connect()
  else if (monitor.connectionIsStale()) connection.close()
}
