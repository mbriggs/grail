import assert from "node:assert/strict"
import {createRequire} from "node:module"

const {chromium} = createRequire(import.meta.url)(process.env.GRAIL_PLAYWRIGHT)
const browser = await chromium.launch({channel: process.env.GRAIL_BROWSER_CHANNEL || "chrome"})
try {
  const page = await browser.newPage()
  let previous
  for (let i = 0; i < 2; i++) {
    const response = await page.goto(process.argv[2])
    const result = await page.evaluate(async stale => {
      const meta = name => document.head.querySelector('meta[name="' + name + '"]').content
      const nonce = meta("csp-nonce")
      const token = meta("csrf-token")
      const send = async headers => (await fetch("/", {method: "POST", headers})).status
      window.ran = []
      for (const value of ["", stale, nonce]) {
        const script = document.createElement("script")
        script.nonce = value
        script.textContent = "window.ran.push(document.currentScript.nonce)"
        document.body.append(script)
      }
      return {nonce, token, ran: window.ran, param: meta("csrf-param"),
        without: await send({}), withToken: await send({"X-CSRF-Token": token})}
    }, previous?.nonce || "unrelated")
    assert.equal(response.headers()["content-security-policy"], "script-src 'nonce-" + result.nonce + "'")
    assert.deepEqual(result.ran, [result.nonce])
    assert.equal(result.param, "authenticity_token")
    assert.equal(result.without, 403)
    assert.equal(result.withToken, 204)
    assert.notEqual(result.nonce, previous?.nonce)
    assert.notEqual(result.token, previous?.token)
    previous = result
  }
} finally {
  await browser.close()
}
