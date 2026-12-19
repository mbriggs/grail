const form = document.querySelector("#import form")
const input = form.querySelector("input[type=file]")
const zone = form.querySelector(".import__drop")
const error = form.querySelector("[role=alert]")
const button = form.querySelector("button")
button.hidden = true
input.addEventListener("change", () => {
  if (input.files.length) form.requestSubmit()
})
form.addEventListener("submit", event => {
  event.preventDefault()
  if (input.disabled) return
  const file = input.files[0]
  const xhr = new XMLHttpRequest()
  xhr.open("POST", form.action)
  xhr.setRequestHeader("Content-Type", "application/octet-stream")
  xhr.setRequestHeader("X-CSRF-Token", form.elements.authenticity_token.value)
  input.disabled = true
  error.textContent = ""
  zone.classList.add("import__drop--uploading")
  zone.querySelector(".import__name").textContent = file.name
  xhr.upload.onprogress = e => {
    if (e.lengthComputable) zone.style.setProperty("--upload-progress", e.loaded / e.total * 100 + "%")
  }
  xhr.onloadend = () => {
    if (xhr.status === 200 && xhr.responseURL) return location.assign(xhr.responseURL)
    zone.classList.remove("import__drop--uploading")
    zone.style.removeProperty("--upload-progress")
    input.disabled = false
    input.value = ""
    error.textContent = "Upload failed. Choose the export to try again."
  }
  xhr.send(file)
})
