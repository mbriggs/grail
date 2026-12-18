import "./confirm.js"
import "./edit-keys.js"

const frame = document.querySelector("turbo-frame.message__body")
import("./editor.js").then(({edit}) => edit(frame), () => {})
