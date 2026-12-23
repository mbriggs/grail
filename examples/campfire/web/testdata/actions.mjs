// Exercise the native textarea before any editor library handles keydown.
export function unintendedSaves(input) {
  return input.evaluate(field => {
    const attempts = []
    let keys
    const block = event => {
      event.preventDefault()
      attempts.push(keys)
    }
    field.form.addEventListener("submit", block)
    for (keys of [{ctrlKey:true,shiftKey:true}, {metaKey:true,altKey:true},
                  {ctrlKey:true,metaKey:true}, {ctrlKey:true,isComposing:true}]) {
      field.dispatchEvent(new KeyboardEvent("keydown",{key:"Enter",bubbles:true,cancelable:true,...keys}))
    }
    field.form.removeEventListener("submit", block)
    return attempts
  })
}

// History reads share the message URL. Only intercept the next write.
export function nextPost(page, pattern, handle) {
  let used = false
  async function intercept(route) {
    if (used || route.request().method() !== "POST") return route.fallback()
    used = true
    await handle(route)
    await page.unroute(pattern, intercept)
  }
  return page.route(pattern, intercept)
}

// WebKit rejects decode() on a lazy image that hasn't started loading.
export function decoded(image) {
  return image.evaluate(async img => {
    if (!img.complete) await new Promise(resolve => {
      for (const type of ["load", "error"]) img.addEventListener(type, resolve, {once:true})
    })
    await img.decode()
  })
}

// Read a real response, let a competing change reach the browser,
// then wait until Turbo has applied the older response.
export async function delayedFrame(frame, path, button, during, status = 200) {
  const read = Promise.withResolvers()
  const release = Promise.withResolvers()
  await frame.page().route(path, async route => {
    const response = await route.fetch()
    read.resolve(response.status())
    await release.promise
    await route.fulfill({response})
  }, {times:1})
  const result = await frame.evaluateHandle((el, status) => ({
    loaded: new Promise(resolve => {
      // The live removal can detach a delete form before submit-end.
      if (status === 204) document.addEventListener("turbo:submit-end", () => resolve(), {once:true})
      else el.addEventListener("turbo:frame-load", () => resolve(), {once:true})
    })
  }), status)
  try {
    await button.click()
    const got = await read.promise
    if (got !== status) throw new Error(path + " returned " + got + ", want " + status)
    await during()
  } finally {
    release.resolve()
  }
  await result.evaluate(r => r.loaded)
  await result.dispose()
}

export async function messageAction(article, name) {
  await article.getByRole("button", {name:"Message options"}).click()
  const role = name === "Reply" ? "button" : "link"
  await article.getByRole(role, {name, exact:true}).click()
}

export function transferFiles(target, type, ...names) {
  return target.evaluate((node, {type,names}) => {
    const options = {bubbles:true,cancelable:true}
    const event = type === "paste" ? new ClipboardEvent(type,{...options,clipboardData:new DataTransfer()})
      : new DragEvent(type,{...options,dataTransfer:new DataTransfer()})
    // Firefox gives a synthetic paste its own empty clipboard.
    const files = event.clipboardData ?? event.dataTransfer
    if (type === "paste") files.setData("text/plain", "Clipboard fallback")
    for (const name of names) files.items.add(new File(["hello"], name, {type:"text/plain"}))
    if (files.files.length !== names.length) throw new Error("Incomplete file transfer fixture")
    node.dispatchEvent(event)
    return event.defaultPrevented
  }, {type,names})
}

export async function deleteFrom(page, session, path) {
  const token = await page.locator("form:has(#composer) [name=authenticity_token]").inputValue()
  const response = await session.delete(new URL(path,page.url()).href, {
    headers:{"X-CSRF-Token":token, Accept:"text/html"}, maxRedirects:0
  })
  if (![302,303].includes(response.status())) throw new Error(path + " " + response.status())
}

export function post(tab, text, id) {
  return tab.evaluate(async ({text,id}) => {
    const form = document.querySelector('form[action$="/messages"]')
    const fields = new URLSearchParams(new FormData(form))
    fields.set("message[body]",text)
    if (id !== undefined) fields.set("message[client_message_id]",id)
    const response = await fetch(form.action, {
      method:"POST", body:fields, headers:{Accept:"text/vnd.turbo-stream.html"}
    })
    if (!response.ok) throw new Error("message rejected: " + response.status)
    await response.text()
    return response.status
  },{text,id})
}

export async function replace(field, text) {
  await field.press("ControlOrMeta+a")
  await field.pressSequentially(text)
}

export async function renewInvitation(page) {
  const link = page.getByLabel("Share to invite more people")
  const original = await link.inputValue()
  await page.getByRole("button", {name:"Regenerate join link"}).click()
  await page.waitForFunction(old => {
    const value = document.querySelector("#invite_url")?.value
    return value && value !== old
  }, original)
  return link.inputValue()
}

export async function signedInPage(browser, url, value, options) {
  const context = await browser.newContext(options)
  context.setDefaultTimeout(5000)
  await context.addCookies([{url, name:"session_token", value}])
  return context.newPage()
}

export async function readers(browser,url,ada,member) {
  const reader = async (value, options) => {
    const tab = await signedInPage(browser, url, value, {viewport:{width:1280,height:844},...options})
    await tab.goto(url+"/rooms/1")
    await tab.waitForSelector("[data-connected]",{state:"attached"})
    return tab
  }
  const page = await reader(ada)
  const other = await reader(member,{colorScheme:"dark",reducedMotion:"reduce"})
  return {page,other}
}

// The native checkbox flips before Campfire has saved the change.
// Wait for the server-rendered replacement before opening another page.
export async function toggleSetting(field) {
  const previous = await field.elementHandle()
  await field.press("Space")
  await field.page().waitForFunction(node => !node.isConnected, previous)
}

export async function startPing(page, name) {
  await page.getByRole("link", {name:"New Ping"}).click()
  await page.getByRole("combobox").fill(name)
  await page.getByRole("option", {name, exact:true}).click()
  await page.getByRole("button", {name:"Start Ping"}).click()
}
