self.addEventListener("push", event => {
  const {title, options} = event.data.json()
  event.waitUntil(Promise.all([
    self.registration.showNotification(title, options),
    self.navigator.setAppBadge?.(options.data.badge || 0)
  ]))
})

self.addEventListener("notificationclick", event => {
  event.notification.close()
  const target = new URL(event.notification.data.path, self.location.origin)
  if (target.origin === self.location.origin) event.waitUntil(openRoom(target.href))
})

async function openRoom(url) {
  const windows = await self.clients.matchAll({type:"window"})
  const active = windows.find(client => client.focused)
  if (active) await active.navigate(url)
  else await self.clients.openWindow(url)
}
