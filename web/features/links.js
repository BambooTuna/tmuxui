'use strict';

// ペイン詳細の端末に出ている URL / パスを、タップ(クリック)で開く。
//  - URL: そのまま別タブで開く
//  - パス(herdr のセッションのみ): 確認のうえ serve でホストし、出てきた URL を開く
// xterm.js のリンク機能(hover してから click)には乗らない: スマホには hover が無く、iOS では
// タップが click にならないことがある。touchend / click の座標から自分で文字を引く。

// dys: 探す行(タップした行からのずれ)。指は1行ぶんくらいずれるので、タッチのときは上下の行も渡す。
function linkAtPoint(x, y, dys) {
  const canHost = findSession(state.currentSession)?.backend === 'herdr';
  for (const dy of dys) {
    const hit = termRowsAt(x, y, dy);
    const link = hit && linkAt(hit.rows, hit.at, hit.index, canHost);
    if (link) return link;
  }
  return null;
}

// noreferrer: このページのURLには ?token= が載っているので、開いた先へ Referer で渡さない。
function openLink(link) {
  if (link.kind === 'url') window.open(link.text, '_blank', 'noopener,noreferrer');
  else hostPath(link.text);
}

// 相対パスは、いま見ているペインの作業ディレクトリから辿る(サーバが新しいタブをそこで開く)。
async function hostPath(path) {
  const sessionName = state.currentSession;
  const pane = findPane(sessionName, state.currentWindow, state.currentPane);
  const command = await showModal({
    message: 'ホストして開く', input: true, inputValue: hostCommand(path), okLabel: 'ホスト', noFocus: true,
  });
  if (!command) return;
  let res;
  try {
    res = await apiFetch(`/api/sessions/${encodeURIComponent(sessionFullId(sessionName))}/host`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ command, cwd: pane?.path || '' }),
    });
  } catch (e) {
    res = { error: e.message };
  }
  if (!res.url) {
    alert(`ホストできませんでした: ${res.error}`);
    return;
  }
  // 待ったあとの window.open はブラウザに止められる(特に iOS)。もう一度タップをもらってから開く
  if (await showModal({ message: res.url, okLabel: '開く' })) window.open(res.url, '_blank', 'noopener,noreferrer');
}

function initLinks() {
  const el = $('pane-content');
  let start = null;
  el.addEventListener('touchstart', e => {
    start = e.touches.length === 1 ? { x: e.touches[0].clientX, y: e.touches[0].clientY, at: Date.now() } : null;
  }, { passive: true });
  el.addEventListener('touchend', e => {
    const s = start;
    start = null;
    const t = e.changedTouches[0];
    // 動いた=スクロール、長く押した=タップではない
    if (!s || Math.hypot(t.clientX - s.x, t.clientY - s.y) > 10 || Date.now() - s.at > 500) return;
    const link = linkAtPoint(t.clientX, t.clientY, [0, -1, 1]);
    if (!link) return;
    e.preventDefault(); // このあとブラウザが作る click で二重に開かない
    openLink(link);
  }, { passive: false });
  // マウス(PC)
  el.addEventListener('click', e => {
    if (terminal && terminal.hasSelection()) return; // 文字を選択するドラッグの終わり
    const link = linkAtPoint(e.clientX, e.clientY, [0]);
    if (link) openLink(link);
  });
}
