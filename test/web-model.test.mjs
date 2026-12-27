// web/core/model.js (一覧の見せ方を決める判定) の確認。実行: node --test test/web-model.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

// model.jsはブラウザ用の素のスクリプト(グローバル関数)なので、vmで読み込んで関数を取り出す。
const src = readFileSync(new URL('../web/core/model.js', import.meta.url), 'utf8');
const m = vm.runInNewContext(
  `${src}\n({ windowStatus, sessionStatus, namedTabTitle, tabTitle, headlineWindow, groupSessions, paneLabel, sessionDisplayName, notifiedPaneTarget, findLinks, linkAt, hostCommand })`,
  { URL });

const win = (index, over = {}) => ({ index, id: `t${index}`, name: '', agent_status: 'idle', panes: [], ...over });
// vm内で作られた配列はこちらのArrayと別物(strictなdeepEqualが通らない)なので、名前だけこちら側の配列に写す
const names = list => Array.from(list, s => s?.name);
const ws = (name, over = {}) => ({ name, backend: 'herdr', display_name: name, windows: [win(1)], ...over });

test('同じリポジトリのworkspaceは1グループにまとまり、本体が先頭に来る', () => {
  const sessions = [
    ws('feat', { repo_key: '/r/a/.git', repo_name: 'a', linked_worktree: true }),
    ws('solo'),
    ws('a-main', { repo_key: '/r/a/.git', repo_name: 'a' }),
    ws('fix', { repo_key: '/r/a/.git', repo_name: 'a', linked_worktree: true }),
  ];
  const out = m.groupSessions(sessions);
  assert.equal(out.length, 2);
  // グループは最初のメンバー(feat)の位置に置かれる
  assert.equal(out[0].name, 'a');
  assert.deepEqual(names(out[0].members), ['a-main', 'feat', 'fix']);
  assert.equal(out[1].session.name, 'solo');
});

test('1件だけのリポジトリや同名の別リポジトリはグループにしない', () => {
  const out = m.groupSessions([
    ws('x', { repo_key: '/r/one/.git', repo_name: 'app' }),
    ws('y', { repo_key: '/r/two/.git', repo_name: 'app' }),
  ]);
  assert.deepEqual(names(out.map(e => e.session)), ['x', 'y']);
});

test('ペインが入力待ちならタブもworkspaceも要対応になる', () => {
  const w = win(1, { agent_status: 'working', panes: [{ agent_status: 'blocked' }] });
  assert.equal(m.windowStatus(w), 'blocked');
  assert.equal(m.sessionStatus(ws('s', { agent_status: 'working', windows: [win(1), w] })), 'blocked');
  // エージェントのいないタブは状態なし
  assert.equal(m.windowStatus(win(1, { agent_status: 'unknown' })), '');
});

test('代表タブは入力待ち > 最後に見ていたタブ > 先頭の順', () => {
  const blocked = win(3, { agent_status: 'blocked' });
  const active = win(2, { active: true });
  assert.equal(m.headlineWindow(ws('s', { windows: [win(1), active, blocked] })).index, 3);
  assert.equal(m.headlineWindow(ws('s', { windows: [win(1), active] })).index, 2);
  assert.equal(m.headlineWindow(ws('s', { windows: [win(1), win(2)] })).index, 1);
  assert.equal(m.headlineWindow(ws('s', { windows: [] })), undefined);
});

test('タブ名は付けた名前 > 端末タイトル > "Tab n"', () => {
  assert.equal(m.tabTitle(win(4, { name: 'server', panes: [{ title: 'x' }] })), 'server');
  // 連番だけの名前は未設定扱い
  assert.equal(m.tabTitle(win(4, { name: '4', panes: [{ title: '' }, { title: 'ログイン修正' }] })), 'ログイン修正');
  assert.equal(m.tabTitle(win(4)), 'Tab 4');
  assert.equal(m.namedTabTitle(win(4)), '');
});

test('ペイン名はエージェント名を優先し、空にはならない', () => {
  assert.equal(m.paneLabel({ agent: 'claude', title: '長い作業内容', cmd: 'claude' }), 'claude');
  assert.equal(m.paneLabel({ title: 'vim main.go', cmd: 'vim' }), 'vim main.go');
  assert.equal(m.paneLabel({ title: '', cmd: '' }), 'shell');
});

test('通知の行き先は、タップから1分以内のものだけ pane として取り出す', () => {
  const href = 'https://host.example/?pane=herdr%3Aw1A%3Ap16';
  const now = 1_000_000;
  assert.equal(m.notifiedPaneTarget(href, now - 5_000, now), 'herdr:w1A:p16');
  assert.equal(m.notifiedPaneTarget(href, now - 5 * 60_000, now), null); // 古いタップ
  assert.equal(m.notifiedPaneTarget('https://host.example/', now, now), null); // テスト通知 (行き先なし)
  assert.equal(m.notifiedPaneTarget(href, undefined, now), null); // 壊れた保存値
  assert.equal(m.notifiedPaneTarget('/?pane=x', now, now), null); // 絶対 URL でないもの
});

