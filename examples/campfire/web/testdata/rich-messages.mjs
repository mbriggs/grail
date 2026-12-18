import {openEditor} from "./editor.mjs"
import {messageAction} from "./actions.mjs"
import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, ada] = process.argv.slice(2)
const browser = await chromium.launch({channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome"})

async function mentionToken(input) {
  const token = await input.evaluate(node => {
    const editor = node.closest("lexxy-editor")
    const markup = new FormData(editor.closest("form")).get("message[body]")
    const doc = new DOMParser().parseFromString(markup,"text/html")
    return doc.querySelector('action-text-attachment[content-type="application/vnd.campfire.mention"]')?.getAttribute("sgid")
  })
  assert.ok(token)
  return token
}

try {
  const {tab,field,room,empty} = await openEditor(browser,url,ada)
  const edit = tab.locator("article lexxy-editor [contenteditable=true]")
  await room(1)
  await field.pressSequentially("Hey @Kev")
  await tab.locator(".lexxy-prompt-menu__item").filter({hasText:"<em>Kevin</em>"}).waitFor()
  await field.press("Tab")
  await field.locator(".mention").waitFor()
  const mentionPortrait = await field.locator(".mention img").evaluate(async img => {
    await img.decode()
    return img.src
  })
  await field.pressSequentially(" says hi")
  const signed = await mentionToken(field)
  await field.press("Enter")
  const source = tab.locator("article").filter({hasText:"Kevin"})
  await source.locator(".mention").waitFor()
  assert.equal(await source.locator('.mention a[href="/users/2"] img').evaluate(img => img.src),mentionPortrait)
  await empty()
  await room(1)
  assert.equal(await source.locator(".mention").textContent(),"<em>Kevin</em>")
  assert.equal(await source.locator("[sgid],em").count(),0)
  await messageAction(source, "Edit message")
  await edit.waitFor()
  await edit.locator(".mention").waitFor()
  assert.ok(await mentionToken(edit) === signed, "editing changed the signed mention")
  assert.equal(await edit.locator(".mention img").evaluate(img => img.src),mentionPortrait)
  assert.equal(await edit.locator(".mention a").count(),0)
  assert.equal(await edit.locator(".mention").textContent(),"<em>Kevin</em>")
  assert.equal(await edit.locator("em").count(),0)
  await edit.press("End")
  await edit.pressSequentially("!")
  await edit.press("Control+Enter")
  await edit.waitFor({state:"detached"})
  assert.equal(await source.locator(".mention").textContent(),"<em>Kevin</em>")
  await messageAction(source, "Reply")
  await field.locator("blockquote").filter({hasText:"<em>Kevin</em> says hi"}).waitFor()
  assert.equal(await field.locator("em,.mention").count(),0)
  await field.press("ControlOrMeta+a")
  await field.press("Backspace")
  await empty()

  // Match Once's clipboard payload. The editor must prefer the HTML
  // representation and the server must preserve the table after reload.
  async function sendTable(rows, text) {
    await field.click()
    await field.evaluate((content, {rows,text}) => {
      const clipboardData = new DataTransfer()
      clipboardData.setData("text/plain",text)
      clipboardData.setData("text/html","<table>" + rows + "</table>")
      content.dispatchEvent(new ClipboardEvent("paste",{bubbles:true,cancelable:true,clipboardData}))
    }, {rows,text})
    await field.locator("table").waitFor()
    await tab.getByRole("button",{name:"Send",exact:true}).click()
  }
  await sendTable("<tr><th>Name</th><th>Points</th></tr><tr><td>Jason</td><td>10</td></tr>", "Name Points\nJason 10")
  const table = tab.locator("article table")
  await table.locator("th").filter({hasText:"Name"}).waitFor()
  await room(1)
  assert.deepEqual(await table.locator("th,td").allTextContents(),["Name","Points","Jason","10"])
  assert.equal(await table.evaluate(node => getComputedStyle(node).borderCollapse),"collapse")

  await sendTable("<tr>" + "<td>wide</td>".repeat(16) + "</tr>", "wide ".repeat(16))
  const wide = table.filter({hasText:"wide"})
  await wide.waitFor()
  await tab.setViewportSize({width:375,height:844})
  await room(1)
  assert.ok(await wide.evaluate(node => {
    const wrapper = node.parentElement
    wrapper.scrollLeft = wrapper.scrollWidth
    const last = node.rows[0].cells[15].getBoundingClientRect()
    return getComputedStyle(wrapper).overflowX === "auto" && wrapper.scrollLeft > 0 &&
      last.left >= 0 && last.right <= innerWidth
  }), "the last column must be reachable by scrolling inside the message")
  await tab.setViewportSize({width:1280,height:844})

  await room(3)
  await messageAction(tab, "Edit message")
  await edit.locator("h1").waitFor()
  assert.equal(await edit.locator(".mention").textContent(),"<em>Kevin</em>")
  await mentionToken(edit)
  await edit.press("Control+Enter")
  await edit.waitFor({state:"detached"})
  await room(3)
  const archive = tab.locator("article [dir=auto]")
  for (const [selector,text] of Object.entries({
    strong:"bold", em:"italic", "s,del":"gone", 'a[href="https://example.com/"]':"link",
    h1:"Heading", blockquote:"quoted", "ol li":"first", ".mention":"<em>Kevin</em>"
  })) assert.equal(await archive.locator(selector).textContent({timeout:2000}),text,selector)
  assert.equal(await archive.locator('a[href="https://example.com/"]').getAttribute("target"),"_blank")
  assert.deepEqual(await archive.locator("ul li").allTextContents(),["one","two"])
  assert.equal(await archive.locator("pre").innerText(),"line 1\nline 2")
  assert.match(await archive.innerText(),/Hello bold italic gone link\s*second line/)
} finally {
  await browser.close()
}
