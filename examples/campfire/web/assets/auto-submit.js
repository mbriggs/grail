document.addEventListener("change", event => {
  const input = event.target
  if (input.matches("input[data-auto-submit]") && (!input.files || input.files.length)) {
    input.form.requestSubmit()
  }
})
