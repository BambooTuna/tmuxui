'use strict';

// ===== Session Management =====
// セッション名(プレフィックスなし、表示用)からAPI呼び出し用の"backend:name"識別子を組み立てる
function sessionFullId(name) {
  const session = findSession(name);
  return session ? `${session.backend}:${name}` : name;
}

async function createSession() {
  const result = await showModal({
    message: 'セッション名',
    input: true,
    input2: true,
    input2Placeholder: 'ディレクトリ (任意)',
    okLabel: '作成',
  });
  if (!result || !result.value) return;
  await apiFetch('/api/sessions', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name: result.value, dir: result.value2 || undefined }),
  });
  loadSessions();
}

async function deleteSession(name) {
  const ok = await showModal({ message: `"${name}" を終了しますか？`, okLabel: '終了', okDanger: true });
  if (!ok) return;
  await apiFetch(`/api/sessions/${encodeURIComponent(sessionFullId(name))}`, { method: 'DELETE' });
  loadSessions();
}

async function renameSession(oldName) {
  const newName = await showModal({ message: '新しい名前', input: true, inputValue: oldName, okLabel: '変更' });
  if (!newName || newName === oldName) return;
  await apiFetch(`/api/sessions/${encodeURIComponent(sessionFullId(oldName))}/rename`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name: newName }),
  });
  loadSessions();
}

// ===== Window Management =====
// sessionNameを省くと詳細画面で開いているセッションに足す(一覧のメニューからは対象を渡す)。
async function createWindow(sessionName = state.currentSession) {
  const name = await showModal({ message: 'タブ名（任意）', input: true, okLabel: '作成' });
  if (name === null) return;
  await apiFetch(`/api/sessions/${encodeURIComponent(sessionFullId(sessionName))}/windows`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name: typeof name === 'string' ? name : '' }),
  });
  loadSessions();
}

// herdrセッション配下にworktreeを新規作成する(新しいworkspaceとして生える)。
// 作成後は2秒周期のトポロジーポーリングで自然に一覧へ反映されるが、体感を早めるため
// 一度loadSessions()も呼んでおく。
async function createWorktree(sessionName) {
  const result = await showModal({ message: '追加する worktree のブランチ名', input: true, okLabel: '作成' });
  if (result === null) return;
  const branch = typeof result === 'string' ? result.trim() : '';
  if (!branch) {
    alert('ブランチ名を入力してください');
    return;
  }
  try {
    await apiFetch(`/api/sessions/${encodeURIComponent(sessionFullId(sessionName))}/worktrees`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ branch }),
    });
    loadSessions();
  } catch (e) {
    alert(`worktreeの作成に失敗しました: ${e.message}`);
  }
}

async function deleteWindow(sessionName, windowIndex) {
  const ok = await showModal({ message: 'このタブを閉じますか？', okLabel: '閉じる', okDanger: true });
  if (!ok) return;
  await apiFetch(`/api/sessions/${encodeURIComponent(sessionFullId(sessionName))}/windows/${windowIndex}`, { method: 'DELETE' });
  await loadSessions();
  const session = findSession(sessionName);
  if (!session || session.windows.length === 0) {
    showSessionList();
  } else if (state.currentSession === sessionName && state.currentWindow === windowIndex) {
    showWindowDetail(sessionName, session.windows[0].index);
  }
}

async function renameWindow(sessionName, windowIndex) {
  const win = findWindow(sessionName, windowIndex);
  const newName = await showModal({ message: '新しいタブ名', input: true, inputValue: win?.name || '', okLabel: '変更' });
  if (!newName) return;
  await apiFetch(`/api/sessions/${encodeURIComponent(sessionFullId(sessionName))}/windows/${windowIndex}/rename`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name: newName }),
  });
  loadSessions();
}

// ===== Pane Management =====
async function closePane(target) {
  const ok = await showModal({ message: 'このペインを閉じますか？', okLabel: '閉じる', okDanger: true });
  if (!ok) return;
  await apiFetch(`/api/panes/${encodeURIComponent(target)}`, { method: 'DELETE' });
  await loadSessions();
  const win = findWindow(state.currentSession, state.currentWindow);
  if (!win || win.panes.length === 0) {
    showSessionList();
  } else if (state.currentPane === target) {
    showWindowDetail(state.currentSession, state.currentWindow);
  } else {
    renderPaneTabs();
  }
}

