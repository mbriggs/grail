import {editKeys} from "./edit-keys.js"

// A direct visit submits ordinary HTML forms. In a room Turbo handles
// the confirmation and the frame stays in the timeline.
const frame = document.querySelector("turbo-frame.message__body")
editKeys(frame)
frame.addEventListener("submit", event => {
  const question = event.submitter?.dataset.turboConfirm
  if (question && !window.confirm(question)) event.preventDefault()
})
import("./editor.js").then(({edit}) => edit(frame), () => {})
