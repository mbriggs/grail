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

  // A test fails if a script does, the application answers with an error, or a file doesn't arrive.
  problems: [async ({ context, allowed }, use) => {
    const problems: string[] = []
    context.on("weberror", (error) => problems.push(String(error.error())))
    context.on("response", (response) => {
      const missing = response.status() === 404 && response.request().resourceType() !== "document"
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
