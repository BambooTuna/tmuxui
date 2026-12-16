'use strict';

// ===== Autopilot =====
// herdr 上で確認待ちになったエージェントに代わりに答える機能の ON/OFF・通知の設定と、判断条件テキストの編集。
// 判断はサーバー (internal/autopilot) が行い、ここは /api/autopilot を読み書きするだけ。
// 画面は設定のルート (スイッチ) と、その下の「判断の条件」「最近の判断」ページに分かれる。

const AUTOPILOT_POLL_MS = 5000;
const AUTOPILOT_ACTION_LABELS = {
  approved: '承認',
  denied: '却下',
  escalated: '本人待ち',
  skipped: 'スキップ',
  error: 'エラー',
};
let autopilotPending = 0;      // 進行中の保存。この間はポーリングで画面を上書きしない
let autopilotRequestError = ''; // 直近の保存の失敗 (次に成功するまで出す)
let autopilotSavedTexts = { approve: '', deny: '' };
let autopilotEventsKey = null;

async function loadAutopilot() {
  try {
    renderAutopilot(await apiFetch('/api/autopilot'), true);
  } catch (e) {
    autopilotRequestError = '状態を取得できませんでした';
    showAutopilotError(autopilotRequestError);
  }
}

// fillTexts が true のときだけ条件の入力欄を上書きする (ポーリング中に編集内容を消さないため)
function renderAutopilot(st, fillTexts) {
  for (const el of document.querySelectorAll('[data-autopilot-only]')) el.hidden = !st.available;
  if (!st.available) return;

  $('autopilot-enabled').checked = st.settings.enabled;
  for (const el of document.querySelectorAll('[data-autopilot-opt]')) {
    el.checked = !!st.settings[el.dataset.autopilotOpt];
  }
  showAutopilotError(autopilotRequestError
    || (st.settings.enabled && !st.judge ? 'ON ですが、Claude の接続設定が見つからないため動いていません。' : '')
    || (st.lastError ? `直近のエラー (${formatAutopilotTime(st.lastErrorAt)}): ${st.lastError}` : ''));

  autopilotSavedTexts = { approve: st.texts.approve || '', deny: st.texts.deny || '' };
  if (fillTexts) fillAutopilotTexts();
  updateAutopilotSave();

  const latest = st.events[0];
  $('autopilot-latest').textContent = latest
    ? `${AUTOPILOT_ACTION_LABELS[latest.action] || latest.action} ${formatAutopilotTime(latest.time)}`
    : 'なし';
  renderAutopilotEvents(st.events);
}

function renderAutopilotEvents(events) {
  // 中身が変わっていなければ描き直さない (開いた行やスクロール位置を保つ)
  const key = JSON.stringify(events);
  if (key === autopilotEventsKey) return;
  autopilotEventsKey = key;

  $('autopilot-events-empty').hidden = events.length > 0;
  const list = $('autopilot-events');
  list.replaceChildren();
  for (const ev of events) {
    const row = document.createElement('button');
    row.type = 'button';
    row.className = 'autopilot-event';
    row.setAttribute('aria-expanded', 'false');
    row.addEventListener('click', () => {
      row.setAttribute('aria-expanded', row.getAttribute('aria-expanded') === 'true' ? 'false' : 'true');
    });

    const title = document.createElement('div');
    title.className = 'autopilot-event-title';
    title.textContent = ev.title;

    const meta = document.createElement('div');
    meta.className = 'autopilot-event-meta';
    const action = document.createElement('span');
    action.className = 'autopilot-event-action';
    action.dataset.action = ev.action;
    action.textContent = AUTOPILOT_ACTION_LABELS[ev.action] || ev.action;
    const time = document.createElement('span');
    time.textContent = formatAutopilotTime(ev.time);
    meta.append(action, time);

    const reason = document.createElement('div');
    reason.className = 'autopilot-event-reason';
    reason.textContent = ev.reason;

    row.append(title, meta, reason);
    const li = document.createElement('li');
    li.appendChild(row);
    list.appendChild(li);
  }
}

