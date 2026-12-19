const marker = "push-subscription-synced-session"
document.addEventListener("turbo:render", connect)
connect()

function connect() {
  const script = document.querySelector("[data-push-session]")
  if (!script) return
  const {pushSession, token} = script.dataset
  const bell = document.getElementById("subscribe")
  const seen = matchMedia("(display-mode: standalone)").matches ?
    "notifications-pwa-first-run-seen" : "notifications-first-run-seen"
  const supported = navigator.serviceWorker && window.Notification

  function ready() {
    if (bell?.isConnected) {
      const frame = bell.closest("turbo-frame")
      frame.setAttribute("src", frame.dataset.src)
    }
  }

  async function register(subscription) {
    const {endpoint, keys} = subscription.toJSON()
    const response = await fetch("/users/me/push_subscriptions", {
      method: "POST", redirect: "error",
      headers: {"Content-Type": "application/json", "X-CSRF-Token": token},
      body: JSON.stringify({push_subscription: {endpoint, p256dh_key: keys.p256dh, auth_key: keys.auth}})
    })
    return response.status
  }

  // Rotating credentials invalidates server subscriptions. Re-register a
  // browser that already has permission without prompting on page load.
  async function sync() {
    if (!supported || Notification.permission !== "granted") return
    const registration = await navigator.serviceWorker.getRegistration(location.origin)
    const subscription = await registration?.pushManager?.getSubscription()
    if (!subscription) return
    ready()
    if (localStorage.getItem(marker) === pushSession) return
    const status = await register(subscription)
    // A refusal during resync leaves the existing browser subscription alone.
    if (status === 200 || status === 422) localStorage.setItem(marker, pushSession)
  }

  function explain(title, text, settings = false) {
    const dialog = document.getElementById("notification-help")
    dialog.querySelector("h2").textContent = title
    dialog.querySelector("p").textContent = text
    const help = dialog.querySelector(".permission-settings")
    help.hidden = !settings
    dialog.showModal()
    if (settings) {
      const choices = [...help.querySelectorAll("details")].filter(item => item.getClientRects().length)
      if (choices.length === 1) choices[0].open = true
    }
  }

  async function enable() {
    if (!supported || Notification.permission === "denied") {
      return explain("Notifications aren’t allowed", "Check the permissions for Campfire, then try again.", true)
    }
    if (Notification.permission !== "granted" && await Notification.requestPermission() !== "granted") return
    await navigator.serviceWorker.register("/service-worker.js")
    const registration = await navigator.serviceWorker.ready
    const subscription = await registration.pushManager.subscribe({
      userVisibleOnly: true, applicationServerKey: bell.dataset.key
    })
    const status = await register(subscription)
    if (status === 422) await subscription.unsubscribe()
    if (status !== 200) throw new Error("Registration failed")
    ready()
    localStorage.setItem(marker, pushSession)
  }

  bell?.addEventListener("click", async () => {
    bell.classList.remove("btn--pulsing")
    document.cookie = `${seen}=true; Path=/; Max-Age=630720000; SameSite=Lax`
    bell.disabled = true
    try {
      await enable()
    } catch (error) {
      if (error.name === "AbortError") {
        explain("This browser can’t get notifications", navigator.brave ?
          "Open Settings > Privacy and security, turn on Use Google services for push messaging, then restart Brave." :
          "Use another browser or install Campfire on your phone to get notifications.")
      } else {
        explain("Couldn’t turn on notifications", "Check your connection and try again.")
      }
    } finally {
      bell.disabled = false
    }
  })

  sync().catch(() => {
    // Keep the subscription intact. A later page load can try again.
  }).finally(() => {
    if (!bell?.isConnected || bell.closest("turbo-frame").hasAttribute("src")) return
    bell.querySelector("img").src = "/assets/notification-bell-alert.svg"
    if (!document.cookie.split("; ").includes(seen + "=true")) bell.classList.add("btn--pulsing")
  })
}

if ("serviceWorker" in navigator && !matchMedia("(display-mode: standalone)").matches) {
  let prompt
  function refresh() {
    document.querySelectorAll(".pwa__instructions").forEach(help => {
      help.classList.toggle("pwa--can-install", !!prompt)
    })
  }
  function clear() {
    prompt = null
    refresh()
  }
  window.addEventListener("beforeinstallprompt", event => {
    if (!document.querySelector(".pwa__installer")) return
    event.preventDefault()
    prompt = event
    refresh()
  })
  window.addEventListener("appinstalled", clear)
  document.addEventListener("turbo:render", refresh)
  document.addEventListener("click", event => {
    if (!prompt || !event.target.closest(".pwa__installer button")) return
    prompt.prompt()
    clear()
  })
}
