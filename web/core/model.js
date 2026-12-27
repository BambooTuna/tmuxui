'use strict';

// セッション一覧の「どう見せるか」を決める判定・整形だけを集めたモジュール。
// DOMにもグローバル状態にも触らないので、test/web-model.test.mjs からそのまま読み込んで確かめられる。

// ===== Agent Status =====
// herdrバックエンドのagent_status(idle/working/blocked/done/unknown)の表示用ラベル。
// unknown(agentが紐付いていないペイン/タブ)はラベルもドットも出さない。
const AGENT_STATUS_LABELS = { blocked: '要対応', working: '作業中', idle: '待機', done: '完了' };
// 一覧上部の絞り込みに出す状態。待機は「何も起きていない」ので絞り込み対象にしない。
const FILTER_STATUSES = ['blocked', 'working', 'done'];

// herdrのdisplay_name(workspace.label)は未設定だと空/数字のみのことがあり、
// そのまま出すと読みにくい。その場合はUUIDそのまま(session.name)ではなく、
// 末尾6文字だけを使った"Workspace xxxxxx"にフォールバックする。
// tmuxセッション(backend!=='herdr')はdisplay_name自体を持たないため従来通りsession.nameを使う。
function sessionDisplayName(session) {
  if (!session) return '';
  const name = session.display_name;
  const meaningful = name && String(name).trim() !== '' && !/^\d+$/.test(String(name).trim());
  if (meaningful) return name;
  if (session.backend === 'herdr') {
    return `Workspace ${String(session.name).slice(-6)}`;
  }
  return session.name || '';
}

// タブ(window)の状態。配下のペインが1つでも入力待ちならタブごと要対応として扱う
// (herdrのタブ集約状態が追いつく前でも見落とさないため)。状態なしは空文字。
function windowStatus(win) {
  if ((win.panes || []).some(p => p.agent_status === 'blocked')) return 'blocked';
  return AGENT_STATUS_LABELS[win.agent_status] ? win.agent_status : '';
}

// workspace全体の状態(畳んだグループの見出しで1workspace=1セルに使う)。
function sessionStatus(session) {
  if ((session.windows || []).some(w => windowStatus(w) === 'blocked')) return 'blocked';
  return AGENT_STATUS_LABELS[session.agent_status] ? session.agent_status : '';
}

// ユーザーかエージェントが付けたタブ名。herdrのタブ名は未設定(空/連番)のことが多いので、
// その場合はエージェントが付けた端末タイトル(作業内容の要約)を使う。どちらも無ければ空文字。
function namedTabTitle(win) {
  const name = String(win.name || '').trim();
  if (name && !/^\d+$/.test(name)) return name;
  return (win.panes || []).map(p => String(p.title || '').trim()).find(Boolean) || '';
}

function tabTitle(win) {
  return namedTabTitle(win) || `Tab ${win.index}`;
}

// 一覧でそのworkspaceを代表するタブ: 入力待ちがあればそれ、無ければ最後に見ていたタブ。
// 行に出す一言と、行をタップして開くタブを同じにして「見えているものがそのまま開く」ようにする。
function headlineWindow(session) {
  const wins = session.windows || [];
  return wins.find(w => windowStatus(w) === 'blocked') || wins.find(w => w.active) || wins[0];
}

// 同じリポジトリのworkspace(本体チェックアウトとworktree)を1つのグループにまとめる。
// 並びは入力順(ピン順→サーバ順)のまま、グループは最初のメンバーの位置に置く。グループ内は
// 本体を先頭に固定する。1件しか開いていないリポジトリは見出しを付けても冗長なので素の行にする。
function groupSessions(sessions) {
  const byRepo = new Map();
  for (const s of sessions) {
    if (!s.repo_key) continue;
    if (!byRepo.has(s.repo_key)) byRepo.set(s.repo_key, []);
    byRepo.get(s.repo_key).push(s);
  }
  const out = [];
  const placed = new Set();
  for (const s of sessions) {
    const members = byRepo.get(s.repo_key);
    if (!members || members.length < 2) {
      out.push({ session: s });
    } else if (!placed.has(s.repo_key)) {
      placed.add(s.repo_key);
      out.push({
        key: s.repo_key,
        name: s.repo_name || sessionDisplayName(members[0]),
        members: [...members.filter(m => !m.linked_worktree), ...members.filter(m => m.linked_worktree)],
      });
    }
  }
  return out;
}

// ===== Pane Label =====
// ペインの短い名前。エージェントが動いていればその名前(端末タイトルは作業内容の要約で長く、
// タブ名として既に出ている)。素のシェルは端末タイトル→コマンド名の順で、どれも無ければ"shell"。
function paneLabel(pane) {
  if (pane.agent) return pane.agent;
  if (pane.title && !pane.title.includes('.local') && pane.title !== pane.cmd) {
    return pane.title;
  }
  return pane.cmd || 'shell';
}

function paneLabels(panes) {
  const labels = panes.map(p => paneLabel(p));
  const count = {};
  for (const l of labels) count[l] = (count[l] || 0) + 1;
  const idx = {};
  return labels.map(l => {
    if (count[l] > 1) {
      idx[l] = (idx[l] || 0) + 1;
      return `${l} #${idx[l]}`;
    }
    return l;
  });
}

