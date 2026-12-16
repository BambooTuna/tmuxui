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

async function renderPushState() {
  if (!pushSupported()) {
    $('push-state').textContent = '使えません';
    showPushError('このブラウザでは通知を使えません。iPhone は Safari の「ホーム画面に追加」から開いてください。');
    $('push-on').disabled = $('push-off').disabled = $('push-test').disabled = true;
    return;
  }
  const sub = pushReg && await pushReg.pushManager.getSubscription();
  const on = !!sub && Notification.permission === 'granted';
  $('push-state').textContent = on ? 'ON' : (Notification.permission === 'denied' ? 'ブラウザ側で拒否中' : 'OFF');
  $('push-on').classList.toggle('active', on);
  $('push-off').classList.toggle('active', !on);
}

function urlBase64ToUint8Array(s) {
  const raw = atob((s + '='.repeat((4 - s.length % 4) % 4)).replace(/-/g, '+').replace(/_/g, '/'));
  return Uint8Array.from(raw, c => c.charCodeAt(0));
}

async function pushOn() {
  showPushError('');
  try {
    if (await Notification.requestPermission() !== 'granted') {
      showPushError('通知が許可されませんでした。端末の設定で tmuxui の通知を許可してください。');
      return;
    }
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

// 通知の URL (/?pane=herdr:w1:p2) が指す pane を開く。見つかれば true。
function openPaneFromUrl(href) {
  const target = new URL(href, location.href).searchParams.get('pane');
  if (!target) return false;
  for (const s of state.sessions) {
    for (const w of s.windows) {
      if (w.panes.some(p => p.target === target)) {
        showWindowDetail(s.name, w.index, target);
        return true;
      }
    }
  }
  return false;
}

// 起動 URL に ?pane= があれば、前回の画面の復元より優先してその pane を開く。
// 再読み込みで開き直さないよう URL からは消す。
function openPaneFromLaunchUrl() {
  const opened = openPaneFromUrl(location.href);
  const url = new URL(location.href);
  if (url.searchParams.has('pane')) {
    url.searchParams.delete('pane');
    history.replaceState(history.state, '', url);
  }
  return opened;
}

function initPush() {
  $('push-on').addEventListener('click', pushOn);
  $('push-off').addEventListener('click', pushOff);
  $('push-test').addEventListener('click', pushTest);
  if (!pushSupported()) {
    renderPushState();
    return;
  }
  // 開いている tmuxui で通知がタップされたら、sw.js から pane の URL が届く
  navigator.serviceWorker.addEventListener('message', e => {
    if (e.data?.type === 'open-url') openPaneFromUrl(e.data.url);
  });
  navigator.serviceWorker.register('sw.js').then(reg => {
    pushReg = reg;
    renderPushState();
  }).catch(e => showPushError(`通知の準備に失敗しました (${e.message})`));
}
