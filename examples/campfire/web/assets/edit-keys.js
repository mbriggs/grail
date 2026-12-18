export function editKeys(root) {
  root.addEventListener("keydown", event => {
    const save = event.key === "Enter" && (event.metaKey || event.ctrlKey)
    if (!save && event.key !== "Escape") return
    const editor = event.target.closest(".message__body-content--editing")
    // Delete has its own form. Shortcuts always belong to the text edit.
    const form = editor?.querySelector(".save-edit")?.form
    if (!form || event.isComposing || event.target.closest("lexxy-editor")?.hasOpenPrompt) return
    event.preventDefault()
    event.stopPropagation()
    if (save) form.requestSubmit()
    else editor.querySelector(".edit-close").click()
  }, true)
}
