for (const editor of document.querySelectorAll(".editor")) {
  const form = editor.closest("form")
  const input = editor.querySelector("textarea")
  const field = editor.querySelector(".editable")
  const tools = editor.querySelector(".tools")
  const formatting = editor.querySelector("details")
  if (!field.isContentEditable || !document.execCommand) continue
  input.hidden = true
  field.hidden = formatting.hidden = false

  const compose = form.matches(".compose")
  const touch = "ontouchstart" in window || navigator.maxTouchPoints > 0
  if (!touch && document.activeElement === document.body) field.focus({preventScroll: true})
  formatting.addEventListener("toggle", () => field.focus())
  field.addEventListener("keydown", event => {
    if (event.defaultPrevented || event.isComposing) return
    if (event.key === "Escape" && !compose) {
      document.querySelector("#cancel-edit").click()
      return
    }
    if (event.key !== "Enter" || (compose && touch)) return
    const quickReply = compose && !formatting.open && !event.shiftKey
    if (!quickReply && !event.ctrlKey && !event.metaKey) return
    event.preventDefault()
    if (!event.repeat && !form.inert) form.requestSubmit()
  })

  if (compose) {
    // Delegate to the stable conversation because streams replace cards.
    const room = document.querySelector("#conversation")
    room.classList.add("can-reply")
    room.addEventListener("click", event => {
      const reply = event.target.closest("button.reply")
      if (!reply || form.inert) return
      if (field.innerText.trim() && !window.confirm("Replace your draft with this quote?")) return
      const card = reply.closest("article")
      const quote = document.createElement("blockquote")
      const body = card.querySelector(":scope > .prose").cloneNode(true)
      quote.append(...body.childNodes)
      const cite = document.createElement("cite")
      const link = document.createElement("a")
      link.href = card.querySelector(".permalink").href
      link.textContent = "#"
      cite.append(reply.parentElement.querySelector("strong").textContent, " ", link)
      const line = document.createElement("p")
      line.append(document.createElement("br"))
      field.replaceChildren(quote, cite, line)
      field.focus()
      getSelection().collapse(line, 0)
      field.dispatchEvent(new Event("input", {bubbles: true}))
    })
  }

  // Keep selection in the editor while a toolbar button is pressed.
  formatting.addEventListener("mousedown", event => event.preventDefault())
  tools.addEventListener("click", event => {
    const command = event.target.closest("button")?.dataset.command
    if (!command) return
    field.focus()
    let value = null
    if (command === "createLink") {
      value = window.prompt("Link address", "https://")
      if (!value || !/^https?:\/\//i.test(value)) return
    }
    if (command === "formatBlock") value = "pre"
    document.execCommand(command, false, value)
  })
  field.addEventListener("paste", event => {
    event.preventDefault()
    document.execCommand("insertText", false, event.clipboardData.getData("text/plain"))
  })
  field.addEventListener("drop", event => event.preventDefault())

  const file = editor.querySelector("input[type=file]")
  const remove = form.querySelector("[name='message[remove_attachment]']")
  const alert = editor.querySelector("[role=alert]")
  remove?.addEventListener("change", () => {
    if (remove.checked) {
      file.value = ""
      file.setCustomValidity("")
    }
  })
  file.addEventListener("change", () => {
    if (file.files.length && remove) remove.checked = false
    file.setCustomValidity(file.files[0]?.size > 5 * 1024 * 1024 ? "Choose a file up to 5 MiB." : "")
    file.reportValidity()
  })
  // Chrome can produce One<div>Two</div>. Both Action Text and Grail
  // then index "OneTwo". Give bare lines the same boundary as their
  // siblings without disturbing the selection or a recoverable draft.
  function messageHTML() {
    const blocks = "div,p,ol,ul,pre,blockquote,h1,h2,h3,h4,h5,h6,table,figure,hr"
    if (!field.querySelector(`:scope > :is(${blocks})`)) return field.innerHTML
    const body = field.cloneNode(true)
    let line
    for (const node of [...body.childNodes]) {
      if (node.matches?.(blocks)) {
        line = null
        continue
      }
      if (!line) {
        line = document.createElement("div")
        node.before(line)
      }
      line.append(node)
    }
    return body.innerHTML
  }
  form.addEventListener("submit", event => {
    const attached = file.files.length || (remove && !remove.checked)
    input.value = messageHTML()
    let error = ""
    if (!attached && !field.innerText.trim()) error = "Write a message or attach a file."
    if (new TextEncoder().encode(input.value).length > 32768) error = "Shorten your message to 32 KiB including formatting."
    alert.hidden = !error
    alert.textContent = error
    if (error) {
      event.preventDefault()
      field.focus()
    }
  })
  form.addEventListener("formdata", event => {
    event.formData.set("message[format]", "html")
  })
}
