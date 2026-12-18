// A clipboard result belongs to the last click on this opening of the menu.
export function copyButton(button, source) {
  const label = button.querySelector("span") || button
  const initial = label.textContent
  let latest
  function reset() {
    latest = null
    button.classList.remove("btn--success")
    label.textContent = initial
  }
  button.onclick = async () => {
    reset()
    const attempt = latest = Symbol()
    const text = source.value ?? source.href
    try {
      await navigator.clipboard.writeText(text)
      if (latest !== attempt) return
      button.classList.add("btn--success")
      label.textContent = "Copied"
    } catch {
      if (latest !== attempt) return
      if (source.select) {
        source.select()
        label.textContent = "Copy selection"
      } else window.prompt(initial, text)
    }
  }
  return reset
}
