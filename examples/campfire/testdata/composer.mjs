import assert from "node:assert/strict"
import {base, browser, errors, sharedRoom} from "./browser.mjs"

async function checkEditor(page, form, method, scripts) {
  const sources = await page.locator("body > script[defer][src]").evaluateAll(nodes => nodes.map(node => node.getAttribute("src")))
  assert.deepEqual(sources, scripts.map(name => "/assets/" + name + ".js"))
  const field = page.locator('textarea[name="message[body]"]')
  assert.equal(await field.evaluate((node, selector) => node.form.matches(selector), form), true)
  assert.equal(await field.evaluate(node => !!node.form.elements.namedItem("authenticity_token")?.value), true)
  assert.equal(await field.evaluate(node => node.form.elements.namedItem("_method")?.value ?? "POST"), method)
}

// The app normally navigates to a full edit page. Exercise its frame
// response separately, using the controls Chromium associates with each form.
async function checkFrame(page) {
  const result = await page.evaluate(async () => {
    const headers = {"Turbo-Frame": "edit_message_1"}
    const url = "/rooms/1/messages/1"
    async function read(response) {
      const html = await response.text()
      const doc = new DOMParser().parseFromString(html, "text/html")
      const frame = doc.getElementById(headers["Turbo-Frame"])
      const form = frame.querySelector("form.panel")
      const data = new FormData(form)
      return {
        data, action: form.action,
        details: {
          status: response.status, vary: response.headers.get("Vary"),
          root: doc.body.children.length === 1 && doc.body.firstElementChild === frame,
          layout: !!(doc.doctype || doc.querySelector("script, meta, title")),
          methods: data.getAll("_method"), tokens: data.getAll("authenticity_token").filter(Boolean).length,
          body: data.getAll("message[body]"), alert: !!frame.querySelector('[role="alert"]:not([hidden])')
        }
      }
    }
    const {action, data, details} = await read(await fetch(url + "/edit", {headers}))
    if (action !== location.origin + url) throw Error(action)
    data.set("message[body]", "</textarea><em>discarded edit</em>")
    data.set("message[attachment]", new File(["x"], "draft.txt"))
    data.set("message[remove_attachment]", "1")
    const rejected = await read(await fetch(action, {method: "POST", headers, body: data}))
    const stored = await read(await fetch(url + "/edit", {headers}))
    return [details, rejected.details, stored.details]
  })
  const original = {
    status: 200, vary: "Turbo-Frame", root: true, layout: false,
    methods: ["PATCH"], tokens: 1, body: ["Quick reply"], alert: false
  }
  assert.deepEqual(result, [original, {
    ...original, status: 422, body: ["</textarea><em>discarded edit</em>"], alert: true
  }, original])
}

