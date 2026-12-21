import {serveBrowser} from "../../internal/testcases/browser.mjs"

// The runner owns stdin. EOF also shuts the browser down if the runner exits.
const server = await serveBrowser()
process.stdout.write(server.wsEndpoint() + "\n")
try {
  for await (const _ of process.stdin) {}
} finally {
  await server.close()
}
