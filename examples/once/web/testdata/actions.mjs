export async function messageAction(article, name) {
  await article.getByRole("button", {name:"Message options"}).click()
  const role = name === "Reply" ? "button" : "link"
  await article.getByRole(role, {name, exact:true}).click()
}

export function postWithClientID(page, text, id) {
  return page.evaluate(async ({text,id}) => {
    const form = document.querySelector('form[action$="/messages"]')
    const body = new URLSearchParams(new FormData(form))
    body.set("message[body]",text)
    body.set("message[client_message_id]",id)
    const response = await fetch(form.action,{method:"POST",body,headers:{Accept:"text/vnd.turbo-stream.html"}})
    return response.status
  }, {text,id})
}

export async function deleteFrom(page, session, path) {
  const token = await page.locator("form:has(#composer) [name=authenticity_token]").inputValue()
  const response = await session.delete(new URL(path,page.url()).href, {
    headers:{"X-CSRF-Token":token, Accept:"text/html"}, maxRedirects:0
  })
  if (![302,303].includes(response.status())) throw new Error(path + " " + response.status())
}
