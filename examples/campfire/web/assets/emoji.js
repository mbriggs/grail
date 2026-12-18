import "./frames.js"
import "./confirm.js"

// Turbo replaces the form on success and just the errors on failure.
document.addEventListener("change", event => {
  const field = event.target
  if (!field.matches("#add-emoji input[type=file]")) return
  const file = field.files[0]
  const type = field.form.querySelector('[data-error="type"]')
  const size = field.form.querySelector('[data-error="size"]')
  type.hidden = !file || field.accept.split(",").includes(file.type)
  size.hidden = !file || file.size <= 128 * 1024
  const error = [type,size].find(alert => !alert.hidden)
  field.setCustomValidity(error?.querySelector(".txt-negative").textContent || "")
  const preview = field.closest("label").querySelector("img")
  if (preview.src.startsWith("blob:")) URL.revokeObjectURL(preview.src)
  preview.src = file && !error ? URL.createObjectURL(file) : "/assets/boost.svg"
})
