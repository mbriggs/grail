// Snapshot before localization and player setup change the DOM. Cable
// can replace the presentation independently of the header and actions.
const markup = new WeakMap()

export function rememberPart(node) {
  markup.set(node, node.outerHTML)
}

function parts(article) {
  return article.querySelectorAll(":scope > .message__body > *")
}

export function remember(article) {
  for (const node of parts(article)) rememberPart(node)
  return article
}

export function unchangedBody(post, incoming) {
  const current = parts(post)
  const next = parts(incoming)
  return current.length > 0 && current.length === next.length && [...current].every((node, i) =>
    markup.has(node) && markup.get(node) === markup.get(next[i]))
}

function rememberPage(root) {
  root.querySelectorAll("[data-stream] > article:has(message-content)").forEach(remember)
}

rememberPage(document)
document.addEventListener("turbo:before-render", event => rememberPage(event.detail.newBody))
