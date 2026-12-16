'use strict';

// Web Push 通知の受信と、タップしたときに tmuxui の該当 pane を開くだけの service worker。
// オフラインキャッシュはしない (画面は常にサーバーから取る)。

self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', event => event.waitUntil(self.clients.claim()));

self.addEventListener('push', event => {
  let data = {};
  try {
    data = event.data ? event.data.json() : {};
  } catch (e) {
    data = { title: 'tmuxui', body: event.data ? event.data.text() : '' };
  }
  event.waitUntil(self.registration.showNotification(data.title || 'tmuxui', {
    body: data.body || '',
    tag: data.tag || undefined,
    icon: 'icon-192.png',
    badge: 'icon-192.png',
    data: { url: data.url || '/' },
  }));
});

self.addEventListener('notificationclick', event => {
  event.notification.close();
  const url = new URL(event.notification.data?.url || '/', self.location.origin).href;
  event.waitUntil((async () => {
    const wins = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
    // 開いている tmuxui があれば、そこで該当 pane を開く (ページを読み直さない)
    for (const win of wins) {
      if (new URL(win.url).origin === self.location.origin) {
        win.postMessage({ type: 'open-url', url });
        return win.focus();
      }
    }
    return self.clients.openWindow(url);
  })());
});
