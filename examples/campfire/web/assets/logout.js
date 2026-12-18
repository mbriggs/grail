const endpoint = document.getElementById("push-endpoint")

async function unsubscribe() {
  const registration = await navigator.serviceWorker?.getRegistration(location.origin)
  const subscription = await registration?.pushManager?.getSubscription()
  if (subscription) {
    endpoint.value = subscription.endpoint
    await subscription.unsubscribe()
  }
}

// A missing or stalled push service must never prevent sign out.
endpoint.form.addEventListener("submit", async event => {
  event.preventDefault()
  try {
    await Promise.race([unsubscribe(), new Promise(resolve => setTimeout(resolve, 2000))])
  } catch {
    // Still submit the endpoint if the browser refused to unsubscribe.
  } finally {
    // An already settled promise can resume during the original submit
    // event. Queue the second submission after the browser finishes it.
    setTimeout(() => endpoint.form.requestSubmit(), 0)
  }
}, {once: true})