async function addPane() {
  if (!state.currentPane) return;
  await apiFetch(`/api/panes/${encodeURIComponent(state.currentPane)}/split`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ horizontal: false }),
  });
  await loadSessions();
  if (state.currentSession && state.currentWindow !== null) {
    showWindowDetail(state.currentSession, state.currentWindow);
  }
}

// ===== Card Menu =====
let cardMenuTarget = null;

const cardMenuOverlay = createOverlay('card-menu-overlay', {
  onHide: () => { cardMenuTarget = null; },
});

function openCardMenu(sessionName) {
  cardMenuTarget = sessionName;
  const pinBtn = $('card-menu-pin');
  if (pinBtn) pinBtn.textContent = isPinned(sessionName) ? 'ピン解除' : 'ピン留め';
  // 「タブ追加」「worktree を追加」はherdrセッション限定(tmuxセッションには無い概念のため)。
  // herdrはworktreeをまだ持たないリポジトリのworkspaceにはrepo情報を付けないので、
  // repo_keyの有無では出し分けない(最初の1本を作れなくなる)。
  const isHerdr = findSession(sessionName)?.backend === 'herdr';
  const addTabBtn = $('card-menu-add-tab');
  if (addTabBtn) addTabBtn.hidden = !isHerdr;
  const addWorktreeBtn = $('card-menu-add-worktree');
  if (addWorktreeBtn) addWorktreeBtn.hidden = !isHerdr;
  cardMenuOverlay.show();
}

function closeCardMenu() {
  cardMenuOverlay.hide();
}

// ===== Window Menu =====
let windowMenuTarget = null;

const windowMenuOverlay = createOverlay('window-menu-overlay', {
  onHide: () => { windowMenuTarget = null; },
});

function openWindowMenu(sessionName, windowIndex) {
  windowMenuTarget = { session: sessionName, index: windowIndex };
  windowMenuOverlay.show();
}

function closeWindowMenu() {
  windowMenuOverlay.hide();
}

// ===== Data Loading =====
async function loadSessions() {
  try {
    const data = await apiFetch('/api/sessions');
    state.sessions = data.sessions || [];
  } catch (e) {
    console.warn('セッション一覧の取得に失敗しました', e);
  }
  autoSelectTopTab();
  renderSessionList();
  if (state.currentSession) renderPaneTabs();
}

// 現在選択中のバックエンドタブに該当セッションが1件もなく、もう片方に1件以上ある場合は
// 自動的にそちらへ寄せる(空のタブを見せ続けない)。localStorageには保存しない(一時的な救済のみ)。
function autoSelectTopTab() {
  const herdrCount = state.sessions.filter(s => s.backend === 'herdr').length;
  const tmuxCount = state.sessions.length - herdrCount;
  if (state.currentTopTab === 'herdr' && herdrCount === 0 && tmuxCount > 0) {
    state.currentTopTab = 'tmux';
  } else if (state.currentTopTab === 'tmux' && tmuxCount === 0 && herdrCount > 0) {
    state.currentTopTab = 'herdr';
  }
}

// ===== 画面の保存と復元 =====
// スマホのPWAは裏に回るとページごと破棄されやすく、開き直すたびに一覧の先頭からやり直しに
// なっていた。見ていたタブ・一覧のスクロール位置・畳んだグループを端末側(localStorage)に残す。
const VIEW_KEY = 'tmuxui.view';
const LIST_SCROLL_KEY = 'tmuxui.listScroll';
const COLLAPSED_KEY = 'tmuxui.collapsedSpaces';

const collapsedSpaces = new Set(lsGet(COLLAPSED_KEY, []));

// 起動時に戻したい画面。復元できたか、ユーザーが自分で操作を始めた時点でnullにする。
let pendingRestore = lsGet(VIEW_KEY, null);
let restoreArmed = false;
function saveView() {
  const win = findWindow(state.currentSession, state.currentWindow);
  if (!win) return;
  // windowのindexは並べ替えで変わりうるためidで覚える
  lsSet(VIEW_KEY, { session: state.currentSession, win: win.id, pane: state.currentPane });
}

// 初回のセッション取得とフォント読み込みが済んでから呼ぶ(bootstrap.js)。
function armRestoreView() {
  restoreArmed = true;
  tryRestoreView();
  $('view-sessions').classList.remove('is-restoring');
}

