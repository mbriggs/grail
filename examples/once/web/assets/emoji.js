import "./frames.js"
import "./confirm.js"

// Turbo replaces the form after a successful upload.
document.addEventListener("change", event => {
  const field = event.target
  if (!field.matches("#add-emoji input[type=file]")) return
  const preview = field.form.querySelector("img")
  const file = field.files[0]
  const message = !file ? "" : file.size > 128 * 1024 ? "Use an image smaller than 128 KB" :
    field.accept.split(",").includes(file.type) ? "" : "Use a PNG, GIF, JPEG or WebP image"
  field.setCustomValidity(message)
  document.getElementById("custom_emoji_errors").textContent = message
  if (preview.src) URL.revokeObjectURL(preview.src)
  preview.hidden = !file || !!message
  if (!preview.hidden) preview.src = URL.createObjectURL(file)
})
