import { existsSync } from "node:fs"
import { basename } from "node:path"
import { test as base, expect } from "@playwright/test"

export { expect }

/** The application that one test has to itself. */
export type App = {
  url: string
  /** Mail that the worker sends arrives in this folder. */
  mail: string
  logs: string[]
  /** What browser_test.go returned as Values. */
  values: Record<string, string>
  stop(): Promise<void>
}

// The browser gives up requests when someone leaves a page.
const cancelled = /ABORTED|cancell?ed/i

// The console also writes about files that don't arrive. The handlers of a response and a
// request decide about those, since a refused form or a page that someone left is no problem.
const aboutFile = /^Failed to load resource|(Failed to fetch|error loading) dynamically imported module|Importing a module script failed/

// Playwright runs its own script in every frame, which a sandboxed one refuses.
const sandboxed = /^Blocked script execution in .* because the document's frame is sandboxed/

type Fixtures = {
  app: App
  /** Set it to false to visit as a guest. */
  signedIn: boolean
  /** Problems that a test expects, such as /404 .*\/previews\//. */
  allowed: RegExp[]
  problems: string[]
}

export const test = base.extend<Fixtures>({
  signedIn: [true, { option: true }],
  allowed: [[], { option: true }],

  app: [async ({}, use, info) => {
    const { GRAIL_BROWSER_MODULE } = process.env
    if (!GRAIL_BROWSER_MODULE) throw new Error("run bin/browser, which starts the application")
    const { startApp } = await import(GRAIL_BROWSER_MODULE)
    const app: App = await startApp(info.title)
    try {
      await use(app)
      if (info.status !== info.expectedStatus) {
        for (const path of app.logs) if (existsSync(path)) await info.attach(basename(path), { path })
      }
    } finally {
      await app.stop()
    }
  }, { timeout: 120_000 }], // The first test also waits for the worker to compile.

  baseURL: ({ app }, use) => use(app.url),

  context: async ({ context, app, signedIn }, use) => {
    const { cookie, session } = app.values
    if (signedIn && session) await context.addCookies([{ name: cookie, value: session, url: app.url, httpOnly: true, sameSite: "Lax" }])
    await use(context)
  },

  // A test fails if a script does or it writes an error to the console, the application
  // answers with an error, or a file doesn't arrive. Stimulus only writes its errors there.
  problems: [async ({ context, allowed }, use) => {
    const problems: string[] = []
    context.on("weberror", (error) => problems.push(String(error.error())))
    context.on("console", (message) => {
      if (message.type() === "error" && ![aboutFile, sandboxed].some((known) => known.test(message.text()))) problems.push(`console: ${message.text()}`)
    })
    context.on("response", (response) => {
      const type = response.request().resourceType()
      const missing = response.status() === 404 && type !== "document" || response.status() >= 400 && type === "script"
      if (response.status() >= 500 || missing) problems.push(`${response.status()} ${response.url()}`)
    })
    context.on("requestfailed", (request) => {
      const reason = request.failure()?.errorText ?? ""
      if (!cancelled.test(reason)) problems.push(`${reason} ${request.url()}`)
    })
    await use(problems)
    expect(problems.filter((problem) => !allowed.some((pattern) => pattern.test(problem)))).toEqual([])
  }, { auto: true }],
})
