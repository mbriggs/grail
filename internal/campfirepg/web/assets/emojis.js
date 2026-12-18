for (const form of document.querySelectorAll(".remove-emoji")) {
  form.onsubmit = () => confirm("Remove this emoji?")
}

const form = document.querySelector("#add-emoji")
if (form) {
  const image = form.querySelector("input[type=file]")
  const preview = form.querySelector("img")
  const errors = document.querySelector("#custom_emoji_errors")
  image.onchange = () => {
    URL.revokeObjectURL(preview.src)
    preview.hidden = true
    const file = image.files[0]
    const message = file?.size > 128 * 1024 ? "Use an image smaller than 128 KB" : ""
    image.setCustomValidity(message)
    errors.textContent = message
    if (!file || message) return
    preview.src = URL.createObjectURL(file)
    preview.hidden = false
  }

  form.onsubmit = async event => {
    event.preventDefault()
    const button = form.querySelector("button")
    button.disabled = true
    try {
      const response = await fetch(form.action, {
        method: "POST", body: new FormData(form), headers: {Accept: "text/vnd.turbo-stream.html"}
      })
      if (response.redirected) return location.assign(response.url)
      if (response.status !== 422) throw new Error()
      const doc = new DOMParser().parseFromString(await response.text(), "text/html")
      errors.replaceChildren(doc.querySelector("template").content.querySelector("[role=alert]"))
    } catch {
      errors.textContent = "Could not add emoji. Please try again."
    } finally {
      button.disabled = false
    }
  }
}
