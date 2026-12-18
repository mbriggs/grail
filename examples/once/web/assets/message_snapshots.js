// Capture the same markup for the initial page, history and live appends.
// Localizing timestamps or mounting a player changes the live DOM. An edit
// replaces message-content, so it cannot inherit the previous snapshot.
const bodies = new WeakMap()

export function remember(article) {
  bodies.set(article.querySelector("message-content"), article.querySelector(".message__body").innerHTML)
  return article
}

export function unchangedBody(post, incoming) {
  const original = bodies.get(post.querySelector("message-content"))
  return original !== undefined && original === bodies.get(incoming.querySelector("message-content"))
}

function rememberPage(root) {
  root.querySelectorAll("[data-stream] > article:has(message-content)").forEach(remember)
}

rememberPage(document)
document.addEventListener("turbo:before-render", event => rememberPage(event.detail.newBody))
