import "./frames.js"
import "./confirm.js"
import {previewImage} from "./upload-preview.js"

// Turbo replaces the form on success and just the errors on failure.
document.addEventListener("change", event => {
  const field = event.target
  if (!field.matches("#add-emoji input[type=file]")) return
  const file = field.files[0]
  const type = field.form.querySelector('[data-error="type"]')
  const size = field.form.querySelector('[data-error="size"]')
  type.hidden = !file || field.accept.split(",").includes(file.type)
  size.hidden = !file || file.size <= Number(field.dataset.maxSize)
  const error = [type,size].find(alert => !alert.hidden)
  field.setCustomValidity(error?.querySelector(".txt-negative").textContent || "")
  previewImage(field.closest("label").querySelector("img"), error ? null : file)
})