// 通知のタップで届いた行き先 (https://host/?pane=herdr:w1:p2) から pane の target を取り出す。
// タップから時間が経ったものは捨てる: 開けなかった通知が、あとで tmuxui を開いたときに画面を奪わないようにする。
const NOTIFIED_TTL_MS = 60000;
function notifiedPaneTarget(href, at, now) {
  if (!(now - at <= NOTIFIED_TTL_MS)) return null;
  try {
    return new URL(href).searchParams.get('pane') || null;
  } catch (e) {
    return null;
  }
}

// ===== 端末に出ている URL / パス =====
// 端末の1行から、タップで開ける URL とパスを取り出す。herdr の pane.read はリンクの印(OSC 8)を
// 運ばず、色もパス専用ではない(Claude Code のコード表記と同じ色)ので、文字の並びだけで決める。
// 使う文字は ASCII に限る: 日本語の文にじかに続くもの(「…/a.md）。」)をそこで切るためと、
// パスをシェルのコマンドにするので記号を入れないため。URL を先に取り、その内側はパスにしない。
const LINK_RE = /https?:\/\/[\w\-.~:/?#[\]@!$&'()*+,;=%]+|[\w\-.+@~]*\/[\w\-.+@/]*/g;

function findLinks(text) {
  const links = [];
  for (const m of text.matchAll(LINK_RE)) {
    const url = m[0].startsWith('http');
    let s = m[0];
    // 文末の句読点と、開きの無い閉じ括弧は文のほうのもの
    for (;;) {
      const c = s[s.length - 1];
      const closer = url && ((c === ')' && !s.includes('(')) || (c === ']' && !s.includes('[')));
      if (!closer && !(url ? '.,;:!?\'"' : '.').includes(c || ' ')) break;
      s = s.slice(0, -1);
    }
    if (!url) {
      // 日本語名を含むパス(「資料/notes/10_概要.md」)は ASCII の所で切れて別のパスに見える。
      // 日本語の文字にじかに続く「/…」と、日本語の文字がじかに続く拡張子なしのものは、その切れ端。
      // ponytail: 文にじかに続く絶対パス(「結果は/tmp/a.md」)と、文がじかに続く拡張子なしのパス
      // (「~/backup/にあります」)も切れ端と見分けられず拾わない。
      // 困るなら日本語名のパスそのものを拾えるようにする(文字種を広げ、文との境目の決め方を足す)。
      const jp = c => /[\p{L}\p{N}]/u.test(c || '');
      if (s[0] === '/' && jp(text[m.index - 1])) continue;
      if (jp(text[m.index + s.length]) && !/\.[A-Za-z]\w*$/.test(s)) continue;
      if (!isPathLike(s)) continue;
    }
    links.push({ start: m.index, end: m.index + s.length, kind: url ? 'url' : 'path', text: s });
  }
  return links;
}

function isPathLike(s) {
  if (s.includes('//') || s.includes('...')) return false; // 「/.../overview」は省略の表記
  return /^~\/./.test(s) ||            // ~/x
    /^\.\.?\/./.test(s) ||             // ./x ../x
    /^\/[^/]+\/./.test(s) ||           // /a/b (「/clear」のような1語は除く)
    // 相対パスは英字で始まる拡張子つきだけ (and/or・2026/12/26・v1.2/v1.3 を除く)
    /^[\w@.][^/]*\/.*\.[A-Za-z]\w*$/.test(s);
}

// タップした位置のリンクを返す。rows は端末の行(上から順。render/xterm-view.js の termRowsAt が作る)、
// at はタップした行、index はその行の中の文字位置(1文字ぶん左右に甘くする)。
//  - URL は折り返しをまたいでつなぐ: 右端まで埋まった行(full)の次の行と、xterm.js が折り返した行
//    (wrapped)は前の行の続きとみなす。herdr は pane 幅で切った行を改行つきで返すので、wrapped
//    だけでは分からない。
//    ponytail: アプリが字下げして折り返した続き(Claude Code の箇条書き等)はつながらず、1行目までの
//    URL を開く。困るなら「次の行の字下げを飛ばして URL の文字が続くならつなぐ」を cont に足す。
//  - パスはつながない: 右プロンプトで右端が埋まった行の、次の行頭のパスを巻き込んでしまうため。
function linkAt(rows, at, index, canHost) {
  const cont = i => i > 0 && i < rows.length && (rows[i].wrapped || rows[i - 1].full);
  let top = at, bottom = at;
  while (cont(top)) top--;
  while (cont(bottom + 1)) bottom++;
  const join = (from, to) => rows.slice(from, to).map(r => r.text).join('');
  const before = join(top, at);
  const pick = (text, i, kind) => findLinks(text).find(l => l.kind === kind && i >= l.start - 1 && i <= l.end);
  return pick(before + join(at, bottom + 1), before.length + index, 'url') ||
    (canHost && pick(rows[at].text, index, 'path')) || null;
}

// パスをホストするコマンド(確認モーダルの初期値。その場で書き換えられる)。
// 端末の文字は信用できない入力なので、必ず単一引用符で包んでからシェルに渡す。
// ~/ だけは引用符の外に残し、シェルにホームへ展開させる。
const HOST_COMMAND = 'serve';
function hostCommand(path) {
  const q = s => `'${s.replace(/'/g, "'\\''")}'`;
  return `${HOST_COMMAND} ${path.startsWith('~/') ? '~/' + q(path.slice(2)) : q(path)}`;
}
