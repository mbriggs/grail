export function editKeys(root) {
  root.addEventListener("keydown", event => {
    const editor = event.target.closest("textarea, lexxy-editor")
    if (!editor || event.isComposing || editor.hasOpenPrompt) return
    const save = event.key === "Enter" && (event.metaKey || event.ctrlKey)
    if (!save && event.key !== "Escape") return
    event.preventDefault()
    event.stopPropagation()
    if (save) editor.closest("form").requestSubmit()
    else editor.closest("turbo-frame").querySelector(".edit-close").click()
  }, true)
}
