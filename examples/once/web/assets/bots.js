for (const button of document.querySelectorAll(".bot button")) {
  button.onclick = async () => {
    const input = button.previousElementSibling
    try {
      await navigator.clipboard.writeText(input.value)
      button.textContent = "Copied"
    } catch {
      input.select()
      button.textContent = "Copy selection"
    }
  }
}
