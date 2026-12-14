import assert from "node:assert/strict"
import {fileURLToPath} from "node:url"
import {base, errors, browser, sharedRoom} from "./browser.mjs"

try {
  const {ada} = await sharedRoom()
  await ada.goto(base + "/account/custom_emojis")
  const image = ada.locator("input[type=file]")
  const name = ada.locator("input[name='custom_emoji[name]']")
  const add = ada.getByRole("button", {name: "Add emoji"})
  const icon = fileURLToPath(new URL("../web/assets/campfire-icon.png", import.meta.url))
  await image.setInputFiles({name: "big.png", mimeType: "image/png", buffer: Buffer.alloc(131073)})
  await name.fill("wave")
  await add.click()
  await ada.getByText("Use an image smaller than 128 KB").waitFor()
  await image.setInputFiles(icon)
  await add.click()
  const wave = ada.locator("img.custom-emoji[alt=':wave:']")
  await wave.waitFor()
  await wave.evaluate(img => img.decode())
  await image.setInputFiles(icon)
  await name.fill(":WAVE:")
  await add.click()
  await ada.getByText("That name is taken").waitFor()
  await ada.locator("#add-emoji img[src^='blob:']").waitFor()
  await name.fill("moon")
  await add.click()
  const moon = ada.locator("img.custom-emoji[alt=':moon:']")
  await moon.waitFor()
  ada.once("dialog", dialog => dialog.accept())
  await ada.getByRole("button", {name: "Remove :wave:"}).click()
  await wave.waitFor({state: "detached"})
  await moon.waitFor()
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
}
