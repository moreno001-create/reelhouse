// The page's worker: notifications, and videos sent here from a phone's share menu. Everything else goes to the server
// as without it.
addEventListener('install', () => skipWaiting())
addEventListener('activate', e => e.waitUntil(clients.claim()))

addEventListener('fetch', e => {
  if (e.request.method !== 'POST' || new URL(e.request.url).pathname !== '/share-target') return
  e.respondWith((async () => { // kept until the page takes them, which asks what to do with them
    try {
      const files = (await e.request.formData()).getAll('videos').filter(f => f.size), box = await caches.open('shared')
      let n = 0
      for (const f of files) await box.put(`/shared/${Date.now()}-${n++}`, new Response(f, { headers: { 'X-Name': encodeURIComponent(f.name), 'X-Modified': String(f.lastModified || 0), 'Content-Type': f.type || 'video/mp4' } }))
    } catch (err) { console.warn(err) }
    return Response.redirect('/#/shared', 303)
  })())
})

addEventListener('push', e => {
  let n = {}
  try { n = e.data.json() } catch { /* then there's only the name */ }
  e.waitUntil(registration.showNotification('Reelhouse', { body: n.text || 'Something is new.', icon: '/open/icon-192.png', tag: n.id, data: n.link }))
})
addEventListener('notificationclick', e => {
  e.notification.close()
  const link = /^#\//.test(e.notification.data) ? e.notification.data : '#/'
  e.waitUntil((async () => {
    const [page] = (await clients.matchAll({ type: 'window' })).filter(c => new URL(c.url).pathname === '/')
    if (!page) return clients.openWindow('/' + link)
    page.postMessage({ go: link })
    return page.focus()
  })())
})
