const marker = "push-subscription-synced-session"

// Rotating credentials invalidates server subscriptions. Re-register a
// browser that already has permission without prompting on page load.
async function sync() {
  if (!navigator.serviceWorker || window.Notification?.permission !== "granted") return
  const {pushSession, token} = document.querySelector("[data-push-session]").dataset
  if (localStorage.getItem(marker) === pushSession) return
  const registration = await navigator.serviceWorker.getRegistration(location.origin)
  const subscription = await registration?.pushManager?.getSubscription()
  if (!subscription) return
  const {endpoint, keys} = subscription.toJSON()
  const response = await fetch("/users/me/push_subscriptions", {
    method: "POST", redirect: "error",
    headers: {"Content-Type": "application/json", "X-CSRF-Token": token},
    body: JSON.stringify({push_subscription: {endpoint, p256dh_key: keys.p256dh, auth_key: keys.auth}})
  })
  if (response.ok) localStorage.setItem(marker, pushSession)
}

sync().catch(() => {
  // A failed sync leaves the browser subscription intact for the next load.
})