// workspaceごと見つからないときは保存を消さずに待つ: 起動直後やサーバ更新直後はherdr分の一覧が
// 一瞬欠けて届くことがあるので、次のpane_listでもう一度試す。workspaceはあるがタブだけ
// 閉じられていた場合は、一覧に戻さずそのworkspaceの代表タブを開く。
function tryRestoreView() {
  if (!restoreArmed || !pendingRestore) return;
  const r = pendingRestore;
  const session = findSession(r.session);
  const win = session && (session.windows.find(w => w.id === r.win) || headlineWindow(session));
  if (!win) return;
  pendingRestore = null;
  showWindowDetail(r.session, win.index, r.pane);
}

// ユーザーが一覧を触り始めたら復元をやめる。保存も消して、閉じられたworkspaceを
// 次回以降の起動でも待ち続けないようにする。
function cancelRestore() {
  if (!pendingRestore) return;
  pendingRestore = null;
  lsSet(VIEW_KEY, null);
}

// ===== Views =====
function showSessionList() {
  if (state.currentPane) {
    wsSend({ type: 'unsubscribe', target: state.currentPane });
  }
  state.currentSession = null;
  state.currentPane = null;
  state.currentWindow = null;
  pendingRestore = null;
  lsSet(VIEW_KEY, null);

  $('view-detail').classList.remove('active');
  $('view-sessions').classList.add('active');
  // 非表示の間にスクロール位置が失われるので、取得を待たずに元の位置へ戻しておく
  restoreListScroll();
  loadSessions();
}

// paneTargetを省くとそのwindowの先頭ペインを開く(復元時だけ指定する)。
function showWindowDetail(sessionName, windowIndex, paneTarget) {
  if (state.currentPane) {
    wsSend({ type: 'unsubscribe', target: state.currentPane });
    state.currentPane = null;
  }
  state.currentSession = sessionName;
  state.currentWindow = windowIndex;

  syncFilerOnSessionSwitch();
  $('view-sessions').classList.remove('active');
  $('view-detail').classList.add('active');
  $('cmd-input').value = '';

  openCurrentWindow(paneTarget);
}

function openCurrentWindow(paneTarget) {
  renderPaneTabs();
  revealActiveTab();
  const win = findWindow(state.currentSession, state.currentWindow);
  const pane = win?.panes.find(p => p.target === paneTarget) || win?.panes[0];
  if (pane) {
    switchPane(pane.target);
    return;
  }
  // ペインの無いタブ: 前のタブのペインを購読したままにしない
  if (state.currentPane) wsSend({ type: 'unsubscribe', target: state.currentPane });
  state.currentPane = null;
  termReset();
  saveView();
}

// ヘッダーにはworkspace名と、worktreeならその親リポジトリ名を出す。
function updateBreadcrumb() {
  const session = findSession(state.currentSession);
  const name = session ? sessionDisplayName(session) : (state.currentSession || '');
  $('breadcrumb-session').textContent = name;
  const repo = session?.repo_name && session.repo_name !== name ? session.repo_name : '';
  $('breadcrumb-repo').textContent = repo;
  $('breadcrumb-repo').hidden = !repo;
}

function switchPane(target) {
  if (state.currentPane === target) return;

  if (state.currentPane) {
    wsSend({ type: 'unsubscribe', target: state.currentPane });
  }

  state.currentPane = target;
  updateActiveTab();
  saveView();

  termReset();

  const size = getSubscribeSize();
  wsSend(subscribePayload(target, size));
}

function switchWindow(windowIndex) {
  if (state.currentWindow === windowIndex) return;
  state.currentWindow = windowIndex;
  openCurrentWindow();
}

const windowSheetOverlay = createOverlay('window-sheet-overlay');

function openWindowSheet() {
  const session = findSession(state.currentSession);
  if (!session) return;

  $('window-sheet-header').textContent = sessionDisplayName(session) + ' のタブ';
  const el = $('window-sheet-list');
  el.innerHTML = '';

  for (const win of session.windows) {
    const row = document.createElement('div');
    row.style.cssText = 'display:flex;align-items:center;gap:6px;margin-bottom:6px';

    const btn = document.createElement('button');
    btn.className = 'window-sheet-item';
    btn.style.flex = '1';
    btn.style.margin = '0';
    if (win.index === state.currentWindow) btn.classList.add('active');
    btn.innerHTML = `${agentDotHtml(windowStatus(win))}${esc(tabTitle(win))}`;
    btn.addEventListener('click', () => {
      closeWindowSheet();
      switchWindow(win.index);
    });

    const menuBtn = document.createElement('button');
    menuBtn.className = 'btn-card-menu';
    menuBtn.textContent = '⋯';
    menuBtn.addEventListener('click', e => {
      e.stopPropagation();
      closeWindowSheet();
      openWindowMenu(session.name, win.index);
    });

    row.appendChild(btn);
    row.appendChild(menuBtn);
    el.appendChild(row);
  }

  const addBtn = document.createElement('button');
  addBtn.className = 'window-sheet-item window-sheet-add';
  addBtn.textContent = '＋ タブを追加';
  addBtn.addEventListener('click', () => {
    closeWindowSheet();
    createWindow();
  });
  el.appendChild(addBtn);

  windowSheetOverlay.show();
}