function formatAutopilotTime(s) {
  const d = new Date(s);
  if (isNaN(d)) return s;
  return `${d.getMonth() + 1}/${d.getDate()} ${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

function showAutopilotError(msg) {
  const el = $('autopilot-error');
  el.textContent = msg;
  el.hidden = !msg;
}

// 保存して、返ってきた状態で画面を更新する。失敗したらサーバーの状態に戻す (スイッチが嘘をつかないように)。
async function autopilotRequest(path, body) {
  autopilotPending++;
  try {
    const st = await apiFetch(path, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
    autopilotRequestError = '';
    renderAutopilot(st, false);
    return true;
  } catch (e) {
    autopilotRequestError = `保存できませんでした (${e.message})`;
    showAutopilotError(autopilotRequestError);
    apiFetch('/api/autopilot').then(st => renderAutopilot(st, false)).catch(() => {});
    return false;
  } finally {
    autopilotPending--;
  }
}

function saveAutopilotSettings() {
  const body = { enabled: $('autopilot-enabled').checked };
  for (const el of document.querySelectorAll('[data-autopilot-opt]')) body[el.dataset.autopilotOpt] = el.checked;
  autopilotRequest('/api/autopilot/settings', body);
}

// ----- 判断の条件 -----
function fillAutopilotTexts() {
  $('autopilot-approve').value = autopilotSavedTexts.approve;
  $('autopilot-deny').value = autopilotSavedTexts.deny;
}

function autopilotTextsDirty() {
  return $('autopilot-approve').value !== autopilotSavedTexts.approve
    || $('autopilot-deny').value !== autopilotSavedTexts.deny;
}

// 保存ボタンは変更があるときだけ押せる。保存直後は「保存済み」と出して完了を伝える。
function updateAutopilotSave(justSaved) {
  const btn = $('autopilot-save');
  const dirty = autopilotTextsDirty();
  btn.disabled = !dirty;
  if (dirty) btn.textContent = '保存';
  else if (justSaved) btn.textContent = '保存済み';
}

async function saveAutopilotTexts() {
  $('autopilot-save').disabled = true;
  const ok = await autopilotRequest('/api/autopilot/texts', {
    approve: $('autopilot-approve').value,
    deny: $('autopilot-deny').value,
  });
  const err = $('autopilot-rules-error');
  err.textContent = ok ? '' : autopilotRequestError;
  err.hidden = ok;
  updateAutopilotSave(ok);
}

// 保存していない変更があれば、戻る前に破棄してよいか確かめる
async function leaveAutopilotRules(instant) {
  if (autopilotTextsDirty()) {
    if (!await showModal({ message: '保存していない変更を破棄しますか？', okLabel: '破棄', okDanger: true })) return;
    fillAutopilotTexts();
    updateAutopilotSave();
  }
  hideSettingsPages(instant);
}

function initAutopilot() {
  $('autopilot-enabled').addEventListener('change', saveAutopilotSettings);
  for (const el of document.querySelectorAll('[data-autopilot-opt]')) {
    el.addEventListener('change', saveAutopilotSettings);
  }
  $('autopilot-approve').addEventListener('input', () => updateAutopilotSave());
  $('autopilot-deny').addEventListener('input', () => updateAutopilotSave());
  $('autopilot-save').addEventListener('click', saveAutopilotTexts);
  $('autopilot-rules-back').addEventListener('click', leaveAutopilotRules);
  // 設定画面 (下の階層のページを含む) を開いている間だけ、状態と判断ログを更新する
  setInterval(() => {
    if (!$('view-settings').classList.contains('active') || autopilotPending) return;
    apiFetch('/api/autopilot').then(st => { if (!autopilotPending) renderAutopilot(st, false); }).catch(() => {});
  }, AUTOPILOT_POLL_MS);
}
