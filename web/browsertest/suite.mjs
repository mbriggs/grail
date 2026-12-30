// Starts the application for one test. browsertest.Suite serves the other end.
import {request} from "node:http"

const headers = {authorization: "Bearer " + process.env.GRAIL_BROWSER_TOKEN}

function send(method, path) {
  return new Promise((resolve, reject) => {
    request(process.env.GRAIL_BROWSER_APPS + path, {method, headers, agent: false}, resolve).on("error", reject).end()
  })
}

async function body(response) {
  let text = ""
  for await (const part of response) text += part
  return text.trim()
}

// The response stays open while the test runs. When this process dies it closes, and Grail
// stops the application.
function firstLine(response) {
  return new Promise((resolve, reject) => {
    let text = ""
    response.setEncoding("utf8")
    response.on("data", part => {
      text += part
      if (text.endsWith("\n")) resolve(text)
    })
    response.on("error", reject)
    response.on("end", () => reject(new Error("the application's address never arrived")))
  })
}

// The title names the application in the output of the Go test.
export async function startApp(title = "app") {
  const response = await send("POST", "/?" + new URLSearchParams({title}))
  if (response.statusCode !== 200) throw new Error(await body(response))
  const {id, ...app} = JSON.parse(await firstLine(response))
  response.on("error", () => {}) // It ends with the application.
  return {
    ...app,
    async stop() {
      const stopped = await send("DELETE", "/" + id)
      const problem = await body(stopped)
      if (stopped.statusCode !== 200) throw new Error(problem)
    },
  }
}