function closeWindowSheet() {
  windowSheetOverlay.hide();
}

// ===== Rendering =====
// タブ帯/シート用の省スペースなドット表示。
function agentDotHtml(status) {
  if (!AGENT_STATUS_LABELS[status]) return '';
  return `<span class="agent-dot agent-dot--${status}" title="${esc(AGENT_STATUS_LABELS[status])}"></span>`;
}

function isPinned(name) {
  return state.pinnedSessions.includes(name);
}

// ピン留め(ピン順) > それ以外はサーバーの並び(herdrはworkspace番号順)。
// agent statusで並べると状態変化のたびに行が入れ替わるため、状態は表示に留める。
function sortedSessions(sessions) {
  const list = sessions || state.sessions;
  const pinOrder = new Map();
  state.pinnedSessions.forEach((n, i) => pinOrder.set(n, i));
  const pinned = [];
  const others = [];
  for (const s of list) {
    if (pinOrder.has(s.name)) pinned.push(s);
    else others.push(s);
  }
  pinned.sort((a, b) => pinOrder.get(a.name) - pinOrder.get(b.name));
  return [...pinned, ...others];
}

function emptyState(el, text) {
  const p = document.createElement('p');
  p.className = 'empty-state';
  p.textContent = text;
  el.appendChild(p);
}

// タブ(またはworkspace)1つを1セルにした状態の並び。行を開かなくても
// 「何本あって、どれが動いていて、どれが止まっているか」が分かる。
const RAIL_MAX = 12;

function railHtml(statuses) {
  const cells = statuses.slice(0, RAIL_MAX)
    .map(st => `<i class="cell${st ? ` cell--${st}` : ''}"></i>`).join('');
  const more = statuses.length > RAIL_MAX ? `<span class="rail-more">+${statuses.length - RAIL_MAX}</span>` : '';
  const summary = [`${statuses.length}件`];
  for (const st of FILTER_STATUSES) {
    const n = statuses.filter(x => x === st).length;
    if (n) summary.push(`${AGENT_STATUS_LABELS[st]} ${n}`);
  }
  return `<span class="rail" role="img" aria-label="${esc(summary.join('、'))}">${cells}${more}</span>`;
}

const PIN_ICON =
  '<svg class="ws-pin" viewBox="0 0 16 16" role="img" aria-label="ピン留め">' +
  '<path d="M9.8 1.3 14.7 6.2 13.4 6.6 11.3 8.7 11.4 12 10.3 13.1 7.4 10.2 3 14.6 1.4 14.6 1.4 13 5.8 8.6 2.9 5.7 4 4.6 7.3 4.7 9.4 2.6Z"/></svg>';

// ===== Top Tabs (herdr / tmux / terminal) =====
function setTopTab(tab) {
  if (tab !== 'herdr' && tab !== 'tmux' && tab !== 'terminal') return;
  if (state.currentTopTab === tab) return;
  state.currentTopTab = tab;
  state.statusFilter = '';
  listScrollTop = 0;
  try { localStorage.setItem('tmuxui.topTab', tab); } catch {}
  renderSessionList();
}

function renderTopTabs() {
  const wrap = $('top-tabs');
  if (!wrap) return;
  wrap.dataset.active = state.currentTopTab;
  for (const btn of wrap.querySelectorAll('.top-tab-btn')) {
    btn.classList.toggle('active', btn.dataset.tab === state.currentTopTab);
  }
}

// 一覧のスクロール位置。scrollイベントで追従させ、描き直すたびにここへ戻す
// (描き直しは中身を一度空にするので、戻さないと先頭に飛ぶ)。
let listScrollTop = lsGet(LIST_SCROLL_KEY, 0);

