const copy = document.querySelector("#copy")
const link = document.querySelector("#invite_url")
copy.addEventListener("click", async () => {
  link.select()
  try {
    await navigator.clipboard.writeText(link.value)
    copy.textContent = "Link copied"
  } catch {
    copy.textContent = "Copy the selected link"
  }
})
