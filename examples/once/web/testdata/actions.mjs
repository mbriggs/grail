export async function messageAction(article, name) {
  await article.getByRole("button", {name:"Message options"}).click()
  const role = name === "Reply" ? "button" : "link"
  await article.getByRole(role, {name, exact:true}).click()
}
