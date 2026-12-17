document.addEventListener("change", event => {
  const input = event.target
  if (!input.matches('input[type=file][name="user[avatar]"]')) return
  const preview = document.querySelector("#preview")
  if (!preview) return
  const original = preview.dataset.original ??= preview.src
  const file = input.files[0]
  if (!file) {
    preview.src = original
    return
  }
  const url = URL.createObjectURL(file)
  preview.src = url
  if (input.hasAttribute("data-auto-submit")) input.form.requestSubmit()
  preview.decode().catch(() => {
    if (preview.src === url) preview.src = original
  }).finally(() => URL.revokeObjectURL(url))
})
