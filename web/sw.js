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
    // iPhone では下の message が届かないまま前面に出たり、URL なしで起動し直されたりする。
    // 画面側が起動時・復帰時に読めるよう、行き先を Cache にも残す (service worker は localStorage を
    // 使えない)。名前は web/features/push.js と合わせる。
    const remember = caches.open('tmuxui-nav')
      .then(c => c.put('/__notified-pane', new Response(JSON.stringify({ url, at: Date.now() }))))
      .catch(() => {});
    const [wins] = await Promise.all([
      self.clients.matchAll({ type: 'window', includeUncontrolled: true }),
      remember,
    ]);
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
