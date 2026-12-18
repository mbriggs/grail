import "./confirm.js"
import {editKeys} from "./edit-keys.js"

const frame = document.querySelector("turbo-frame.message__body")
editKeys(frame)
import("./editor.js").then(({edit}) => edit(frame), () => {})
