export function editKeys(root) {
  root.addEventListener("keydown", event => {
    const save = event.key === "Enter" && (event.metaKey || event.ctrlKey)
    if (!save && event.key !== "Escape") return
    const form = event.target.closest(".message__body-content--editing > form")
    if (!form || event.isComposing || event.target.closest("lexxy-editor")?.hasOpenPrompt) return
    event.preventDefault()
    event.stopPropagation()
    if (save) form.requestSubmit()
    else form.closest("turbo-frame").querySelector(".edit-close").click()
  }, true)
}
