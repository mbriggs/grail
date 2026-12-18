for (const editor of document.querySelectorAll(".editor")) {
  const form = editor.closest("form")
  const input = editor.querySelector("textarea")
  const field = editor.querySelector(".editable")
  const tools = editor.querySelector(".tools")
  const formatting = editor.querySelector("details")
  if (!field.isContentEditable || !document.execCommand) continue
  // A signed reference is one editable unit. Changing its label would
  // leave the original identity in the submitted message.
  for (const slot of field.querySelectorAll("action-text-attachment")) slot.contentEditable = "false"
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
    room.addEventListener("click", async event => {
      const reply = event.target.closest("button.reply")
      if (!reply || form.inert) return
      const card = reply.closest("article")
      const quote = document.createElement("blockquote")
      const body = card.querySelector(":scope > .prose")?.cloneNode(true)
      if (body) {
        for (const img of body.querySelectorAll("img.custom-emoji")) img.replaceWith(img.alt)
        // Never turn another quote's resolved file into permanent text.
        for (const item of body.querySelectorAll("img, .quoted-file")) item.remove()
        quote.append(...body.childNodes)
      }
      const file = card.querySelector("a.attachment")
      if (file) {
        try {
          const response = await fetch(file.dataset.reference, {redirect: "error"})
          if (!response.ok) throw new Error()
          const {sgid, label} = await response.json()
          if (form.inert || !card.isConnected) return
          const slot = document.createElement("action-text-attachment")
          slot.setAttribute("sgid", sgid)
          slot.contentEditable = "false"
          slot.textContent = label
          if (quote.hasChildNodes()) quote.append(" ")
          quote.append(slot)
        } catch {
          alert.textContent = "This file is unavailable. Reload the conversation and try again."
          alert.hidden = false
          return
        }
      }
      if (field.innerText.trim() && !window.confirm("Replace your draft with this quote?")) return
      reply.closest("details").open = false
      const cite = document.createElement("cite")
      const link = document.createElement("a")
      link.href = card.querySelector(".permalink").href
      link.textContent = "#"
      cite.append(card.firstElementChild.querySelector("strong").textContent, " ", link)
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
    alert.hidden = true
    if (file.files.length && remove) remove.checked = false
    file.setCustomValidity(!file.multiple && file.files[0]?.size > 5 * 1024 * 1024 ? "Choose a file up to 5 MiB." : "")
    file.reportValidity()
  })
  field.addEventListener("paste", event => {
    event.preventDefault()
    const data = event.clipboardData
    if (compose && data.files.length) {
      if (!file.multiple && (data.files.length > 1 || file.files.length)) {
        alert.textContent = "Attach one file per message. Use the file picker to replace it."
        alert.hidden = false
        return
      }
      const transfer = new DataTransfer()
      for (const item of data.files) transfer.items.add(item)
      file.files = transfer.files
      file.dispatchEvent(new Event("change"))
      return
    }
    const html = pastedFormatting(data.getData("text/html"))
    if (html && document.execCommand("insertHTML", false, html)) return
    const text = data.getData("text/plain")
    if (text) document.execCommand("insertText", false, text)
  })
  field.addEventListener("drop", event => event.preventDefault())

  // Chrome can produce One<div>Two</div>. Both Action Text and Grail
  // then index "OneTwo". Give bare lines the same boundary as their
  // siblings without disturbing the selection or a recoverable draft.
  function messageHTML() {
    const blocks = "div,p,ol,ul,pre,blockquote,h1,h2,h3,h4,h5,h6,table,figure,hr"
    const normalize = field.querySelector(`:scope > :is(${blocks}), .emoji-token, pre`)
    if (!normalize && !field.querySelector("action-text-attachment")) return field.innerHTML
    const body = field.cloneNode(true)
    for (const slot of body.querySelectorAll("action-text-attachment")) slot.removeAttribute("contenteditable")
    if (!normalize) return body.innerHTML
    for (const token of body.querySelectorAll(".emoji-token")) {
      token.removeAttribute("class")
      token.replaceChildren(token.textContent)
    }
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
    return serializedHTML(body)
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

// Only mutate disposable copies. Parsing HTML consumes the first newline
// after <pre>, even when it was part of the author's code.
function serializedHTML(body) {
  for (const pre of body.querySelectorAll("pre")) {
    if (pre.firstChild?.nodeType === Node.TEXT_NODE && pre.firstChild.data.startsWith("\n")) pre.prepend("\n")
  }
  return body.innerHTML
}

// Parse off-document so the clipboard cannot load resources. Rebuild only
// formatting before asking the browser to insert one undoable edit. The
// server independently filters the whole message on submission and display.
function pastedFormatting(html) {
  if (!html || html.length > 32768 || new TextEncoder().encode(html).length > 32768) return
  const source = document.createElement("template")
  source.innerHTML = html
  const result = document.createElement("div")
  const tags = new Set("a b strong i em s strike del u mark span code kbd sub sup cite div pre blockquote tr figcaption td th table tbody thead tfoot figure ul ol p h1 h2 h3 h4 h5 h6 li br hr".split(" "))

  function copy(parent, destination, depth) {
    if (depth > 100) return false
    for (const node of parent.childNodes) {
      if (node.nodeType === Node.TEXT_NODE) {
        destination.append(node.data)
        continue
      }
      if (!(node instanceof HTMLElement) || node.matches("script,style,iframe,object,template,noscript")) continue
      const tag = node.localName
      if (!tags.has(tag)) {
        if (!copy(node, destination, depth + 1)) return false
        continue
      }
      const clean = document.createElement(tag)
      if (tag === "a") {
        const url = URL.parse?.(node.getAttribute("href"))
        if (url && ["http:", "https:"].includes(url.protocol) && !url.username && !url.password) clean.href = url.href
      }
      if (tag === "pre" && node.dataset.language) clean.dataset.language = node.dataset.language
      if (!copy(node, clean, depth + 1)) return false
      destination.append(clean)
    }
    return true
  }
  if (copy(source.content, result, 0) && result.textContent.trim()) return serializedHTML(result)
}