function restoreListScroll() {
  if ($('view-sessions').classList.contains('active')) $('session-list').scrollTop = listScrollTop;
}

function renderSessionList() {
  renderTopTabs();
  const el = $('session-list');
  const isTerminal = state.currentTopTab === 'terminal';
  el.hidden = isTerminal;
  const echo = $('terminal-echo');
  if (echo) echo.hidden = !isTerminal;
  if (isTerminal) {
    if (typeof webtermOnTabChange === 'function') webtermOnTabChange();
    return;
  }
  el.innerHTML = '';

  if (!state.sessions.length) {
    emptyState(el, 'セッションがありません');
    return;
  }

  const isHerdr = state.currentTopTab === 'herdr';
  const list = state.sessions.filter(s => isHerdr === (s.backend === 'herdr'));
  if (!list.length) {
    emptyState(el, isHerdr ? 'herdr の workspace がありません' : 'tmux セッションがありません');
    return;
  }

  const ordered = sortedSessions(list);
  const tabs = ordered.flatMap(session =>
    (session.windows || []).map(win => ({ session, win, status: windowStatus(win) })));
  const counts = {};
  for (const t of tabs) counts[t.status] = (counts[t.status] || 0) + 1;
  // 絞り込み中の状態が0件になったら(対応し終えた等)全件表示に戻す
  if (state.statusFilter && !counts[state.statusFilter]) state.statusFilter = '';

  const filterBar = createStatusFilter(counts);
  if (filterBar) el.appendChild(filterBar);

  if (state.statusFilter) {
    for (const t of tabs) {
      if (t.status === state.statusFilter) el.appendChild(createTabRow(t.session, t.win));
    }
  } else {
    for (const entry of groupSessions(ordered)) {
      el.appendChild(entry.members ? createSpace(entry) : createWorkspaceRow(entry.session));
    }
  }
  restoreListScroll();
}

// ===== 状態での絞り込み =====
// 「返事待ちはどれか」「終わったのはどれか」を1タップで該当タブの一覧にする。
// 該当が1件も無い状態のボタンは出さない(tmuxのように状態が無い一覧では帯ごと出ない)。
function createStatusFilter(counts) {
  const shown = FILTER_STATUSES.filter(st => counts[st]);
  if (!shown.length) return null;
  const bar = document.createElement('div');
  bar.className = 'status-filter';
  for (const st of shown) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = `status-chip status-chip--${st}`;
    btn.setAttribute('aria-pressed', String(state.statusFilter === st));
    btn.innerHTML = `<i class="cell cell--${st}"></i>${esc(AGENT_STATUS_LABELS[st])}<b>${counts[st]}</b>`;
    btn.addEventListener('click', () => {
      state.statusFilter = state.statusFilter === st ? '' : st;
      listScrollTop = 0;
      renderSessionList();
    });
    bar.appendChild(btn);
  }
  return bar;
}

// ===== リポジトリのグループ(本体 + worktree) =====
function createSpace(group) {
  const collapsed = collapsedSpaces.has(group.key);
  const section = document.createElement('section');
  section.className = 'space';

  const head = document.createElement('div');
  head.className = 'space-head';

  const toggle = document.createElement('button');
  toggle.type = 'button';
  toggle.className = 'space-toggle';
  toggle.setAttribute('aria-expanded', String(!collapsed));
  toggle.innerHTML =
    `<span class="space-caret" aria-hidden="true"></span>` +
    `<span class="space-name">${esc(group.name)}</span>` +
    `<span class="space-count">${group.members.length}</span>` +
    // 畳んでいる間も中の様子が分かるよう、workspace1つを1セルにして見出しに出す
    (collapsed ? railHtml(group.members.map(sessionStatus)) : '');
  toggle.addEventListener('click', () => {
    if (collapsed) collapsedSpaces.delete(group.key);
    else collapsedSpaces.add(group.key);
    lsSet(COLLAPSED_KEY, [...collapsedSpaces]);
    renderSessionList();
  });
  head.appendChild(toggle);

  const add = document.createElement('button');
  add.type = 'button';
  add.className = 'space-add';
  add.setAttribute('aria-label', `${group.name} に worktree を追加`);
  add.textContent = '＋';
  add.addEventListener('click', () => createWorktree(group.members[0].name));
  head.appendChild(add);
  section.appendChild(head);

  if (!collapsed) {
    const body = document.createElement('div');
    body.className = 'space-body';
    for (const member of group.members) body.appendChild(createWorkspaceRow(member));
    section.appendChild(body);
  }
  return section;
}

