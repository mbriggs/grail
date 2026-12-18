document.addEventListener("change", event => {
  const input = event.target
  if (input.matches("input[data-auto-submit]") && (!input.files || input.files.length)) {
    input.form.requestSubmit()
  }
})

// Keep keyboard navigation inside a group of switches across frame replacement.
document.addEventListener("turbo:before-frame-render", event => {
  if (!event.target.querySelector("input[type=checkbox][data-auto-submit]")) return
  const render = event.detail.render
  event.detail.render = (frame, next) => {
    const active = document.activeElement
    const restore = frame.contains(active) && active.matches("input[type=checkbox][data-auto-submit]")
    render(frame, next)
    if (restore) frame.querySelector(`input[type=checkbox][name="${CSS.escape(active.name)}"]`)?.focus({preventScroll:true})
  }
})
