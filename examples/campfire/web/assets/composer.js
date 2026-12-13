// The outbox lives outside the replaceable timeline. Only a server card
// carries a message ID or participates in pagination and read receipts.
if (latest && conversation.dataset.stream) {
  const outgoing = document.querySelector("#outgoing")
  const field = composer.querySelector(".editable")
  const plain = composer.querySelector("textarea")
  const upload = composer.querySelector('input[type="file"]')
  const alert = composer.querySelector('[role="alert"]')
  const editor = field.hidden ? plain : field
  let sending = Promise.resolve()

  // A tab may be shared across logins. Keep only text for this login
  // and room, never serialized markup, upload data or form credentials.
  const prefix = "campfire:draft:"
  const scope = prefix + composer.dataset.draftScope + ":"
  const key = scope + document.querySelector("#typing").dataset.room

  function draftText() {
    return field.hidden ? plain.value : field.innerText
  }

  function saveDraft() {
    try {
      const text = draftText()
      if (text.trim()) sessionStorage.setItem(key, text)
      else sessionStorage.removeItem(key)
    } catch {
      // Storage can be disabled or full. Editing and sending still work.
    }
  }

  try {
    for (const name of Object.keys(sessionStorage)) {
      if (name.startsWith(prefix) && !name.startsWith(scope)) sessionStorage.removeItem(name)
    }
    const draft = sessionStorage.getItem(key)
    if (draft && !field.textContent && !plain.value) {
      if (field.hidden) plain.value = draft
      else {
        field.innerText = draft
        if (document.activeElement === field) getSelection().collapse(field, field.childNodes.length)
      }
    }
  } catch {
    // Browsers can deny access even to the sessionStorage getter.
  }
  editor.addEventListener("input", saveDraft)

  // Only jump from a blank live composer to the author's last saved card.
  editor.addEventListener("keydown", event => {
    if (event.key !== "ArrowUp" || event.defaultPrevented || event.isComposing || event.repeat ||
        event.shiftKey || event.ctrlKey || event.metaKey || event.altKey) return
    if (running || pending || outbox.childElementCount || upload.files.length ||
        draftText().trim() || document.querySelector("#timeline .anchor")) return
    const me = document.querySelector("#typing").dataset.user
    const mine = document.querySelectorAll(`#timeline > article[data-creator="${me}"]`)
    const edit = mine[mine.length - 1]?.firstElementChild.querySelector("a[href$='/edit']")
    if (edit) {
      event.preventDefault()
      edit.click()
    }
  })

  function warn(message) {
    alert.textContent = message
    alert.hidden = false
  }

  function snapshot() {
    const body = new FormData(composer)
    const file = upload.files[0]
    const text = draftText()
    const card = outgoing.content.firstElementChild.cloneNode(true)
    const bytes = crypto.getRandomValues(new Uint8Array(16))
    card.dataset.clientMessageId = Array.from(bytes, byte => byte.toString(16).padStart(2, "0")).join("")
    body.set("message[client_message_id]", card.dataset.clientMessageId)
    card.querySelector("p").textContent = text
    if (file) card.querySelector("small").textContent = file.name
    outbox.append(card)
    outbox.scrollTop = outbox.scrollHeight

    // Keep the original editor nodes for recovery. Never parse a message
    // or filename as HTML to display a local preview.
    const nodes = Array.from(field.childNodes)
    field.replaceChildren()
    plain.value = upload.value = ""
    composer.querySelector(".editor details").open = false
    saveDraft()
    editor.focus()

    function fail(message) {
      const status = card.querySelector("span")
      status.setAttribute("role", "alert")
      status.textContent = message
      card.querySelector("div").hidden = false
      const [restore, dismiss] = card.querySelectorAll("button")
      restore.hidden = composer.hasAttribute("data-unavailable")
      dismiss.onclick = () => card.remove()
      restore.onclick = () => {
        if (draftText().trim() || upload.files.length) {
          warn("Clear the current draft before restoring another message.")
          return
        }
        if (file) {
          const transfer = new DataTransfer()
          transfer.items.add(file)
          upload.files = transfer.files
        }
        field.replaceChildren(...nodes)
        if (field.hidden) plain.value = text
        saveDraft()
        alert.hidden = true
        card.remove()
        editor.focus()
      }
    }
    return {body, card, fail}
  }

  async function post({body, card, fail}) {
    if (composer.hasAttribute("data-unavailable")) return fail("This room is unavailable.")
    try {
      const response = await fetch(composer.action, {
        method: "POST", body, signal: AbortSignal.timeout(30000),
        headers: {Accept: "text/vnd.turbo-stream.html"}
      })
      if (response.redirected) return location.replace("/")
      if (response.status === 404) {
        composer.setAttribute("data-unavailable", "")
        composer.inert = true
        warn("This room is unavailable.")
        return fail("This room is unavailable.")
      }
      if (response.status === 422) return fail(await response.text())
      if (!response.ok || !response.headers.get("Content-Type")?.startsWith("text/vnd.turbo-stream.html")) {
        return fail("Could not send the message. Check the room before retrying.")
      }
      const html = await response.text()
      // A broadcast or refresh already confirmed this send. Its card
      // may even have been edited or deleted since the POST committed.
      if (!card.isConnected) return
      card.remove()
      if (!patchTimeline(html)) await showLatest()
      const timeline = document.querySelector("#timeline")
      timeline.scrollTop = timeline.scrollHeight
    } catch {
      fail("Could not confirm delivery. Check the room before retrying.")
    }
  }

  composer.addEventListener("submit", event => {
    if (event.defaultPrevented) return
    event.preventDefault()
    if (composer.hasAttribute("data-unavailable")) return
    if (outbox.childElementCount >= 8) {
      warn("Wait for pending messages or dismiss failed messages before sending more.")
      return
    }
    const message = snapshot()
    // Give the preceding POST a head start, but don't let a lost response
    // block later sends forever. A timeout never resubmits a message.
    sending = sending.then(() => new Promise(resolve => {
      const timer = setTimeout(resolve, 10000)
      post(message).finally(() => {
        clearTimeout(timer)
        resolve()
      })
    }))
  })
}
