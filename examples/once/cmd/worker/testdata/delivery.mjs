import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const [url, provider, ada, pat] = process.argv.slice(2)
const browser = await chromium.launch({
  channel:process.env.GRAIL_BROWSER_CHANNEL || "chrome",
  // Headless Chrome on macOS can lose notifications sent to Notification Center.
  args:process.platform === "darwin" ? ["--disable-features=NativeNotifications"] : []
})
try {
  async function visit(token,path) {
    const page = await browser.newPage({permissions:["notifications"]})
    page.setDefaultTimeout(8000)
    await page.context().addCookies([{url,name:"session_token",value:token}])
    await page.goto(url+path)
    return page
  }
  const devices = "/users/me/push_subscriptions"
  const page = await visit(ada,devices)
  const installed = page.context().waitForEvent("serviceworker")
  await page.evaluate(async () => {
    await navigator.serviceWorker.register("/service-worker.js")
    await navigator.serviceWorker.ready
  })
  const worker = await installed
  const form = await worker.evaluate(async () => {
    const pair = await crypto.subtle.generateKey({name:"ECDH",namedCurve:"P-256"},false,["deriveBits"])
    const key = new Uint8Array(await crypto.subtle.exportKey("raw",pair.publicKey))
    const auth = crypto.getRandomValues(new Uint8Array(16))
    const encode = bytes => btoa(String.fromCharCode(...bytes)).replaceAll("+","-").replaceAll("/","_").replaceAll("=","")

    // Independently derive the browser's RFC 8291 key and nonce with Web Crypto.
    const utf8 = value => new TextEncoder().encode(value)
    async function hkdf(input,salt,info,length) {
      const base = await crypto.subtle.importKey("raw",input,"HKDF",false,["deriveBits"])
      return crypto.subtle.deriveBits({name:"HKDF",hash:"SHA-256",salt,info},base,length*8)
    }
    self.decrypt = async bytes => {
      const record = Uint8Array.from(bytes)
      const salt = record.slice(0,16)
      const pub = record.slice(21,21+record[20])
      const server = await crypto.subtle.importKey("raw",pub,{name:"ECDH",namedCurve:"P-256"},false,[])
      const shared = await crypto.subtle.deriveBits({name:"ECDH",public:server},pair.privateKey,256)
      const info = Uint8Array.from([...utf8("WebPush: info\0"),...key,...pub])
      const ikm = await hkdf(shared,auth,info,32)
      const cek = await hkdf(ikm,salt,utf8("Content-Encoding: aes128gcm\0"),16)
      const iv = await hkdf(ikm,salt,utf8("Content-Encoding: nonce\0"),12)
      const aes = await crypto.subtle.importKey("raw",cek,"AES-GCM",false,["decrypt"])
      const plain = new Uint8Array(await crypto.subtle.decrypt({name:"AES-GCM",iv},aes,record.slice(21+pub.length)))
      if (plain.at(-1)!==2) throw new Error("missing final record delimiter")
      return plain.slice(0,-1)
    }
    self.navigator.setAppBadge = async n => { self.badge = n }
    return {key:encode(key),auth:encode(auth)}
  })
  assert.equal((await page.request.post(provider+"/device",{form})).status(),200)
  async function deliver() {
    const res = await page.request.post(provider+"/deliver")
    if (!res.ok()) assert.fail(await res.text())
    return worker.evaluate(async bytes => {
      const altered = bytes.slice()
      altered[altered.length-1] ^= 1
      const rejected = await self.decrypt(altered).then(() => false, error => error.name === "OperationError")
      if (!rejected) throw new Error("accepted altered notification")
      const event = new PushEvent("push",{data:await self.decrypt(bytes)})
      event.waitUntil = promise => { event.work = promise }
      self.dispatchEvent(event)
      await event.work
      const notifications = await self.registration.getNotifications()
      return {badge:self.badge,list:notifications.map(n=>({title:n.title,body:n.body,data:n.data}))}
    },Array.from(await res.body()))
  }
  await page.reload()
  await page.getByRole("button",{name:"Send test notification"}).click()
  const test = await deliver()
  assert.equal(test.list.length,1)
  assert.equal(test.list[0].title,"Campfire Test")
  assert.equal(test.list[0].data.path,devices)
  assert.equal(test.badge,0)
  await page.goto(url+"/rooms/1")
  await page.locator("[data-connected]").waitFor({state:"attached"})
  const sender = await visit(pat,"/rooms/2")
  await sender.locator("[data-connected]").waitFor({state:"attached"})
  const field = sender.locator("#composer [contenteditable=true]")
  await field.fill("Offline 茶")
  await field.press("Enter")
  await page.locator('#rooms [data-room="2"] .unread').waitFor()
  const room = await deliver()
  assert.equal(room.list.length,2)
  assert.equal(room.badge,1)
  const message = room.list.find(n=>n.data.room_id===2)
  assert.equal(message.title,"Designers")
  assert.equal(message.body,"Pat: Offline 茶")
  assert.equal(message.data.path,"/rooms/2")
  assert.ok(message.data.at>0)
  const reader = await visit(ada,"/rooms/2")
  await reader.locator("[data-connected]").waitFor({state:"attached"})
  await page.waitForFunction(async () => {
    const registration = await navigator.serviceWorker.ready
    const list = await registration.getNotifications()
    return list.length===1 && list[0].title==="Campfire Test"
  })
  await page.locator('#rooms [data-room="2"] .unread').waitFor({state:"detached"})
} finally {
  await browser.close()
}