try {
  const {ada, bea} = await sharedRoom()
  await checkEditor(ada, ".compose", "POST", ["messages", "picture", "audio", "emoji-prompt", "editor", "boosts", "composer"])
  const editor = ada.locator(".compose .editable")
  const bold = ada.getByRole("button", {name: "Bold"})
  const text = (page, id) => page.locator("#message-" + id + " .prose")

  assert.equal(await editor.evaluate(node => node === document.activeElement), true)
  await ada.keyboard.type("Quick reply")
  await editor.press("Enter")
  await text(bea, 1).waitFor()
  assert.equal(await text(bea, 1).innerText(), "Quick reply")
  assert.equal(await editor.innerText(), "")

  await checkFrame(ada)
  await ada.getByText("Rich text", {exact: true}).click()
  await bold.click()
  await editor.pressSequentially("One")
  await editor.press("Enter")
  await editor.pressSequentially("Two")
  assert.equal(await editor.innerText(), "One\nTwo")
  await editor.press("Control+Enter")
  await text(bea, 2).waitFor()
  assert.equal(await text(bea, 2).innerText(), "One\nTwo")
  assert.equal(await text(bea, 2).locator("b, strong").first().innerText(), "One")
  assert.equal(await bold.isVisible(), false)

  await editor.fill("Three")
  await editor.press("Shift+Enter")
  await editor.pressSequentially("Four")
  await editor.press("Meta+Enter")
  await text(bea, 3).waitFor()
  assert.equal(await text(bea, 3).innerText(), "Three\nFour")
  assert.equal(await editor.innerText(), "")

  // Enter selects an IME candidate. A held Enter key must not repeat a send.
  await editor.fill("Still typing")
  for (const flags of [{isComposing: true}, {repeat: true}]) {
    await editor.dispatchEvent("keydown", {key: "Enter", ...flags})
    assert.equal(await editor.innerText(), "Still typing")
  }
  await editor.press("ArrowUp")
  assert.equal(await editor.innerText(), "Still typing")
  await editor.fill("")
  const attachment = ada.locator(".compose input[type=file]")
  await attachment.setInputFiles({name: "draft.txt", mimeType: "text/plain", buffer: Buffer.from("pending")})
  await editor.press("ArrowUp")
  assert.equal(await attachment.evaluate(input => input.files[0].name), "draft.txt")
  await attachment.setInputFiles([])

  // An administrator can edit other authors' cards. Up still picks their own.
  await bea.locator(".compose .editable").fill("Latest, by Bea")
  await bea.locator(".compose .editable").press("Enter")
  await text(ada, 4).waitFor()
  await editor.press("ArrowUp")
  await ada.waitForURL("**/rooms/1/messages/3/edit")
  const edit = ada.locator(".editable")
  await checkEditor(ada, "turbo-frame form.panel", "PATCH", ["emoji-prompt", "editor"])
  assert.equal(await edit.innerText(), "Three\nFour")
  await edit.fill("Discard this")
  // Confirmation precedes the initial refresh. ArrowUp is deliberately
  // ignored during that fetch, even if the old card is already visible.
  const room = base + "/rooms/1"
  const release = Promise.withResolvers()
  const hold = async route => {
    if (route.request().resourceType() === "fetch") await release.promise
    await route.continue()
  }
  await ada.route(room, hold)
  await edit.press("Escape")
  await ada.waitForURL(room)
  await ada.waitForFunction(() => window.signedRoom && running)
  await editor.press("ArrowUp")
  assert.equal(ada.url(), room)
  release.resolve()
  await ada.waitForFunction(() => !running && !pending)
  await ada.unroute(room, hold)
  assert.equal(await text(ada, 3).innerText(), "Three\nFour")
  await editor.press("ArrowUp")
  await ada.waitForURL("**/rooms/1/messages/3/edit")
  await edit.fill("Revised")
  await edit.press("Enter")
  await edit.pressSequentially("message")
  await edit.press("Control+Enter")
  await text(bea, 3).getByText("message", {exact: true}).waitFor()
  assert.equal(await text(bea, 3).innerText(), "Revised\nmessage")
  await ada.waitForURL("**/rooms/1/messages/3")
  await ada.getByText("Edit", {exact: true}).click()
  await ada.getByText("Delete message", {exact: true}).click()
  await ada.getByText("Delete for everyone").click()
  await text(bea, 3).waitFor({state: "detached"})
  await bea.reload()
  await text(bea, 4).waitFor()
  assert.equal(await text(bea, 3).count(), 0)
  assert.equal(await text(bea, 2).innerText(), "One\nTwo")
  assert.equal(await text(bea, 2).locator("b, strong").first().innerText(), "One")

  const touch = await browser.newContext({hasTouch: true, storageState: await ada.context().storageState()})
  const phone = await touch.newPage()
  phone.setDefaultTimeout(8000)
  phone.on("pageerror", error => errors.push(String(error)))
  await phone.goto(base + "/rooms/1")
  const keypad = phone.locator(".compose .editable")
  assert.equal(await keypad.evaluate(node => node === document.activeElement), false)
  await keypad.fill("Touch")
  await keypad.press("Enter")
  await keypad.pressSequentially("reply")
  assert.equal(await keypad.innerText(), "Touch\nreply")
  await phone.getByText("Send", {exact: true}).tap()
  await text(bea, 5).waitFor()
  assert.equal(await text(bea, 5).innerText(), "Touch\nreply")
  const code = "\n  first\n  second"
  await keypad.evaluate((field, value) => {
    const pre = document.createElement("pre")
    pre.textContent = value
    field.replaceChildren(pre)
  }, code)
  await phone.getByText("Send", {exact: true}).tap()
  const block = text(bea, 6).locator("pre")
  assert.equal(await block.textContent(), code)
  await bea.reload()
  assert.equal(await block.textContent(), code)
  // Both lines should be separate search terms in the stored plain text.
  await bea.goto(base + "/rooms/1?q=One+Two")
  assert.deepEqual(await bea.locator("#timeline article .prose").allInnerTexts(), ["One\nTwo"])
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
