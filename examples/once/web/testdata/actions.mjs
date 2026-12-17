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
