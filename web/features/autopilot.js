'use strict';

// ===== Autopilot =====
// herdr 上で確認待ちになったエージェントに代わりに答える機能の ON/OFF・通知の設定と、判断条件テキストの編集。
// 判断はサーバー (internal/autopilot) が行い、ここは /api/autopilot を読み書きするだけ。

const AUTOPILOT_POLL_MS = 5000;
const AUTOPILOT_ACTION_LABELS = {
  approved: '承認',
  denied: '却下',
  escalated: '本人待ち',
  skipped: 'スキップ',
  error: 'エラー',
};
let autopilotBusy = false;
let autopilotSettings = null;

async function loadAutopilot() {
  try {
    renderAutopilot(await apiFetch('/api/autopilot'), true);
  } catch (e) {
    showAutopilotError('状態を取得できませんでした');
  }
}

// fillTexts が true のときだけテキスト欄を上書きする (ポーリング中に編集内容を消さないため)
function renderAutopilot(st, fillTexts) {
  $('autopilot-section').hidden = !st.available;
  if (!st.available) return;
  autopilotSettings = st.settings;
  const on = st.settings.enabled;
  $('autopilot-state').textContent = st.running ? '動作中'
    : on ? '停止中 (Claude の接続設定が見つかりません)' : '停止中';
  $('autopilot-on').classList.toggle('active', on);
  $('autopilot-off').classList.toggle('active', !on);
  document.querySelectorAll('[data-autopilot-opt]').forEach(btn => {
    btn.classList.toggle('active', !!st.settings[btn.dataset.autopilotOpt] === (btn.dataset.value === 'on'));
  });
  if (st.lastError && !$('autopilot-error').classList.contains('autopilot-notice')) {
    showAutopilotError(`直近のエラー: ${st.lastError}`);
  }
  if (fillTexts) {
    $('autopilot-approve').value = st.texts.approve || '';
    $('autopilot-deny').value = st.texts.deny || '';
  }
  const list = $('autopilot-events');
  list.replaceChildren();
  if (!st.events.length) {
    const li = document.createElement('li');
    li.className = 'settings-hint';
    li.textContent = 'まだ判断していません';
    list.appendChild(li);
  }
  for (const ev of st.events) {
    const li = document.createElement('li');
    li.className = 'autopilot-event';
    const head = document.createElement('div');
    head.className = 'autopilot-event-head';
    const action = document.createElement('span');
    action.className = 'autopilot-event-action';
    action.dataset.action = ev.action;
    action.textContent = AUTOPILOT_ACTION_LABELS[ev.action] || ev.action;
    const time = document.createElement('span');
    time.textContent = formatAutopilotTime(ev.time);
    const title = document.createElement('span');
    title.textContent = ev.title;
    head.append(action, time, title);
    const reason = document.createElement('div');
    reason.textContent = ev.reason;
    li.append(head, reason);
    list.appendChild(li);
  }
}

function formatAutopilotTime(s) {
  const d = new Date(s.replace(/([+-]\d{2})(\d{2})$/, '$1:$2'));
  if (isNaN(d)) return s;
  return `${d.getMonth() + 1}/${d.getDate()} ${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

function showAutopilotError(msg) {
  const el = $('autopilot-error');
  el.classList.remove('autopilot-notice');
  el.textContent = msg;
  el.hidden = !msg;
}

// 保存完了などの一時的なお知らせ。エラー欄を流用し、数秒で消す
function showAutopilotNotice(msg) {
  const el = $('autopilot-error');
  el.classList.add('autopilot-notice');
  el.textContent = msg;
  el.hidden = false;
  setTimeout(() => { if (el.textContent === msg) el.hidden = true; }, 3000);
}

async function autopilotRequest(path, options, doneMsg) {
  if (autopilotBusy) return;
  autopilotBusy = true;
  showAutopilotError('');
  try {
    renderAutopilot(await apiFetch(path, options), false);
    if (doneMsg) showAutopilotNotice(doneMsg);
  } catch (e) {
    showAutopilotError(`失敗しました (${e.message})`);
  } finally {
    autopilotBusy = false;
  }
}

function saveAutopilotTexts() {
  autopilotRequest('/api/autopilot/texts', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      approve: $('autopilot-approve').value,
      deny: $('autopilot-deny').value,
    }),
  }, '保存しました');
}

function saveAutopilotSettings(patch) {
  if (!autopilotSettings) return;
  autopilotRequest('/api/autopilot/settings', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ...autopilotSettings, ...patch }),
  });
}

function initAutopilot() {
  $('autopilot-on').addEventListener('click', () => saveAutopilotSettings({ enabled: true }));
  $('autopilot-off').addEventListener('click', () => saveAutopilotSettings({ enabled: false }));
  document.querySelectorAll('[data-autopilot-opt]').forEach(btn => {
    btn.addEventListener('click', () => saveAutopilotSettings({ [btn.dataset.autopilotOpt]: btn.dataset.value === 'on' }));
  });
  $('autopilot-save').addEventListener('click', saveAutopilotTexts);
  // 設定画面を開いている間だけ、状態と判断ログを更新する
  setInterval(() => {
    if (!$('view-settings').classList.contains('active') || autopilotBusy) return;
    apiFetch('/api/autopilot').then(st => renderAutopilot(st, false)).catch(() => {});
  }, AUTOPILOT_POLL_MS);
}
