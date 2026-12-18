// Hide labels without disabling the controls. Checked people outside the
// current filter must still be submitted when membership is replaced.
{
  const search = document.querySelector("#search")
  const people = Array.from(search.closest("fieldset").querySelectorAll("label"),
    label => [label, label.querySelector("span").textContent.toLowerCase()])
  search.hidden = false
  search.onkeydown = event => {
    if (event.key === "Enter" && !event.isComposing) event.preventDefault()
  }
  search.oninput = () => {
    const filter = search.value.toLowerCase()
    for (const [label, name] of people) label.hidden = !name.includes(filter)
  }
}
