// Delegate once so edits loaded into a Turbo frame get the same shortcuts.
document.addEventListener("keydown", event => {
  if (event.isComposing || event.shiftKey || event.altKey) return
  const save = event.key === "Enter" && event.ctrlKey !== event.metaKey
  const cancel = event.key === "Escape" && !event.ctrlKey && !event.metaKey
  if (!save && !cancel) return
  const editor = event.target.closest("[data-edit-keys]")
  if (!editor || event.target.closest("lexxy-editor")?.hasOpenPrompt) return
  // A message editor also contains a delete form. Never submit it by shortcut.
  const form = editor.form ?? editor.querySelector(".save-edit")?.form
  const close = editor.querySelector(".edit-close")
  if (!form || (cancel && !close)) return
  event.preventDefault()
  event.stopPropagation()
  if (save) form.requestSubmit()
  else close.click()
}, true)