// ===== workspace(herdr) / セッション(tmux) の行 =====
function createWorkspaceRow(session) {
  const head = headlineWindow(session);
  const status = head ? windowStatus(head) : '';
  const statuses = (session.windows || []).map(windowStatus);
  const name = sessionDisplayName(session);

  const row = document.createElement('div');
  row.className = 'ws-row' + (statuses.includes('blocked') ? ' ws-row--blocked' : '');

  const title = head ? namedTabTitle(head) : '';
  const sub =
    (FILTER_STATUSES.includes(status)
      ? `<span class="ws-state ws-state--${status}">${esc(AGENT_STATUS_LABELS[status])}</span>` : '') +
    (title && title !== name ? `<span class="ws-sub-text">${esc(title)}</span>` : '');
  // 状態がひとつも付いていない(tmuxや素のシェルだけの)行はセルを並べても情報が無いので本数だけ出す
  const meter = statuses.some(Boolean)
    ? railHtml(statuses)
    : `<span class="ws-count">${statuses.length} タブ</span>`;

  const open = document.createElement('button');
  open.type = 'button';
  open.className = 'ws-open';
  open.innerHTML =
    `<span class="ws-name"><span class="ws-name-text">${esc(name)}</span>${isPinned(session.name) ? PIN_ICON : ''}</span>` +
    (sub ? `<span class="ws-sub">${sub}</span>` : '') +
    meter;
  open.addEventListener('click', () => {
    if (head) showWindowDetail(session.name, head.index);
  });
  row.appendChild(open);

  const menu = document.createElement('button');
  menu.type = 'button';
  menu.className = 'btn-card-menu';
  menu.setAttribute('aria-label', `${name} のメニュー`);
  menu.textContent = '⋯';
  menu.addEventListener('click', () => openCardMenu(session.name));
  row.appendChild(menu);

  return row;
}

// ===== 絞り込み中のタブの行 =====
function createTabRow(session, win) {
  const name = sessionDisplayName(session);
  const where = session.repo_name && session.repo_name !== name ? `${name} · ${session.repo_name}` : name;

  const row = document.createElement('div');
  row.className = 'ws-row' + (windowStatus(win) === 'blocked' ? ' ws-row--blocked' : '');

  const open = document.createElement('button');
  open.type = 'button';
  open.className = 'ws-open';
  open.innerHTML =
    `<span class="ws-name"><span class="ws-name-text">${esc(tabTitle(win))}</span></span>` +
    `<span class="ws-sub"><span class="ws-sub-text">${esc(where)}</span></span>`;
  open.addEventListener('click', () => showWindowDetail(session.name, win.index));
  row.appendChild(open);
  return row;
}

function togglePinSession(name) {
  if (!name) return;
  if (isPinned(name)) {
    state.pinnedSessions = state.pinnedSessions.filter(n => n !== name);
  } else {
    state.pinnedSessions = [...state.pinnedSessions, name];
  }
  renderSessionList();
  savePreferences({ pinnedSessions: state.pinnedSessions });
}

// 詳細画面の上部。1段目はworkspace内のタブ(window)の切替、2段目はペインが複数あるときだけ出す。
// (以前は1段目がペインの切替で、ほとんどのタブはペイン1つなので実質何も切り替えられなかった)
function renderPaneTabs() {
  updateBreadcrumb();
  const session = findSession(state.currentSession);

  const winEl = $('win-tabs');
  const scrollLeft = winEl.scrollLeft;
  winEl.innerHTML = '';
  for (const win of session?.windows || []) {
    const btn = document.createElement('button');
    btn.className = 'pane-tab';
    if (win.index === state.currentWindow) btn.classList.add('active');
    btn.innerHTML = `${agentDotHtml(windowStatus(win))}<span class="pane-tab-label">${esc(tabTitle(win))}</span>`;
    btn.dataset.index = win.index;
    btn.addEventListener('click', () => switchWindow(win.index));
    winEl.appendChild(btn);
  }
  if (session) {
    const add = document.createElement('button');
    add.className = 'pane-tab pane-tab-add';
    add.setAttribute('aria-label', 'タブを追加');
    add.textContent = '＋';
    add.addEventListener('click', () => createWindow());
    winEl.appendChild(add);
  }
  winEl.scrollLeft = scrollLeft;

  const paneEl = $('pane-tabs');
  paneEl.innerHTML = '';
  const panes = findWindow(state.currentSession, state.currentWindow)?.panes || [];
  paneEl.hidden = panes.length < 2;
  const labels = paneLabels(panes);
  panes.forEach((pane, i) => {
    const btn = document.createElement('button');
    btn.className = 'pane-tab';
    if (pane.target === state.currentPane) btn.classList.add('active');
    btn.innerHTML = `${agentDotHtml(pane.agent_status)}<span class="pane-tab-label">${esc(labels[i])}</span>`;
    btn.dataset.target = pane.target;
    btn.addEventListener('click', () => switchPane(pane.target));
    paneEl.appendChild(btn);
  });
  renderDrawerPanes();
}

