// web/core/model.js (一覧の見せ方を決める判定) の確認。実行: node --test test/web-model.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

// model.jsはブラウザ用の素のスクリプト(グローバル関数)なので、vmで読み込んで関数を取り出す。
const src = readFileSync(new URL('../web/core/model.js', import.meta.url), 'utf8');
const m = vm.runInNewContext(
  `${src}\n({ windowStatus, sessionStatus, namedTabTitle, tabTitle, headlineWindow, groupSessions, paneLabel, sessionDisplayName, notifiedPaneTarget })`,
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
