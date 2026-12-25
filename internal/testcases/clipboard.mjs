// Gives each page of a context its own clipboard. The real one belongs to the whole
// machine, so tests running side by side would read each other's text and replace
// whatever the developer had copied. Call it before the first page loads.
export function privateClipboard(context) {
  return context.addInitScript(() => {
    if (typeof Clipboard === "undefined") return
    let text = ""
    Clipboard.prototype.writeText = async value => {
      // Chrome refuses a write that no click or key press asked for.
      if (!navigator.userActivation.isActive) throw new DOMException("No user activation", "NotAllowedError")
      text = String(value)
    }
    Clipboard.prototype.readText = async () => text
  })
}