// 開いたタブが帯の外にあるとき見える位置まで送る。状態更新による描き直しでは呼ばない
// (帯を横スクロールして探している最中に引き戻さないため)。
function revealActiveTab() {
  const active = $('win-tabs').querySelector('.pane-tab.active');
  if (active) active.scrollIntoView({ block: 'nearest', inline: 'center' });
}

function renderDrawerPanes() {
  const el = $('drawer-pane-list');
  el.innerHTML = '';

  const win = findWindow(state.currentSession, state.currentWindow);
  if (!win) return;

  const labels = paneLabels(win.panes);
  win.panes.forEach((pane, i) => {
    const row = document.createElement('div');
    row.className = 'drawer-item-row';

    const btn = document.createElement('button');
    btn.className = 'drawer-item';
    if (pane.target === state.currentPane) btn.classList.add('active');
    btn.innerHTML = `${agentDotHtml(pane.agent_status)}${esc(labels[i])}` +
      (pane.path ? `<span class="drawer-item-path" data-path="${esc(pane.path)}">${esc(pane.path)}</span>` : '');
    btn.dataset.target = pane.target;
    btn.addEventListener('click', () => {
      switchPane(pane.target);
      closeDrawer();
    });
    const pathEl = btn.querySelector('.drawer-item-path');
    if (pathEl) {
      pathEl.addEventListener('click', e => {
        e.stopPropagation();
        navigator.clipboard.writeText(pathEl.dataset.path).then(() => {
          const orig = pathEl.textContent;
          pathEl.textContent = 'コピー済';
          setTimeout(() => { pathEl.textContent = orig; }, 1000);
        }).catch(e => console.warn('パスのコピーに失敗しました', e));
      });
    }
    row.appendChild(btn);

    const closeBtn = document.createElement('button');
    closeBtn.className = 'drawer-item-close';
    closeBtn.textContent = '×';
    closeBtn.ariaLabel = 'ペインを閉じる';
    closeBtn.addEventListener('click', e => {
      e.stopPropagation();
      closeDrawer();
      closePane(pane.target);
    });
    row.appendChild(closeBtn);

    el.appendChild(row);
  });

  const addBtn = document.createElement('button');
  addBtn.className = 'drawer-item drawer-item-add';
  addBtn.textContent = '＋ ペイン追加';
  addBtn.addEventListener('click', () => {
    closeDrawer();
    addPane();
  });
  el.appendChild(addBtn);
}

const paneDrawer = createDrawer('drawer-overlay', 'drawer');

function openDrawer() {
  paneDrawer.show();
}

function closeDrawer() {
  paneDrawer.hide();
}

function updateActiveTab() {
  for (const tab of $('win-tabs').querySelectorAll('.pane-tab[data-index]')) {
    tab.classList.toggle('active', Number(tab.dataset.index) === state.currentWindow);
  }
  const tabs = $('pane-tabs').querySelectorAll('.pane-tab');
  for (const tab of tabs) {
    tab.classList.toggle('active', tab.dataset.target === state.currentPane);
  }
  const items = $('drawer-pane-list').querySelectorAll('.drawer-item');
  for (const item of items) {
    item.classList.toggle('active', item.dataset.target === state.currentPane);
  }
}

// ===== Refresh =====
function startRefreshing() {
  state.refreshing = true;
  $('btn-refresh').classList.add('spinning');
}

function stopRefreshing() {
  state.refreshing = false;
  $('btn-refresh').classList.remove('spinning');
}

// ===== Permission =====
function showPermissionBanner(msg) {
  state.pendingPermission = msg;
  $('permission-prompt-text').textContent = msg.prompt || '権限許可が必要です';
  $('permission-banner').hidden = false;
}

