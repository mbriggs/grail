export function previewImage(preview, file) {
  const original = preview.dataset.original ??= preview.src
  if (!file) {
    preview.src = original
    return
  }
  const url = URL.createObjectURL(file)
  preview.src = url
  preview.decode().catch(() => {
    if (preview.src === url) preview.src = original
  }).finally(() => URL.revokeObjectURL(url))
}
