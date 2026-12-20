import {launchBrowser} from "../../../../internal/testcases/browser.mjs"
import {readSite} from "./reading.mjs"

const browser = await launchBrowser()
try {
  await readSite(browser, process.argv[2])
} finally {
  await browser.close()
}
