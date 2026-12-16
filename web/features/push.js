'use strict';

// ===== 通知 (Web Push) =====
// この端末への通知の ON/OFF と、通知をタップしたときに該当 pane を開く処理。
// 通知の受信そのものは sw.js (service worker) が行う。

let pushReg = null;

function pushSupported() {
  return 'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window;
}

function showPushError(msg) {
  const el = $('push-error');
  el.textContent = msg;
  el.hidden = !msg;
}

// スイッチは操作の結果ではなく、実際の購読状態を映す (許可されなければ OFF に戻る)
async function renderPushState() {
  if (!pushSupported()) {
    showPushError('このブラウザでは通知を使えません。');
    $('push-enabled').disabled = $('push-test').disabled = true;
    return;
  }
  const sub = pushReg && await pushReg.pushManager.getSubscription();
  $('push-enabled').checked = !!sub && Notification.permission === 'granted';
  if (Notification.permission === 'denied') {
    showPushError('この端末の設定で tmuxui の通知が拒否されています。端末の設定から許可してください。');
  }
}

function urlBase64ToUint8Array(s) {
  const raw = atob((s + '='.repeat((4 - s.length % 4) % 4)).replace(/-/g, '+').replace(/_/g, '/'));
  return Uint8Array.from(raw, c => c.charCodeAt(0));
}

async function pushOn() {
  showPushError('');
  try {
    if (await Notification.requestPermission() !== 'granted') return renderPushState();
    const { publicKey } = await apiFetch('/api/push');
    let sub = await pushReg.pushManager.getSubscription();
    if (!sub) {
      sub = await pushReg.pushManager.subscribe({
        userVisibleOnly: true,
        applicationServerKey: urlBase64ToUint8Array(publicKey),
      });
    }
    await apiFetch('/api/push/subscribe', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(sub.toJSON()),
    });
  } catch (e) {
    showPushError(`通知を ON にできませんでした (${e.message})`);
  }
  renderPushState();
}

async function pushOff() {
  showPushError('');
  try {
    const sub = await pushReg.pushManager.getSubscription();
    if (sub) {
      await apiFetch('/api/push/unsubscribe', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ endpoint: sub.endpoint }),
      });
      await sub.unsubscribe();
    }
  } catch (e) {
    showPushError(`通知を OFF にできませんでした (${e.message})`);
  }
  renderPushState();
}

async function pushTest() {
  showPushError('');
  try {
    const { sent } = await apiFetch('/api/push/test', { method: 'POST' });
    if (!sent) showPushError('通知を ON にしている端末がありません');
  } catch (e) {
    showPushError(`送れませんでした (${e.message})`);
  }
}

// ===== 通知のタップで pane を開く =====
// 行き先は 3 つの経路で届く: 起動 URL の ?pane=、sw.js からの message、sw.js が Cache に残した値。
// iPhone では message が届かないまま前面に出たり、?pane= なしで起動し直されたりするので、
// どの経路で届いても pendingPane に入れ、一覧にその pane が現れるまで pane_list のたびに試す。
const NOTIFIED_CACHE = 'tmuxui-nav'; // sw.js と同じ名前
const NOTIFIED_KEY = '/__notified-pane';
let pendingPane = null; // { target, at }

function requestPane(href, at = Date.now()) {
  const target = notifiedPaneTarget(href, at, Date.now());
  if (!target) return;
  pendingPane = { target, at };
  tryOpenPendingPane();
}

// 起動時と、pane_list が届くたび (sessions.js) に呼ぶ
function tryOpenPendingPane() {
  if (!pendingPane) return;
  const { target, at } = pendingPane;
  if (Date.now() - at > NOTIFIED_TTL_MS) {
    pendingPane = null;
    return;
  }
  for (const s of state.sessions) {
    for (const w of s.windows) {
      if (!w.panes.some(p => p.target === target)) continue;
      pendingPane = null;
      pendingRestore = null; // 前回の画面の復元より、通知の pane を優先する
      // 設定画面を開いたまま通知をタップしても、その pane が前に出るように設定を閉じる
      hideSettingsPages();
      $('view-settings').classList.remove('active');
      // 同じタップが message と Cache の両方から届くので、すでに開いていれば開き直さない
      if (state.currentPane !== target || !$('view-detail').classList.contains('active')) {
        showWindowDetail(s.name, w.index, target);
      }
      return;
    }
  }
}

// sw.js がタップ時に残した行き先を読んで消す
async function takeNotifiedPane() {
  try {
    const cache = await caches.open(NOTIFIED_CACHE);
    const res = await cache.match(NOTIFIED_KEY);
    if (!res) return;
    await cache.delete(NOTIFIED_KEY);
    const { url, at } = await res.json();
    requestPane(url, at);
  } catch (e) {
    // Cache API がない (http で開いている) ときは、起動 URL と message だけで動く
  }
}

// タップで起動・復帰した直後は、sw.js が行き先を書き終える前に読んでしまうことがあるので、
// 少しあとにもう一度読む。
function checkNotifiedPane() {
  setTimeout(takeNotifiedPane, 1500);
  return takeNotifiedPane();
}

// 起動時: URL の ?pane= と、保存された行き先を pendingPane に入れる。
// 再読み込みで開き直さないよう URL からは消す。
function loadNotifiedPane() {
  const url = new URL(location.href);
  if (url.searchParams.has('pane')) {
    requestPane(location.href);
    url.searchParams.delete('pane');
    history.replaceState(history.state, '', url);
  }
  return checkNotifiedPane();
}

function initPush() {
  $('push-enabled').addEventListener('change', e => (e.target.checked ? pushOn() : pushOff()));
  $('push-test').addEventListener('click', pushTest);
  if (!pushSupported()) {
    renderPushState();
    return;
  }
  // 開いている tmuxui で通知がタップされたら、sw.js から pane の URL が届く
  navigator.serviceWorker.addEventListener('message', e => {
    if (e.data?.type !== 'open-url') return;
    requestPane(e.data.url);
    takeNotifiedPane(); // 同じ行き先が Cache にも残っているので消す
  });
  // 裏に回っていた tmuxui が通知のタップで前に出たとき
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) checkNotifiedPane();
  });
  window.addEventListener('pageshow', checkNotifiedPane);
  navigator.serviceWorker.register('sw.js').then(reg => {
    pushReg = reg;
    renderPushState();
  }).catch(e => showPushError(`通知の準備に失敗しました (${e.message})`));
}
