'use strict';

// ===== 戻る操作 =====
// iPhone の左端スワイプ・Android の戻るボタン・ブラウザの戻るを、画面内の「1 階層戻る」にそろえる。
//
// 開いている階層 (詳細 → 設定 → その下のページ → ドロワー・シート・モーダル) の数だけ履歴を積み、
// 戻る操作 (popstate) が来たら、減った分だけ上から閉じる。階層は画面の状態から数えるので、
// 画面を開閉する側のコードは履歴を意識しなくてよい (開閉を MutationObserver で見て合わせる)。
//
// 履歴に積むのはタップの直後だけにする。iOS はユーザー操作なしで積んだ履歴を戻る操作で読み飛ばし、
// popstate も出さずにページごと前へ戻ってしまう (WebKit bug 248303)。
// 操作なしで階層が増えたとき (起動時の画面復元など) は、次のタップで積む。

let backTraversing = false; // 自分で履歴を戻している最中 (その popstate では画面を閉じない)
let backTimer = 0;

// いま開いている階層を、下から順に「それを閉じる関数」で返す。
function openLayers() {
  const active = id => $(id).classList.contains('active');
  const layers = [];
  const settings = active('view-settings');
  // 詳細から設定を開いている間、詳細は隠れているが 1 階層として数える (設定を閉じると詳細に戻る)
  if (active('view-detail') || (settings && state.settingsReturnView === 'detail')) layers.push(showSessionList);
  if (settings) layers.push(hideSettings);
  const sub = document.querySelector('.settings-subview.active');
  if (sub) layers.push(sub.id === 'view-autopilot-rules' ? () => leaveAutopilotRules(true) : () => hideSettingsPages(true));
  if ($('drawer').classList.contains('open')) layers.push(closeDrawer);
  // シートとメニューは、背景をタップしたときと同じ経路で閉じる
  for (const el of document.querySelectorAll('.sheet-overlay:not([hidden])')) layers.push(() => el.click());
  if (!$('text-view-overlay').hidden) layers.push(closeTextView);
  if (!$('modal-overlay').hidden) layers.push(() => $('modal-cancel').click());
  return layers;
}

// 履歴の深さを、開いている階層の数に合わせる。
function syncBackHistory() {
  if (backTraversing) return;
  const want = openLayers().length;
  const have = history.state?.depth || 0;
  if (want < have) {
    // 画面のボタンで閉じた分だけ、履歴も戻す
    backTraversing = true;
    history.go(want - have);
    // 戻り先の履歴が無く popstate が来なかったときは、今の位置を正として続ける (固まらないための保険)
    clearTimeout(backTimer);
    backTimer = setTimeout(() => {
      backTraversing = false;
      history.replaceState({ depth: openLayers().length }, '');
    }, 1000);
  } else if (want > have && (navigator.userActivation?.isActive ?? true)) {
    for (let d = have + 1; d <= want; d++) history.pushState({ depth: d }, '');
  }
}

function initBack() {
  window.addEventListener('popstate', e => {
    if (backTraversing) {
      backTraversing = false;
      clearTimeout(backTimer);
      syncBackHistory(); // 戻している間に画面が変わっていれば合わせ直す
      return;
    }
    // 戻る操作: 減った階層の分だけ、上から閉じる
    const depth = e.state?.depth || 0;
    const layers = openLayers();
    for (let i = layers.length; i > depth; i--) layers[i - 1]();
  });

  const observer = new MutationObserver(syncBackHistory);
  for (const el of document.querySelectorAll('.view, .sheet-overlay, #modal-overlay, #text-view-overlay, #drawer')) {
    observer.observe(el, { attributes: true, attributeFilter: ['class', 'hidden'] });
  }
  // 操作なしで増えていた階層を、次のタップで積む (タップ自身の処理が終わってから数える)
  document.addEventListener('click', () => setTimeout(syncBackHistory), true);
}
