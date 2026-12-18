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

function unchangedBody(post, incoming) {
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

export const editing = ".message__body-content--editing"
export const draftSelector = editing + ", .boost-form, .boost-draft"

// The authorized page determines order and membership. Reuse mounted
// players and editors, but always refresh the separately delivered boosts.
export function mergeHistory(timeline, history, drafts) {
  const remaining = new Map([...timeline.children].map(post => [post.id, post]))
  for (const [i, article] of history.entries()) {
    const post = remaining.get(article.id)
    if (!post) continue
    const unchanged = unchangedBody(post, article)
    if (!unchanged && !drafts.includes(post)) continue
    if (!unchanged && !post.querySelector(editing)) {
      post.querySelector(".message__body").replaceWith(article.querySelector(".message__body"))
    }
    post.querySelector(".boosts").replaceWith(article.querySelector(".boosts"))
    remaining.delete(post.id)
    history[i] = post
  }
  for (const post of remaining.values()) post.remove()
  let next = timeline.firstElementChild
  for (const article of history) {
    if (article !== next) timeline.insertBefore(article, next)
    else next = next.nextElementSibling
  }
}
