const gallery = document.querySelector("trix-editor")
const form = gallery.closest("form")
const save = form.querySelector("[type=submit]")
let pending = 0
form.addEventListener("submit", event => {
  if (pending) event.preventDefault()
})
gallery.addEventListener("trix-attachment-add", event => {
  const {attachment} = event
  if (!attachment.file) return
  pending++
  save.disabled = true
  const status = form.querySelector("output")
  status.textContent = ""
  const upload = new ActiveStorage.DirectUpload(attachment.file, gallery.dataset.directUploadUrl, null, {}, "sha256")
  upload.create((error, blob) => {
    if (error) {
      attachment.remove()
      status.textContent = "Photo upload failed."
    } else {
      attachment.setAttributes({sgid: "upload:" + blob.signed_id, url: location.pathname + "/preview/" + blob.signed_id})
    }
    save.disabled = --pending !== 0
  })
})
