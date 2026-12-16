'use strict';

// DOMContentLoaded で各 feature の init() を呼ぶだけの起動処理。
// 個々の DOM イベント登録は各 features/*.js の init 関数に閉じている。

async function applyStoredPreferences() {
  const prefs = await loadPreferences();
  if (prefs.theme) {
    applyTheme(prefs.theme, false);
  }
  if (Array.isArray(prefs.pinnedSessions)) {
    state.pinnedSessions = prefs.pinnedSessions.filter(n => typeof n === 'string');
    // 一覧はセッション変化時しか再描画されないため、prefsが後着した場合に備えて描画し直す
    renderSessionList();
  }
}

document.addEventListener('DOMContentLoaded', () => {
  state.token = new URLSearchParams(location.search).get('token') || '';

  // PWA: 初期履歴を上書きして「白い画面」への戻りを防止
  if (window.navigator.standalone) {
    history.replaceState({ tmuxui: true }, '');
    window.addEventListener('popstate', e => {
      if (!e.state || !e.state.tmuxui) {
        history.pushState({ tmuxui: true }, '');
      }
    });
  }

  initSettings();
  initAutopilot();
  initPush();
  initSessions();
  initInputBar();
  initFiler();
  initSnippetSheet();
  initRemoteScrollButtons();
  initTextView();

  connectWS();
  applyStoredPreferences();
  // 前回見ていた画面へ戻す。端末は表示時点のフォントで文字幅を測るため、同梱フォントの
  // 読み込みを待ってから開く(待たないと桁数がずれる)。フォントが来なくても1.5秒で諦めて進む。
  const fontReady = document.fonts && document.fonts.load
    ? Promise.race([
        document.fonts.load('12px "JetBrainsMono NF"').catch(() => {}),
        new Promise(resolve => setTimeout(resolve, 1500)),
      ])
    : Promise.resolve();
  // 通知のタップで開かれたときは、前回の画面よりその pane を優先する
  Promise.all([loadSessions(), fontReady]).then(() => {
    if (openPaneFromLaunchUrl()) pendingRestore = null;
    armRestoreView();
  });
  // 復元待ちの間は一覧を隠しているので、回線が悪く一覧の取得が返ってこないときでも
  // 3秒で一覧を出す(その後に届いたpane_listでも復元は試みる)。
  setTimeout(armRestoreView, 3000);
});
