const editor = document.querySelector('textarea[name="account[custom_styles]"]')
editor.addEventListener("keydown", event => {
  if (event.key === "Enter" && (event.ctrlKey || event.metaKey)) {
    event.preventDefault()
    editor.form.requestSubmit()
  }
})
