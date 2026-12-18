// Turbo frames take over submission and stop propagation as the event bubbles.
document.addEventListener("submit", event => {
  // requestSubmit() can submit a destructive form without a button.
  const button = event.submitter ?? event.target.querySelector("button[data-confirm]")
  const question = button?.dataset.confirm
  if (question && !window.confirm(question)) event.preventDefault()
}, {capture:true})
