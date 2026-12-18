import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
export const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome", headless: true})
export const base = process.argv[2]
export const errors = []
export async function signup(name, url, email = name + "@example.org") {
  const page = await (await browser.newContext()).newPage()
  page.setDefaultTimeout(8000)
  page.on("pageerror", error => errors.push(String(error)))
  await page.addInitScript(() => {
    window.WebSocket = class extends WebSocket {
      constructor(...args) {
        super(...args)
        window.roomSocket = this
        this.addEventListener("message", event => {
          const frame = JSON.parse(event.data)
          if (window.holdCard && typeof frame.message === "string" && frame.message.includes(window.holdCard)) {
            event.stopImmediatePropagation()
            window.held.push(event.data)
            return
          }
          if (!frame.identifier) return
          const {channel} = JSON.parse(frame.identifier)
          if (channel === "RoomMessagesChannel" && frame.type === "confirm_subscription") window.signedRoom = true
          if (channel === "UnreadRoomsChannel" && frame.message) window.unreadFrame = event.data
          if (channel === "ReadRoomsChannel" && frame.message) window.receipt = frame.message
          if (frame.type === "confirm_subscription" && JSON.parse(frame.identifier).channel === "TypingNotificationsChannel") {
            window.readyCount = (window.readyCount || 0) + 1
          }
        })
      }
    }
  })
  await page.goto(url)
  await page.fill('[name="user[name]"]', name)
  await page.fill('[name="user[email_address]"]', email)
  await page.fill('[name="user[password]"]', "secret123456")
  await page.click("button.submit")
  await page.waitForFunction(() => window.signedRoom && window.readyCount === 1)
  return page
}

export async function sharedRoom() {
  const ada = await signup("Ada", base + "/first_run")
  const invite = await ada.context().newPage()
  await invite.goto(base + "/account/edit")
  const bea = await signup("Bea", await invite.inputValue("#invite_url"))
  await invite.close()
  await ada.bringToFront()
  return {ada, bea}
}
