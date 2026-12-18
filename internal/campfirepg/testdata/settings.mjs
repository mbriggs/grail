import assert from "node:assert/strict"
import {base, browser, errors, signup} from "./browser.mjs"

try {
  const page = await signup("Ada", base + "/first_run")
  await page.goto(base + "/account/edit")
  const policy = page.locator("form.policy")
  const boxes = policy.locator("input[type=checkbox]")
  const count = await boxes.count()
  assert.equal(count, 3)
  for (let mask = (1 << count) - 1; mask >= 0; mask--) {
    for (let i = 0; i < count; i++) {
      const box = boxes.nth(i)
      const enabled = !!(mask & (1 << i))
      await box.setChecked(enabled)
      const values = await box.evaluate(node => new FormData(node.form).getAll(node.name))
      assert.deepEqual(values, enabled ? ["0", "1"] : ["0"])
    }
    await Promise.all([
      page.waitForEvent("load"),
      policy.getByRole("button", {name: "Save settings"}).click(),
    ])
    assert.equal(await boxes.count(), count)
    for (let i = 0; i < count; i++) {
      assert.equal(await boxes.nth(i).isChecked(), !!(mask & (1 << i)))
    }
  }
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
