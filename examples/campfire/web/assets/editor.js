for (const editor of document.querySelectorAll(".editor")) {
  const form = editor.closest("form")
  const input = editor.querySelector("textarea")
  const field = editor.querySelector(".editable")
  const tools = editor.querySelector(".tools")
  if (!field.isContentEditable || !document.execCommand) continue
  input.hidden = true
  field.hidden = tools.hidden = false

  // Keep selection in the editor while a toolbar button is pressed.
  tools.addEventListener("mousedown", event => event.preventDefault())
  tools.addEventListener("click", event => {
    const command = event.target.closest("button")?.dataset.command
    if (!command) return
    field.focus()
    let value = null
    if (command === "createLink") {
      value = window.prompt("Link address", "https://")
      if (!value || !/^https?:\/\//i.test(value)) return
    }
    if (command === "formatBlock") value = "pre"
    document.execCommand(command, false, value)
  })
  field.addEventListener("paste", event => {
    event.preventDefault()
    document.execCommand("insertText", false, event.clipboardData.getData("text/plain"))
  })
  field.addEventListener("drop", event => event.preventDefault())

  const file = editor.querySelector("input[type=file]")
  const remove = form.querySelector("[name='message[remove_attachment]']")
  const alert = editor.querySelector("[role=alert]")
  remove?.addEventListener("change", () => {
    if (remove.checked) {
      file.value = ""
      file.setCustomValidity("")
    }
  })
  file.addEventListener("change", () => {
    if (file.files.length && remove) remove.checked = false
    file.setCustomValidity(file.files[0]?.size > 5 * 1024 * 1024 ? "Choose a file up to 5 MiB." : "")
    file.reportValidity()
  })
  form.addEventListener("submit", event => {
    const attached = file.files.length || (remove && !remove.checked)
    let error = ""
    if (!attached && !field.innerText.trim()) error = "Write a message or attach a file."
    if (new TextEncoder().encode(field.innerHTML).length > 32768) error = "Shorten your message to 32 KiB including formatting."
    alert.hidden = !error
    alert.textContent = error
    if (error) {
      event.preventDefault()
      field.focus()
    }
  })
  form.addEventListener("formdata", event => {
    event.formData.set("message[format]", "html")
    event.formData.set("message[body]", field.innerHTML)
  })
}