// vm内で作られたオブジェクトをこちら側の素のオブジェクトに写す
const links = text => Array.from(m.findLinks(text), l => `${l.kind}:${l.text}`);

test('端末の行から URL を取り出す: 日本語の文と文末の記号は含めない', () => {
  assert.deepEqual(links('DM にも送りました（メッセージ (https://chat.example/archives/D01/p179)）。監視は'),
    ['url:https://chat.example/archives/D01/p179']);
  assert.deepEqual(links('詳細はhttps://example.com/a/b.html?x=1#y。'), ['url:https://example.com/a/b.html?x=1#y']);
  assert.deepEqual(links('see https://en.wikipedia.org/wiki/Foo_(bar), and http://localhost:8000/.'),
    ['url:https://en.wikipedia.org/wiki/Foo_(bar)', 'url:http://localhost:8000/']);
  // 位置は元の行の中の文字位置 (全角も1文字)
  const [l] = m.findLinks('結果は https://a.example/x です');
  assert.equal('結果は https://a.example/x です'.slice(l.start, l.end), 'https://a.example/x');
});

test('端末の行からパスを取り出す: 行番号は落とし、パスでない / 区切りは拾わない', () => {
  assert.deepEqual(links('web/core/model.js:12 と ~/.cache/plan/demo.md にあります。'),
    ['path:web/core/model.js', 'path:~/.cache/plan/demo.md']);
  assert.deepEqual(links('/usr/sbin/tailscaled ./run.sh ../docs/ .github/workflows/release.yml.'),
    ['path:/usr/sbin/tailscaled', 'path:./run.sh', 'path:../docs/', 'path:.github/workflows/release.yml']);
  assert.deepEqual(links('/clear and/or 2026/12/26 v1.2/v1.3 feat/x origin/main N/A // comment ftp://h/a.txt'), []);
  // 日本語名を含むパスの切れ端は拾わない
  assert.deepEqual(links('~/work/資料/notes_v2/10_概要.md と /api/.../overview'), []);
  // 日本語の文にじかに続く ~/ と、記号に続く絶対パスは拾う。文字にじかに続く絶対パスは
  // 切れ端と見分けられないので拾わない(既知の上限)
  assert.deepEqual(links('結果は~/x/a.mdにあります（/tmp/b/c.md）'), ['path:~/x/a.md', 'path:/tmp/b/c.md']);
  assert.deepEqual(links('結果は/tmp/a/b.md'), []);
  // URL の内側をパスとして拾い直さない
  assert.deepEqual(links('https://example.com/docs/a.md'), ['url:https://example.com/docs/a.md']);
});

test('パスはシェルの記号を含まず、ホストするコマンドでは必ず引用符に包まれる', () => {
  // 端末の文字は信用できない: 記号はパスの区切りになり、コマンドに入らない
  for (const l of m.findLinks("$(rm -rf ~)/a.md `id`/b.md x;/tmp/c/d.md -rf/e.md 'q'/f.md a b/g.md")) {
    assert.match(l.text, /^[\w.+@~/][\w\-.+@~/]*$/);
  }
  assert.equal(m.hostCommand('docs/a.md'), "serve 'docs/a.md'");
  assert.equal(m.hostCommand('~/x/a.md'), "serve ~/'x/a.md'");
  assert.equal(m.hostCommand("a b'; rm -rf ~ $(id).md"), "serve 'a b'\\''; rm -rf ~ $(id).md'");
});

test('右端で折り返した URL は、どの行をタップしても全体を開く', () => {
  const full = 'https://example.com/aaabbb/c.html';
  // herdr は pane 幅で切った行を改行つきで返す(右端まで埋まっているだけで、折り返しの印は無い)
  const rows = [{ text: 'x https://example.com/aaa', full: true }, { text: 'bbb/c.html end' }, { text: 'next' }];
  assert.equal(m.linkAt(rows, 0, 5, false).text, full);
  assert.equal(m.linkAt(rows, 1, 2, false).text, full);
  assert.equal(m.linkAt(rows, 1, 12, false), null); // 「end」は URL の外
  assert.equal(m.linkAt(rows, 2, 1, false), null);
  // xterm.js 自身が折り返した行 (見積もった桁数が実際より狭いとき)
  const wrapped = [{ text: 'x https://example.com/aaa' }, { text: 'bbb/c.html end', wrapped: true }];
  assert.equal(m.linkAt(wrapped, 1, 2, false).text, full);
});

test('パスは行をまたいでつながず、ホストできないセッションでは拾わない', () => {
  // 右プロンプトで右端が埋まった入力行の次に、行頭からパスが出ている
  const rows = [{ text: '~/x » ls docs        user@HOST', full: true }, { text: 'docs/a.md' }];
  assert.equal(m.linkAt(rows, 1, 3, true).text, 'docs/a.md');
  assert.equal(m.linkAt(rows, 1, 3, false), null);
});

