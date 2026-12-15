import assert from "node:assert/strict"
import {base, browser, errors, signup} from "./browser.mjs"

try {
  const page = await signup("Ada", base + "/first_run")
  await page.emulateMedia({colorScheme: "light"})
  const profile = base + "/users/me/profile"
  await page.goto(profile)
  assert.equal(await page.title(), "Profile · Campfire")
  const param = await page.locator('head meta[name="csrf-param"]').getAttribute("content")
  const token = await page.locator('head meta[name="csrf-token"]').getAttribute("content")
  assert.equal(param, "authenticity_token")
  assert.ok(token)
  const forms = await page.evaluate(name => Array.from(document.forms, form => new FormData(form).getAll(name)), param)
  assert.deepEqual(forms, [[token], [token]])
  const group = page.getByRole("group", {name: "Appearance"})
  async function verify(choice, effective) {
    const result = await group.evaluate(group => {
      // The live group is independent of the profile POST. Exercise the
      // same controls as successful form controls in a detached form.
      const form = document.createElement("form")
      form.append(group.cloneNode(true))
      const entries = [...new FormData(form)]
      for (const input of form.elements) if (input.type === "radio") input.checked = false
      return {
        entries, cleared: [...new FormData(form)],
        profile: new FormData(document.querySelector("form")).has("color_scheme"),
        background: getComputedStyle(document.body).backgroundColor,
        colors: [...document.querySelectorAll("meta[name=theme-color]")].map(m => [m.content, m.media])
      }
    })
    const media = name => choice === "auto" ? "(prefers-color-scheme: " + name + ")" : choice === name ? "all" : "not all"
    assert.deepEqual(result, {
      entries: [["color_scheme", choice]], cleared: [], profile: false,
      background: effective === "light" ? "rgb(245, 244, 241)" : "rgb(18, 19, 21)",
      colors: [["#ffffff", media("light")], ["#000000", media("dark")]]
    })
  }
  await verify("auto", "light")
  await group.getByLabel("Always dark").check()
  await verify("dark", "dark")
  await page.reload()
  await verify("dark", "dark")
  await page.emulateMedia({colorScheme: "dark"})
  await group.getByLabel("Always light").check()
  await verify("light", "light")
  await group.getByLabel("Same as device").check()
  await verify("auto", "dark")
  await page.reload()
  await verify("auto", "dark")

  const tab = await page.context().newPage()
  await tab.goto(profile)
  await tab.getByLabel("Always light").check()
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")))
  await verify("light", "light")
  await tab.goto(base + "/rooms/1")
  assert.equal(await tab.locator("html").getAttribute("data-color-scheme"), "light")
  await page.evaluate(() => {
    document.cookie = "color_scheme=unknown; path=/"
    document.dispatchEvent(new Event("visibilitychange"))
  })
  await verify("auto", "dark")
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