function hidePermissionBanner() {
  $('permission-banner').hidden = true;
  state.pendingPermission = null;
}

// ===== transport/ws.js からの通知 =====
bus.on('ws:pane_list', e => {
  if (e.detail.changed) {
    if ($('view-sessions').classList.contains('active')) renderSessionList();
    if (state.currentSession) renderPaneTabs();
  }
  tryRestoreView();
});

bus.on('ws:permission', e => showPermissionBanner(e.detail));

bus.on('render:pane-snapshot-applied', stopRefreshing);

// ===== 初期化 =====
function initSessions() {
  // Back
  $('btn-back').addEventListener('click', showSessionList);

  // Refresh
  $('btn-refresh').addEventListener('click', () => {
    if (!state.currentPane || state.refreshing) return;
    startRefreshing();
    // subscribeを再送するとバックエンド側がフルリシンク(snapshot再送)してくれる
    const size = getSubscribeSize();
    wsSend(subscribePayload(state.currentPane, size));
    setTimeout(stopRefreshing, 5000);
  });

  // New session
  $('btn-new-session').addEventListener('click', createSession);

  // Card menu actions
  $('card-menu-pin').addEventListener('click', () => {
    if (cardMenuTarget) togglePinSession(cardMenuTarget);
    closeCardMenu();
  });
  $('card-menu-rename').addEventListener('click', () => {
    if (cardMenuTarget) renameSession(cardMenuTarget);
    closeCardMenu();
  });
  $('card-menu-add-tab').addEventListener('click', () => {
    if (cardMenuTarget) createWindow(cardMenuTarget);
    closeCardMenu();
  });
  $('card-menu-add-worktree').addEventListener('click', () => {
    if (cardMenuTarget) createWorktree(cardMenuTarget);
    closeCardMenu();
  });
  $('card-menu-delete').addEventListener('click', () => {
    if (cardMenuTarget) deleteSession(cardMenuTarget);
    closeCardMenu();
  });
  $('card-menu-cancel').addEventListener('click', closeCardMenu);

  // Drawer
  $('btn-menu').addEventListener('click', openDrawer);

  // Permission dismiss
  $('btn-perm-dismiss').addEventListener('click', hidePermissionBanner);

  // Window sheet (タブの名前変更・追加・削除)
  $('detail-title').addEventListener('click', openWindowSheet);

  // 一覧のスクロール位置を覚える
  let scrollSaveTimer = null;
  $('session-list').addEventListener('scroll', () => {
    if (!$('view-sessions').classList.contains('active')) return;
    listScrollTop = $('session-list').scrollTop;
    clearTimeout(scrollSaveTimer);
    scrollSaveTimer = setTimeout(() => lsSet(LIST_SCROLL_KEY, listScrollTop), 200);
  }, { passive: true });

  // 復元待ちの間は一覧を見せない(一覧が一瞬出てから詳細に切り替わるちらつきを避ける)。
  // ユーザーが一覧を触り始めたら、後から届いたデータで勝手に画面を切り替えない。
  if (pendingRestore) $('view-sessions').classList.add('is-restoring');
  $('view-sessions').addEventListener('pointerdown', cancelRestore, true);

  // Window menu
  $('window-menu-cancel').addEventListener('click', closeWindowMenu);
  $('window-menu-rename').addEventListener('click', () => {
    if (windowMenuTarget) renameWindow(windowMenuTarget.session, windowMenuTarget.index);
    closeWindowMenu();
  });
  $('window-menu-add').addEventListener('click', () => {
    closeWindowMenu();
    createWindow();
  });
  $('window-menu-close').addEventListener('click', () => {
    if (windowMenuTarget) deleteWindow(windowMenuTarget.session, windowMenuTarget.index);
    closeWindowMenu();
  });

  // Top Tabs
  const wrap = $('top-tabs');
  if (wrap) {
    wrap.querySelectorAll('.top-tab-btn').forEach(btn => {
      btn.addEventListener('click', () => setTopTab(btn.dataset.tab));
    });
    renderTopTabs();
  }

  initWebterm();

  // Android hardware back
  window.addEventListener('popstate', () => {
    if ($('drawer').classList.contains('open')) {
      closeDrawer();
      history.pushState(null, '');
      return;
    }
    if ($('view-detail').classList.contains('active')) {
      showSessionList();
      history.pushState(null, '');
    }
  });
  history.pushState(null, '');
}
