import "./auto-submit.js"
import {previewImage} from "./upload-preview.js"

document.addEventListener("change", event => {
  const input = event.target
  if (!input.matches("input[type=file][data-preview]")) return
  previewImage(document.getElementById(input.dataset.preview), input.files[0])
})
