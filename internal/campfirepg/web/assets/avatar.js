const preview = document.querySelector("#preview")
document.querySelector('input[type="file"]').addEventListener("change", event => {
  const file = event.target.files[0]
  if (preview.src.startsWith("blob:")) URL.revokeObjectURL(preview.src)
  preview.src = file ? URL.createObjectURL(file) : "/assets/default-avatar.svg"
})
