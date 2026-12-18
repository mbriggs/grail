customElements.define("people-filter", class extends HTMLElement {
  connectedCallback() {
    this.hidden = false
    const search = this.querySelector("input")
    const people = this.closest("section").querySelectorAll("[data-person]")
    search.oninput = () => {
      const query = search.value.toLowerCase()
      for (const person of people) person.hidden = !person.querySelector("strong").textContent.trim().toLowerCase().includes(query)
    }
  }
})
