"use strict";

// Agentum web interface: the project cards on the very top (the plain chat
// and the granted folders), the role cards below them (the chat goes to the
// main one, the golden card), and the confirmation dialog for run_command.
// Plain ES2020 — EventSource for the journal, fetch for the rest — so the
// project builds without Node or a bundler.

const tokenKey = "agentum.token";
const token = readToken();

const state = {
  main: "",            // the role of the main card: the chat target (orchestrator)
  roles: [],           // the role cards with their live state
  rolesReadOnly: false,// the specification owns the roles (project mode)
  collapsed: false,    // the dialogs panel is folded away
  dialogs: [],         // every dialog, oldest first; the open one carries the thread
  current: "",         // the identifier of the open dialog
  confirmations: [],   // pending run_command questions, oldest first
  questions: [],       // pending questions a role put to the user, oldest first
  drawerRole: "",      // the role whose work the side drawer shows, empty when shut
  drawerEvents: [],    // the journal events of that role, oldest first
  busy: false,
  taskID: "",
  abort: null,
};

const el = (id) => document.getElementById(id);

function node(tag, className, text) {
  const created = document.createElement(tag);
  if (className) created.className = className;
  if (text !== undefined && text !== null) created.textContent = String(text);
  return created;
}

// readToken takes the session token out of the URL fragment, keeps it for the
// rest of the tab, and removes it from the address bar. A fragment never
// reaches the server, so the token stays private to this page; the copy in
// sessionStorage is readable only from this origin.
function readToken() {
  let value = "";
  try {
    const match = /(?:^#|&)token=([^&]*)/.exec(window.location.hash || "");
    value = match ? decodeURIComponent(match[1]) : "";
    if (value) {
      window.sessionStorage.setItem(tokenKey, value);
      window.history.replaceState(null, "", window.location.pathname + window.location.search);
    } else {
      value = window.sessionStorage.getItem(tokenKey) || "";
    }
  } catch (_) {
    // A private window may refuse the storage; the fragment token still works
    // until the page is reloaded.
    if (!value) {
      const match = /(?:^#|&)token=([^&]*)/.exec(window.location.hash || "");
      value = match ? decodeURIComponent(match[1]) : "";
      if (value) window.history.replaceState(null, "", window.location.pathname + window.location.search);
    }
  }
  return value;
}

// api performs one JSON request carrying the session token.
async function api(path, options) {
  const init = { method: (options && options.method) || "GET", headers: {} };
  if (options && options.headers) Object.assign(init.headers, options.headers);
  init.headers["X-Agentum-Token"] = token;
  if (options && options.body !== undefined) {
    init.headers["Content-Type"] = "application/json";
    init.body = JSON.stringify(options.body);
  }
  let response;
  try {
    response = await fetch(path, init);
  } catch (_) {
    throw new Error("сервер недоступен");
  }
  const data = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(data.error?.message || data.error || "ошибка " + response.status);
  return data;
}

// contourName is the contour of the current run; contourRestarting locks the
// switch while the process replaces itself.
let contourName = "";
let contourRestarting = false;

// renderContour paints the segmented switch: the active segment marks the
// contour of the run, the thumb slides to it, and the dev segment warms up to
// amber. While the old process still answers during a restart, the switch
// stays locked; once the new one answers, the switch frees itself.
function renderContour(info) {
  const current = info.contour || "";
  if (contourRestarting && current === contourName) return;
  contourRestarting = false;
  contourName = current;
  const sw = el("contour-switch");
  sw.classList.remove("restarting");
  sw.classList.toggle("dev", contourName === "dev");
  el("contour-label").textContent = "";
  for (const button of sw.querySelectorAll(".contour-opt")) {
    const active = button.dataset.contour === contourName;
    button.classList.toggle("active", active);
    const other = active ? (contourName === "dev" ? "stable" : "dev") : button.dataset.contour;
    button.title = active
      ? "Текущий контур: " + contourName
      : "Перезапуск в контуре " + other + (other === "dev"
          ? ": программа пересобирается из текущего кода, если доступен тулчейн"
          : " текущим бинарником");
  }
}

// activeConfirm holds the resolver of the open confirmDialog, so its corner
// cross and the Escape key can cancel it the way the old button did.
let activeConfirm = null;

// confirmDialog asks the user in an in-page dialog and resolves to the
// answer. The native window has no system dialog panels (WKWebView without a
// UI delegate answers window.confirm with false and shows nothing), so the
// interface carries its own confirmation everywhere. It is dismissed by the
// corner cross or Escape, which route through modalDismiss to activeConfirm.
function confirmDialog(text, title) {
  return new Promise((resolve) => {
    el("confirm-title").textContent = title || "Подтверждение";
    el("confirm-text").textContent = text;
    const modal = el("confirm-modal");
    modal.classList.remove("hidden");
    const done = (answer) => {
      if (activeConfirm !== done) return;
      activeConfirm = null;
      modal.classList.add("hidden");
      el("confirm-yes").removeEventListener("click", onYes);
      resolve(answer);
      el("prompt").focus();
    };
    const onYes = () => done(true);
    activeConfirm = done;
    el("confirm-yes").addEventListener("click", onYes);
    el("confirm-yes").focus();
  });
}

// dismissModal runs the action that closes one dialog. The settings and the
// editor dialogs simply close; the command confirmation denies, the generic
// confirm cancels, and a role question is set aside. This is what the corner
// cross and the Escape key both call, so every dialog closes the same way.
function dismissModal(id) {
  switch (id) {
    case "modal": return answerConfirmation(false);
    case "question-modal": return hideQuestion();
    case "confirm-modal": if (activeConfirm) activeConfirm(false); return;
    case "role-modal": return backFromRoleEditor();
    case "role-picker-modal": return closeRolePicker();
    case "model-modal": return closeRoleModel();
    case "settings-modal": return closeSettings();
    case "project-modal": return closeProjectModal();
    case "repo-modal": return el("repo-modal").classList.add("hidden");
    case "provider-modal": return el("provider-modal").classList.add("hidden");
    case "provider-edit-modal": return closeProviderEdit();
  }
}

// hideQuestion sets the pending role question aside without answering it; the
// composer takes the focus back, the way closing any dialog does.
function hideQuestion() {
  el("question-modal").classList.add("hidden");
  el("prompt").focus();
}

// wireDialogDismiss makes every dialog closable in one way: the corner cross
// (a [data-dismiss] button) and the Escape key close the topmost open dialog.
function wireDialogDismiss() {
  document.addEventListener("click", (event) => {
    const target = event.target;
    if (!target || typeof target.closest !== "function") return;
    const cross = target.closest("[data-dismiss]");
    if (cross) dismissModal(cross.dataset.dismiss);
  });
  document.addEventListener("keydown", (event) => {
    if (event.key !== "Escape") return;
    const open = Array.from(document.querySelectorAll(".modal:not(.hidden)"));
    if (!open.length) return;
    // The last visible dialog in the document is the one on top.
    dismissModal(open[open.length - 1].id);
  });
}

// switchContour asks for the restart into the clicked segment and locks the
// switch until the page reconnects to the new process.
async function switchContour(next) {
  if (contourRestarting || !next || next === contourName) return;
  const note = next === "dev"
    ? "Перезапустить в контуре dev? Программа пересоберётся из текущего кода (если доступен тулчейн), страница переподключится."
    : "Перезапустить в контуре stable? Страница переподключится к новому процессу.";
  const ok = await confirmDialog(note, "Перезапуск контура");
  if (!ok) return;
  contourRestarting = true;
  const sw = el("contour-switch");
  sw.classList.add("restarting");
  el("contour-label").textContent = "перезапуск в " + next + "…";
  try {
    await api("/api/contour", { method: "POST", body: { contour: next } });
    el("contour-label").textContent = "страница переподключится…";
  } catch (err) {
    contourRestarting = false;
    sw.classList.remove("restarting");
    el("contour-label").textContent = "";
    el("conn").textContent = "журнал: " + err.message;
    renderContour({ contour: contourName });
  }
}

// chatTarget is the role the chat runs in. The main chat is always the
// orchestrator: the main role, or the first role when none is marked main.
// Subordinate roles are reached only through the orchestrator's tasks, never
// by typing into the chat directly.
function chatTarget() {
  if (state.main) return state.main;
  return state.roles.length ? state.roles[0].name : "";
}

// holdGesture wires a press-and-hold gesture to one element: pressing it down
// for holdMs calls onHold once, a plain tap leaves onTap to the caller. The
// click that follows a fired hold is swallowed, so one gesture does one thing.
function holdGesture(element, onHold) {
  const holdMs = 450;
  let timer = 0;
  let held = false;
  const clear = () => {
    if (timer) {
      clearTimeout(timer);
      timer = 0;
    }
  };
  element.addEventListener("pointerdown", () => {
    held = false;
    clear();
    timer = setTimeout(() => {
      timer = 0;
      held = true;
      onHold();
    }, holdMs);
  });
  for (const name of ["pointerup", "pointercancel", "pointerleave"]) {
    element.addEventListener(name, clear);
  }
  // A hold on touch also raises the platform menu; it is not wanted here.
  element.addEventListener("contextmenu", (event) => {
    if (held) event.preventDefault();
  });
  element.addEventListener("click", (event) => {
    if (!held) return;
    held = false;
    event.preventDefault();
    event.stopPropagation();
  }, true);
}

// renderRoleStrip draws the role cards on the top of the page: a tap opens the
// work of the role in the side drawer, a hold switches its provider and model.
// The main one is gold.
function renderRoleStrip(view) {
  state.roles = view.roles || [];
  state.rolesReadOnly = !!view.readOnly;
  const main = state.roles.find((role) => role.main);
  state.main = view.main || (main ? main.name : "");
  const target = chatTarget();
  const strip = el("roles");
  strip.textContent = "";
  for (const role of state.roles) {
    const active = role.name === target;
    const watching = state.drawerRole === role.name;
    const card = node("button", "role-card" + (role.main ? " main" : "") + (active ? " active" : "") + (watching ? " watching" : ""));
    card.dataset.role=role.name;
    card.type = "button";
    card.title = (role.readOnly ? "роль спецификации проекта; " : "") +
      "клик — работа роли, удержание — провайдер и модель";
    card.appendChild(node("span", "role-card-title", role.name + (role.main ? " ★" : "")));
    card.appendChild(node("span", "role-card-model muted", role.model || "модель не выбрана"));
    if (role.status) {
      const word = role.status === "online" ? "Online" : role.status === "steady" ? "Проверить" : "Offline";
      const st = node("span", "role-card-status " + role.status, word);
      if (role.statusNote) st.title = role.statusNote;
      card.appendChild(st);
    }
    card.appendChild(roleCounters(role, false));
    if (watching) el("drawer-counters").replaceChildren(roleCounters(role, true));
    card.addEventListener("click", () => {
      // Tapping the card of the role already watched shuts the drawer.
      if (state.drawerRole === role.name) closeRoleDrawer();
      else openRoleDrawer(role.name);
    });
    holdGesture(card, () => openRoleModel(role.name));
    if (state.rolesReadOnly) {
      // The specification owns the roles: no corner actions.
      strip.appendChild(card);
      continue;
    }
    // The corner actions float on the corners of the card, outside its
    // content, so a tap on them never opens the drawer or the model window
    // of the card itself: they are siblings of the card, not its children.
    card.classList.add("has-actions");
    const wrap = node("div", "role-card-wrap");
    wrap.appendChild(card);
    const star = node("button", "role-action star" + (role.main ? " on" : ""));
    star.type = "button";
    star.title = role.main ? "Главная роль: видит вопросы пользователя" : "Сделать главной ролью";
    star.textContent = "★";
    star.addEventListener("click", () => makeRoleMain(role.name));
    wrap.appendChild(star);
    const trash = node("button", "role-action trash");
    trash.type = "button";
    trash.title = "Убрать роль из чата (в библиотеке она останется)";
    trash.innerHTML = TRASH_SVG;
    trash.addEventListener("click", () => deleteRoleByName(role.name));
    wrap.appendChild(trash);
    // The effort button sits on the bottom left: it opens the menu of the
    // reasoning effort, and it stays lit while an effort is set.
    const effort = node("button", "role-action effort" + (role.reasoning ? " on" : ""));
    effort.type = "button";
    effort.title = role.reasoning === "none"
      ? role.localReasoning ? "Без рассуждений · изменить" : "Авто · отключение рассуждений доступно для локальных моделей"
      : role.reasoning
      ? "Усилие рассуждения: " + role.reasoning + " — нажмите, чтобы сменить"
      : "Усилие рассуждения: авто — нажмите, чтобы выбрать";
    effort.innerHTML = BRAIN_SVG;
    effort.addEventListener("click", (event) => {
      event.stopPropagation();
      openReasoningMenu(role, effort);
    });
    wrap.appendChild(effort);
    strip.appendChild(wrap);
  }
  // The dashed card opens the picker of the roles the user has created, like
  // the "+ Папка" card on the project strip. The specification owns the roles
  // in project mode, so there the card is disabled and only explains itself.
  const add = node("button", "role-card add");
  add.type = "button";
  if (state.rolesReadOnly) {
    add.disabled = true;
    add.title = "роли задаёт спецификация проекта";
  } else {
    add.title = "добавить роль из библиотеки";
    add.addEventListener("click", openRolePicker);
  }
  add.appendChild(node("span", null, "+ Роль"));
  window.chatWorkflow?.teamCard(strip);
  strip.appendChild(add);
  updatePromptPlaceholder();
  window.chatWorkflow?.sync();
  window.chatWorkflow?.paintRoles();
}

// makeRoleMain marks one role as the main role of the open chat and applies
// the team live, so the chat has someone to talk to right away. The star of
// the current main role stays clickable: the click answers with a note on
// the status line, so the button never feels dead.
async function makeRoleMain(name) {
  if (state.rolesReadOnly) return;
  const roles = state.roles.map(cleanRoleCard).filter(Boolean)
    .map((card) => ({ ...card, main: card.name === name }));
  await applyTeamToChat(roles, "роль «" + name + "» — главная");
}

// deleteRoleByName removes one role from the open chat and applies the team
// live. The role stays in the library, so it can be added back with «+ Роль».
async function deleteRoleByName(name) {
  if (state.rolesReadOnly) return;
  if (state.drawerRole === name) closeRoleDrawer();
  const roles = state.roles.map(cleanRoleCard).filter(Boolean)
    .filter((card) => card.name !== name);
  await applyTeamToChat(roles);
}

// applyTeamToChat makes a team the team of the open chat: it is stored in the
// dialog, posted to the server — which applies it live and promotes the first
// card to main when the team has none — and the page refreshes to the new
// cards. The optional note confirms the action on the status line, so a click
// that changes nothing visible still answers the user.
async function applyTeamToChat(roles, note) {
  const dialog = currentDialog();
  if (Array.isArray(dialog.roles)) {
    dialog.roles = roles;
    saveDialogs();
  }
  try {
    await api("/api/roles", { method: "POST", body: { roles: roles } });
  } catch (err) {
    el("status").textContent = "роли: " + err.message;
    return;
  }
  await refresh();
  if (note) el("status").textContent = note;
}

// openRoleDrawer opens the side drawer over the chat and fills it with the
// journal of one role: what it was asked, which tools it called, and how every
// task ended. The history comes from the journal endpoint, and the events that
// follow arrive on the live stream while the drawer is open.
async function openRoleDrawer(name) {
  state.drawerRole = name;
  clearChatThinking();
  refreshChatThinking();
  state.drawerEvents = [];
  el("role-drawer").classList.remove("hidden");
  el("drawer-title").textContent = name;
  el("drawer-status").textContent = "загружаю журнал…";
  renderRoleStrip({ roles: state.roles, main: state.main, readOnly: state.rolesReadOnly });
  try {
    const data = await api("/api/journal?slot=" + encodeURIComponent(name) + "&limit=300");
    // The drawer may have been closed or switched while the request ran.
    if (state.drawerRole !== name) return;
    state.drawerEvents = data.events || [];
  } catch (err) {
    if (state.drawerRole !== name) return;
    state.drawerEvents = [];
    el("drawer-status").textContent = err.message;
    return;
  }
  if (state.drawerRole !== name) return;
  const role = state.roles.find((item) => item.name === name);
  el("drawer-model").textContent = role ? role.model || "модель не выбрана" : "";
  renderDrawer();
}

// Only the volatile local preview goes here, never the chat transcript.
function showThinking(box, data, before = null) {
  let stream = box.querySelector(".thinking-stream");
  if (!data?.Text && !data?.Ignored) {
    stream?.remove();
    return;
  }
  if (!stream) {
    stream = node("div", "thinking-stream");
    const details = node("details");
    details.open = true;
    const title = node("summary", "", "Рассуждения · локальный API");
    title.title = "Последние 16 КиБ. Доступны только во время выполнения.";
    details.append(title, node("pre"));
    stream.append(node("div", "thinking-warning"), details);
    box.insertBefore(stream, before);
  }
  const warnings = [];
  if (data.Loop) warnings.push("Возможен цикл. Фрагмент повторился 4 раза подряд.");
  if (data.Ignored) warnings.push("Сервер прислал рассуждения при отключённом режиме.");
  stream.querySelector(".thinking-warning").textContent = warnings.join(" ");
  const details = stream.querySelector("details");
  details.hidden = !data.Text;
  const pre = details.querySelector("pre");
  if (pre.textContent !== (data.Text || "")) {
    const follow = pre.scrollHeight - pre.scrollTop - pre.clientHeight < 30;
    pre.textContent = data.Text || "";
    if (follow) pre.scrollTop = pre.scrollHeight;
  }
}

let thinkingRequest;
function clearChatThinking() {
  thinkingRequest = null;
  const box = el("drawer-thinking");
  box.replaceChildren();
  box.hidden = true;
}
async function refreshChatThinking() {
  const name = state.drawerRole;
  if (!name || thinkingRequest) return;
  const role = state.roles.find(r => r.name === name);
  const box = el("drawer-thinking");
  if (!role?.localReasoning) return clearChatThinking();
  const request = thinkingRequest = {};
  try {
    const data = await api("/api/roles/thinking?role=" + encodeURIComponent(name));
    if (request !== thinkingRequest || state.drawerRole !== name) return;
    box.hidden = !data.Text && !data.Ignored;
    showThinking(box, data);
  } catch {
    if (request === thinkingRequest) clearChatThinking();
  } finally {
    if (request === thinkingRequest) thinkingRequest = null;
  }
}
setInterval(refreshChatThinking, 1000);

// closeRoleDrawer shuts the drawer and forgets its events.
function closeRoleDrawer() {
  if (!state.drawerRole) return;
  state.drawerRole = "";
  clearChatThinking();
  el("drawer-workflow").replaceChildren();
  delete el("drawer-workflow").dataset.key;
  state.drawerEvents = [];
  el("role-drawer").classList.add("hidden");
  renderRoleStrip({ roles: state.roles, main: state.main, readOnly: state.rolesReadOnly });
}

// drawerWidthKey is where the width chosen by dragging the drawer grip is
// kept, so the next open comes back at the size the reader left it.
const drawerWidthKey = "agentum.drawerWidth";

// wireDrawerResize connects the grip on the left edge of the drawer: dragging
// it stretches or squeezes the panel over the chat, and the chosen width is
// kept for the next open. The drawer is anchored to the right, so moving the
// grip left makes the panel wider.
function wireDrawerResize() {
  const handle = el("drawer-resize");
  const drawer = el("role-drawer");
  const saved = Number(window.localStorage.getItem(drawerWidthKey)) || 0;
  const fitDrawer=()=>{
    const width=drawer.getBoundingClientRect().width;
    document.documentElement.style.setProperty("--drawer-space",width&&innerWidth-width>=780?width+"px":"0px");
  };
  new ResizeObserver(fitDrawer).observe(drawer);
  window.addEventListener("resize",fitDrawer);
  if (saved >= 280) drawer.style.width = saved + "px";
  handle.addEventListener("pointerdown", (event) => {
    event.preventDefault();
    const startX = event.clientX;
    const startWidth = drawer.getBoundingClientRect().width;
    handle.classList.add("active");
    drawer.classList.add("resizing");
    handle.setPointerCapture(event.pointerId);
    const move = (e) => {
      const width = Math.min(Math.max(startWidth - (e.clientX - startX), 280),
        Math.floor(window.innerWidth * 0.9));
      drawer.style.width = width + "px";
    };
    const up = () => {
      handle.classList.remove("active");
      drawer.classList.remove("resizing");
      handle.removeEventListener("pointermove", move);
      handle.removeEventListener("pointerup", up);
      handle.removeEventListener("pointercancel", up);
      try {
        window.localStorage.setItem(drawerWidthKey,
          String(Math.round(drawer.getBoundingClientRect().width)));
      } catch (_) {
        // A private window may refuse the storage; the width still applies.
      }
    };
    handle.addEventListener("pointermove", move);
    handle.addEventListener("pointerup", up);
    handle.addEventListener("pointercancel", up);
  });
}

// wireGrip lets the user drag the grip under a textarea to stretch its height.
// The grip spans the full width of the field, so it is grabbed easily and the
// field grows along the whole bottom edge, unlike the small corner handle the
// browser draws. The height is set inline and kept for the session.
function wireGrip(gripId, taId) {
  const grip = el(gripId);
  const ta = el(taId);
  if (!grip || !ta) return;
  grip.addEventListener("pointerdown", (event) => {
    event.preventDefault();
    const startY = event.clientY;
    const startHeight = ta.getBoundingClientRect().height;
    grip.classList.add("active");
    grip.setPointerCapture(event.pointerId);
    const move = (e) => {
      const height = Math.max(80, startHeight + (e.clientY - startY));
      ta.style.height = height + "px";
    };
    const up = () => {
      grip.classList.remove("active");
      grip.removeEventListener("pointermove", move);
      grip.removeEventListener("pointerup", up);
      grip.removeEventListener("pointercancel", up);
    };
    grip.addEventListener("pointermove", move);
    grip.addEventListener("pointerup", up);
    grip.addEventListener("pointercancel", up);
  });
}

// pushDrawerEvent feeds one live journal event into the open drawer, when it
// belongs to the role being watched.
function pushDrawerEvent(ev) {
  if (!state.drawerRole || !ev || ev.slot !== state.drawerRole) return;
  state.drawerEvents.push(ev);
  if (state.drawerEvents.length > 500) state.drawerEvents.splice(0, state.drawerEvents.length - 500);
  renderDrawer();
}

// renderDrawer redraws the journal of the watched role, oldest first, and keeps
// the view pinned to the newest line unless the reader scrolled up. The list is
// the scrolling box, not the panel around it.
function renderDrawer() {
  const list = el("drawer-events");
  const nearBottom = list.scrollHeight - list.scrollTop - list.clientHeight < 80;
  list.textContent = "";
  const events = state.drawerEvents;
  if (!events.length) {
    el("drawer-status").textContent = "В журнале обычного чата пока нет записей";
    return;
  }
  el("drawer-status").textContent = "записей: " + events.length +
    (events.length >= 500 ? " (показаны последние)" : "");
  for (const ev of events) list.appendChild(drawerEntry(ev));
  if (nearBottom) list.scrollTop = list.scrollHeight;
}

// drawerEntry builds one line of the drawer: a Russian sentence for the event
// kinds the run produces, and a plain key=value dump for anything else.
function drawerEntry(ev) {
  const data = ev.payload || {};
  const item = node("li", "drawer-item " + drawerClass(ev.kind));
  const head = node("div", "item-head");
  head.appendChild(node("span", "item-title", drawerTitle(ev.kind)));
  head.appendChild(node("span", "item-meta", clock(ev.time)));
  item.appendChild(head);
  const body = drawerBody(ev.kind, data);
  if (body) item.appendChild(node("div", "item-body", body));
  return item;
}

// clock renders the time of a journal event as HH:MM:SS, and nothing for a
// timestamp the browser cannot read.
function clock(value) {
  const date = value ? new Date(value) : new Date();
  return isNaN(date.getTime()) ? "" : date.toTimeString().slice(0, 8);
}

// drawerClass names the CSS class of one event: the colour follows the outcome.
function drawerClass(kind) {
  switch (kind) {
    case "task_failed":
    case "budget_exceeded":
    case "policy_denied":
    case "capability_missing":
      return "bad";
    case "task_done":
      return "good";
    case "task_cancelled":
      return "muted";
    case "tool_call":
    case "capability_op":
    case "file_diff":
      return "tool";
    default:
      return "";
  }
}

// drawerTitle is the short Russian name of an event kind.
function drawerTitle(kind) {
  const names = {
    turn_start: "▶ Начал задачу",
    tool_call: "🔧 Вызвал инструмент",
    tool_result: "↩ Ответ инструмента",
    task_spawned: "⬇ Получил задание",
    task_done: "✔ Задание готово",
    task_failed: "✘ Задание провалилось",
    task_cancelled: "⏹ Задание отменено",
    tokens_used: "Токены",
    budget_exceeded: "⚠ Бюджет исчерпан",
    policy_denied: "⛔ Запрещено политикой",
    capability_op: "Возможность",
    capability_missing: "⚠ Нет зависимости",
    model_changed: "Смена модели",
    command_confirm: "Запрос команды",
    user_question: "Вопрос пользователю",
    file_diff: "✎ Изменён файл",
    message_sent: "✉ Сообщение в задачу",
  };
  return names[kind] || kind;
}

// drawerBody is the detail line of an event, built from its payload.
function drawerBody(kind, data) {
  switch (kind) {
    case "turn_start":
      return data.task ? "задача " + data.task + (data.prompt ? " · " + data.prompt : "") : data.prompt;
    case "tool_call":
      return (data.tool || "?") + (data.args ? " · " + data.args : "");
    case "tool_result":
      return (data.tool || "?") + (data.output ? " · " + data.output : "");
    case "task_spawned": {
      // The orchestrator delegates through a tool call; everything else is a
      // question the user typed, in the interface or in the terminal.
      const from = data.source === "model" ? "от оркестратора" : "от вас";
      return from + (data.model ? " · " + data.model : "") + (data.task ? " · " + data.task : "") + (data.prompt ? " · " + data.prompt : "");
    }
    case "task_done":
      return (data.task ? data.task + " · " : "") + (data.result || "готово");
    case "task_failed":
      return (data.task ? data.task + " · " : "") + (data.error || "ошибка");
    case "task_cancelled":
      return data.task || "";
    case "tokens_used": {
      const line = (data.prompt || "?") + " → " + (data.completion || "?");
      return data.spent ? line + " · всего " + tokenCount(Number(data.spent)) + " / " + budgetText(Number(data.budget)) : line;
    }
    case "budget_exceeded":
      return (data.spent || "?") + " из " + (data.budget || "?") + " токенов";
    case "policy_denied":
      return (data.tool_or_provider || "") + (data.reason ? " · " + data.reason : "");
    case "capability_op":
      return (data.tool || data.pack || "") + (data.state ? " · " + data.state : "") + (data.detail ? " · " + data.detail : "");
    case "capability_missing":
      return (data.tool || data.pack || "") + (data.reason ? " · " + data.reason : "") + (data.detail ? " · " + data.detail : "");
    case "model_changed":
      return data.model || "";
    case "command_confirm":
      return (data.command || "") + (data.state ? " · " + data.state : "");
    case "user_question":
      return (data.question || "") + (data.state ? " · " + data.state : "");
    case "file_diff": {
      // The journal carries the path and the unified diff of one file
      // change; the body renders it as-is, pre-wrap keeps the lines apart.
      return (data.path ? data.path + "\n" : "") + (data.diff || "(без диффа)");
    }
    case "message_sent":
      return (data.task ? data.task + " · " : "") + (data.message || "");
    default: {
      const parts = Object.keys(data).sort().map((key) => key + "=" + data[key]);
      return parts.join(" ");
    }
  }
}

// modelRoleName is the role the provider and model window edits; it is kept in
// the state so the reference never has to be parsed back out of a label.
let modelRoleName = "";

// openRoleModel opens the window that switches the provider and the model of
// one role. The switch is live: no restart, and the roles stay unbound from any
// provider, so the same role can run on any server at any time.
async function openRoleModel(name) {
  const role = state.roles.find((item) => item.name === name);
  if (!role) return;
  modelRoleName = name;
  el("model-role-name").textContent = "Роль «" + name + "» сейчас на модели " + (role.model || "не выбрана");
  el("model-status").textContent = "";
  el("model-fetch-status").textContent = "";
  el("model-input").value = "";
  el("model-modal").classList.remove("hidden");
  let providers = [];
  try {
    const data = await api("/api/providers");
    providers = data.providers || [];
    await addNetworkProvider(providers);
    providersCache = providers;
  } catch (_) {
    // The form still works with the models already known to the page.
  }
  fillModelProviders(providers, role.model || "");
}

// fillModelProviders fills the provider select and the model list of the
// current pick, preselecting the reference the role runs on.
function fillModelProviders(providers, current) {
  const providerSelect = el("model-provider");
  providerSelect.textContent = "";
  const auto = node("option", null, "провайдер по умолчанию");
  auto.value = "";
  providerSelect.appendChild(auto);
  for (const cfg of providers) {
    const option = node("option", null, cfg.name);
    option.value = cfg.name;
    providerSelect.appendChild(option);
  }
  // Split the current reference into provider and model, so the form opens on
  // what the role really runs.
  const slash = current.indexOf("/");
  const named = slash > 0 ? providers.some((cfg) => cfg.name === current.slice(0, slash)) : false;
  providerSelect.value = named ? current.slice(0, slash) : "";
  const modelName = named ? current.slice(slash + 1) : current;
  fillModelChoices(providerOf(providerSelect.value), modelName);
  providerSelect.onchange = () => {
    // The model picked under the previous provider does not belong to the new
    // one: it is dropped unless the new provider lists it as well.
    const cfg = providerOf(providerSelect.value);
    const prev = el("model-select").value;
    const keep = cfg && Array.isArray(cfg.models) && cfg.models.includes(prev) ? prev : "";
    fillModelChoices(cfg, keep);
  };
}

// providerOf finds one configured provider by name, null for the default one.
function providerOf(name) {
  return providersCache.find((cfg) => cfg.name === name) || null;
}

// fillModelChoices fills the model select of one provider and keeps the model
// the role runs on selected, even when the server does not list it.
function fillModelChoices(cfg, keep) {
  const modelSelect = el("model-select");
  modelSelect.textContent = "";
  const names = ((cfg && cfg.models) || []).slice();
  if (keep && !names.includes(keep)) names.unshift(keep);
  if (!names.length) {
    modelSelect.appendChild(node("option", null, "модель не задана"));
    modelSelect.value = "";
    modelSelect.disabled = true;
    return;
  }
  modelSelect.disabled = false;
  for (const name of names) {
    const option = node("option", null, name);
    option.value = name;
    modelSelect.appendChild(option);
  }
  modelSelect.value = names.includes(keep) ? keep : names[0];
}

// closeRoleModel hides the provider and model window.
function closeRoleModel() {
  el("model-modal").classList.add("hidden");
  modelRoleName = "";
}

// applyRoleModel switches the role to the picked provider and model, live.
async function applyRoleModel() {
  const picked = el("model-provider").value;
  const model = (el("model-input").value.trim() || el("model-select").value || "").trim();
  const status = el("model-status");
  if (!modelRoleName) return;
  if (!model) {
    status.textContent = "выберите или введите модель";
    return;
  }
  const reference = picked ? picked + "/" + model : model;
  status.textContent = "применяю…";
  const name = modelRoleName;
  try {
    const data = await api("/api/use", { method: "POST", body: { role: name, model: reference } });
    const role = state.roles.find((item) => item.name === name);
    if (role) role.model = data.model || reference;
    // The card of the open chat takes the switch, so the model is remembered
    // for this chat alone.
    const dialog = currentDialog();
    if (dialog && Array.isArray(dialog.roles)) {
      const card = dialog.roles.find((item) => item.name === name);
      if (card) card.model = data.model || reference;
      saveDialogs();
    }
    status.textContent = "";
    closeRoleModel();
    renderRoleStrip({ roles: state.roles, main: state.main, readOnly: state.rolesReadOnly });
    if (state.drawerRole === name) el("drawer-model").textContent = reference;
  } catch (err) {
    status.textContent = err.message;
  }
}

// fetchProviderModels asks the picked provider for its model list. The key of the
// provider is applied by the server, so nothing has to be typed here.
async function fetchProviderModels() {
  const cfg = providerOf(el("model-provider").value);
  const status = el("model-fetch-status");
  if (!cfg) {
    status.textContent = "выберите провайдера";
    return;
  }
  status.textContent = "спрашиваю сервер…";
  try {
    let names = [];
    if (cfg.network) {
      names = networkModels(await api("/api/network"));
    } else if (cfg.auth === "chatgpt") {
      // The subscription provider has no endpoint of its own: the catalog
      // comes from the subscription backend behind the local server.
      const data = await api("/api/chatgpt/models", { method: "POST", body: {} });
      names = data.models || [];
    } else if (cfg.auth === "qwen") {
      // The Qwen sign-in serves its catalog behind the local server too.
      const data = await api("/api/qwen/models", { method: "POST", body: {} });
      names = data.models || [];
    } else {
      const data = await api("/api/providers/models", {
        method: "POST",
        body: { endpoint: cfg.endpoint, apiKeyEnv: cfg.apiKeyEnv || "", provider: cfg.name, auth: cfg.auth || "" },
      });
      names = data.models || [];
    }
    if (!names.length) {
      status.textContent = cfg.network ? "Нет узлов с доступными моделями" : "Сервер ответил, но список пуст. Загрузите модель на сервере и повторите поиск.";
      return;
    }
    cfg.models = names;
    const keep = el("model-input").value.trim() || el("model-select").value;
    fillModelChoices(cfg, keep);
    status.textContent = "моделей: " + names.length;
  } catch (err) {
    status.textContent = err.message;
  }
}

// updatePromptPlaceholder names the chat target in the composer.
function updatePromptPlaceholder() {
  const target = chatTarget();
  el("prompt").placeholder = target
    ? "Вопрос роли «" + target + "»… Enter — отправить, Shift+Enter — перенос строки"
    : "Ролей нет: нажмите «+ Роль» на ленте сверху…";
}

// renderProjects draws the project strip: the plain chat card, one card per
// granted folder, and the dashed card that opens the folder dialog. The
// active card marks the folder the run works in; switching restarts the run,
// and the page reconnects to the new process on its own.
function renderProjects(view) {
  const strip = el("projects");
  strip.textContent = "";
  const current = view.current || "";
  const readOnly = !!view.readOnly;

  const chat = node("button", "role-card project-card" + (current === "" ? " active" : ""));
  chat.type = "button";
  chat.appendChild(node("span", "role-card-title", "💬 Чат"));
  chat.appendChild(node("span", "role-card-model muted",
    current === "" ? "активен · без папки" : "без файловой области"));
  if (readOnly) {
    chat.disabled = true;
  } else if (current !== "") {
    chat.title = "нажмите, чтобы вернуться в чат без папки";
    chat.addEventListener("click", () => selectProject("", chat));
  }
  strip.appendChild(chat);

  if (readOnly) {
    // The specification owns the workspace: show it as the active folder and
    // offer no switching.
    const card = node("button", "role-card project-card active");
    card.type = "button";
    card.disabled = true;
    card.title = "папку задаёт спецификация проекта";
    card.appendChild(node("span", "role-card-title", "📁 " + baseName(current)));
    card.appendChild(node("span", "role-card-model muted", current || "рабочая область не задана"));
    strip.appendChild(card);
    return;
  }

  for (const p of view.projects || []) {
    const active = p.path === current;
    const card = node("button", "role-card project-card" + (active ? " active" : ""));
    card.type = "button";
    card.title = p.path + (active ? " · активна" : " · нажмите, чтобы переключиться");
    card.appendChild(node("span", "role-card-title", "📁 " + p.name));
    card.appendChild(node("span", "role-card-model muted", active ? "активна" : shortPath(p.path)));
    if (!active) card.addEventListener("click", () => selectProject(p.path, card));
    const wrap = node("div", "project-entry");
    const remove = node("button", "project-forget", "×");
    remove.type = "button";
    remove.title = "Убрать из списка проектов";
    remove.setAttribute("aria-label", "Убрать из списка " + p.name);
    remove.onclick = async () => {
      el("project-feedback").textContent = "";
      const notice = active ? "\n\nAgentum перезапустится в чате без папки. Поставьте текущие задачи на паузу перед переключением." : "";
      if (!await confirmDialog(p.path + "\n\nФайлы на диске сохранятся. Папку можно добавить снова." + notice, "Убрать папку из списка?")) return;
      try {
        const result = await api("/api/projects/remove", {method:"POST",body:{path:p.path}});
        if (!result.restart) await refresh();
        if (result.manual) el("project-feedback").textContent = "Для смены активной папки перезапустите Agentum.";
      } catch (e) { el("project-feedback").textContent = e.message; }
    };
    wrap.append(card,remove);
    strip.appendChild(wrap);
  }

  const add = node("button", "role-card add");
  add.type = "button";
  add.title = "дать доступ к папке проекта";
  add.appendChild(node("span", null, "+ Папка"));
  add.addEventListener("click", openProjectModal);
  strip.appendChild(add);
}

// selectProject makes a folder (or the plain chat when the path is empty) the
// active one; the server restarts the run in it.
async function selectProject(path, card) {
  card.disabled = true;
  const sub = card.querySelector(".role-card-model");
  if (sub) sub.textContent = "переключение…";
  try {
    await api("/api/projects/select", { method: "POST", body: { path: path } });
  } catch (err) {
    card.disabled = false;
    card.title = err.message;
    if (sub) sub.textContent = err.message;
    refresh();
  }
}

// openProjectModal opens the dialog that grants access to a folder.
function openProjectModal() {
  el("project-path").value = "";
  el("project-status").textContent = "";
  el("project-modal").classList.remove("hidden");
  el("project-path").focus();
}

// closeProjectModal hides the folder dialog.
function closeProjectModal() {
  el("project-modal").classList.add("hidden");
}

// pickProjectFolder opens the system folder chooser and adds the chosen folder
// in one go. A cancelled chooser leaves the dialog as it was; a chooser that
// is not available is reported, so the manual path field stays the way in.
async function pickProjectFolder() {
  const status = el("project-status");
  status.textContent = "открываю выбор папки…";
  try {
    const data = await api("/api/pick-folder", { method: "POST", body: {} });
    const path = (data && data.path) || "";
    if (!path) {
      status.textContent = "";
      return;
    }
    el("project-path").value = path;
    await addProjectFolder();
  } catch (err) {
    status.textContent = err.message;
  }
}

// addProjectFolder validates the typed path, adds the folder to the list, and
// refreshes the strip; the user then clicks its card to switch.
async function addProjectFolder() {
  const path = el("project-path").value.trim();
  const status = el("project-status");
  if (!path) {
    status.textContent = "укажите путь к папке";
    return;
  }
  status.textContent = "добавляю…";
  try {
    await api("/api/projects", { method: "POST", body: { path: path } });
    status.textContent = "";
    closeProjectModal();
    refresh();
  } catch (err) {
    status.textContent = err.message;
  }
}

// baseName is the last segment of a path, the folder name on the card.
function baseName(p) {
  const parts = String(p || "").split("/").filter(Boolean);
  return parts.length ? parts[parts.length - 1] : "папка";
}

// shortPath keeps the last two segments so a long path fits the card.
function shortPath(p) {
  const parts = String(p || "").split("/").filter(Boolean);
  return parts.length > 2 ? "…/" + parts.slice(-2).join("/") : String(p || "");
}

// roleEdit is the index of the role being edited, -1 for a new one; roleDraft
// holds the editable copy; toolsCache feeds the tool checkboxes; providersCache
// feeds the hot-swap window that binds a role to a provider and model.
let roleEdit = -1;
let roleDraft = null;
// rolePickerFrom marks where the role editor was opened from: true when it
// came from the role picker, so the editor's back button returns there
// instead of closing everything.
let rolePickerFrom = false;
let providersCache = [];
let toolsCache = [];

// roleToolGroups maps the catalog group keys to Russian labels; the order
// here is the order of the groups in the editor.
const roleToolGroups = {
  user: "Общение с пользователем",
  files: "Файлы рабочей области",
  search: "Поиск по коду",
  commands: "Команды",
  web: "Интернет",
  browser: "Браузер",
  os: "Система",
  screen: "Экран",
  reaper: "REAPER",
  other: "Прочее",
};

// loadToolsCache fetches the tool catalog of the run once per page.
async function loadToolsCache() {
  if (toolsCache.length) return;
  try {
    const data = await api("/api/tools");
    toolsCache = data.tools || [];
  } catch (_) {
    toolsCache = [];
  }
}

// renderRoleTools draws the checkboxes of the role's tools, grouped; a check
// toggles the tool in the draft.
function renderRoleTools() {
  const box = el("role-tools");
  box.textContent = "";
  if (!roleDraft) return;
  const groups = new Map();
  for (const tool of toolsCache) {
    if (!groups.has(tool.group)) groups.set(tool.group, []);
    groups.get(tool.group).push(tool);
  }
  // The main-role toggle is a communication setting, so it lives with the user
  // tools next to ask_user; the group is kept even when the catalog is empty.
  if (!groups.has("user")) groups.set("user", []);
  const order = Object.keys(roleToolGroups);
  const keys = Array.from(groups.keys()).sort((a, b) => order.indexOf(a) - order.indexOf(b));
  for (const key of keys) {
    const wrap = node("div", "tools-group");
    wrap.appendChild(node("div", "tools-group-title", roleToolGroups[key] || key));
    for (const tool of groups.get(key)) {
      const label = node("label", "tools-check");
      const input = node("input");
      input.type = "checkbox";
      input.checked = roleDraft.tools.includes(tool.name);
      if (tool.description) input.title = tool.description;
      input.addEventListener("change", () => {
        const at = roleDraft.tools.indexOf(tool.name);
        if (input.checked && at < 0) roleDraft.tools.push(tool.name);
        if (!input.checked && at >= 0) roleDraft.tools.splice(at, 1);
      });
      label.appendChild(input);
      const name = node("span", null, tool.name + (tool.internet ? " 🌐" : ""));
      if (tool.internet) name.title = "Может обращаться к интернету — политика данных проекта проверяет этот инструмент";
      label.appendChild(name);
      wrap.appendChild(label);
    }
    if (key === "user" && !roleLibMode) {
      const label = node("label", "tools-check tools-main");
      const input = node("input");
      input.type = "checkbox";
      input.checked = !!roleDraft.main;
      input.title = "Главная роль видит вопросы пользователя и управляет другими ролями";
      input.addEventListener("change", () => { roleDraft.main = input.checked; });
      label.appendChild(input);
      label.appendChild(node("span", null, "★ Главная роль — видит вопросы пользователя"));
      wrap.appendChild(label);
    }
    box.appendChild(wrap);
  }
  if (!toolsCache.length) {
    box.appendChild(node("div", "item-body muted", "каталог инструментов недоступен"));
  }
}

// openRoleEditor opens the editor for an existing role (index) or a new one
// (-1). The model field carries the whole reference — provider/model or a
// bare name resolved through the default provider — so the role is never
// bound to one provider.
async function openRoleEditor(index, fromPicker) {
  roleLibMode = false;
  roleEdit = index;
  rolePickerFrom = !!fromPicker;
  const existing = index >= 0 ? state.roles[index] : null;
  roleDraft = {
    name: existing ? existing.name : "",
    model: existing ? existing.model || "" : "",
    system: existing ? existing.system || "" : "",
    tools: existing ? (existing.tools || []).slice() : [],
    main: existing ? !!existing.main : false,
    reasoning: existing ? existing.reasoning || "" : "",
    limits: existing?.limits,
  };
  el("role-title").textContent = existing ? "Роль «" + existing.name + "»" : "Новая роль";
  el("role-delete").classList.toggle("hidden", !existing);
  el("role-status").textContent = "";
  el("role-modal").classList.remove("hidden");
  await loadToolsCache();
  renderRoleTools();
  fillRoleForm();
  el("role-name").focus();
}

// closeRoleEditor hides the editor and gives the composer the focus back.
function closeRoleEditor() {
  flushRoleAutosave();
  el("role-modal").classList.add("hidden");
  el("prompt").focus();
}

// backFromRoleEditor leaves the editor the way the user came: when it was
// opened from the role picker, the picker is shown again instead of closing
// everything, so a change of heart does not lose the place. When it came from
// somewhere else (settings, a chat card), the editor simply closes.
function backFromRoleEditor() {
  flushRoleAutosave();
  el("role-modal").classList.add("hidden");
  if (rolePickerFrom) {
    rolePickerFrom = false;
    openRolePicker();
    return;
  }
  el("prompt").focus();
}

// openRolePicker opens the picker of the roles the user has created: the
// catalog is fetched and every role is offered as a card that adds it to the
// chat. A role already in the chat is marked, so it is not added twice.
async function openRolePicker() {
  el("role-picker-status").textContent = "загружаю…";
  el("role-picker-list").textContent = "";
  el("role-picker-modal").classList.remove("hidden");
  let roles = [];
  try {
    const data = await api("/api/role-library");
    roles = data.roles || [];
  } catch (err) {
    el("role-picker-status").textContent = err.message;
    return;
  }
  el("role-picker-status").textContent = "";
  renderRolePickerList(roles);
}

// renderRolePickerList fills the picker with one card per catalog role. A role
// that is already in the chat is marked and not clickable, so picking it does
// not add a second copy.
function renderRolePickerList(roles) {
  const list = el("role-picker-list");
  list.textContent = "";
  if (!roles.length) {
    list.appendChild(node("div", "item-body muted",
      "библиотека пуста: создайте первую роль кнопкой ниже"));
    return;
  }
  for (const role of roles) {
    const inChat = state.roles.some((item) => item.name === role.name);
    const card = node("button", "role-picker-item" + (inChat ? " in-chat" : ""));
    card.type = "button";
    const head = node("div", "role-picker-head");
    head.appendChild(node("span", "role-picker-name", role.name));
    if (inChat) head.appendChild(node("span", "role-picker-badge", "+ ещё"));
    card.appendChild(head);
    card.appendChild(node("div", "role-picker-model muted", role.model || "модель не выбрана"));
    if (role.system) card.appendChild(node("div", "role-picker-system muted", role.system));
    if (inChat) card.title = "Добавить ещё один экземпляр роли";
    card.addEventListener("click", () => addRoleFromLibrary(role));
    list.appendChild(card);
  }
}

// addRoleFromLibrary adds a catalog role to the chat as a copy and saves. The
// copy is not main — the chat keeps its own main role — and the run applies
// the new team live, so the conversation continues without a restart.
async function addRoleFromLibrary(role) {
  const status = el("role-picker-status");
  const taken = new Set(state.roles.map(item => item.name.toLowerCase()));
  let name = role.name;
  for (let i=2;taken.has(name.toLowerCase());i++) name = role.name + " " + i;
  status.textContent = "добавляю…";
  const roles = state.roles
    .filter((item) => !item.readOnly)
    .map((item) => ({ name: item.name, model: item.model, system: item.system, tools: item.tools, main: !!item.main, limits: item.limits, reasoning: item.reasoning || "" }));
  roles.push({
    name, model: role.model || "", system: role.system || "",
    tools: role.tools || [], main: false, limits: role.limits, reasoning: role.reasoning || "",
  });
  // A team without a main role cannot take questions, so the first card
  // becomes the main one — the server promotes it too, and keeping the copy
  // in the dialog in step avoids a team fight between the two.
  if (!roles.some((item) => item.main)) {
    roles[roles.length - 1].main = true;
  }
  // The team of the open chat takes the new card, so the chat keeps its own
  // team and a restart into the new one does not bounce back to the old.
  const dialog = currentDialog();
  try {
    await api("/api/roles", { method: "POST", body: { roles: roles } });
    dialog.roles = roles;
    saveDialogs();
    closeRolePicker();
    refresh();
  } catch (err) {
    status.textContent = err.message;
  }
}

// closeRolePicker hides the picker and gives the composer the focus back.
function closeRolePicker() {
  el("role-picker-modal").classList.add("hidden");
  el("prompt").focus();
}

// openRoleLibEditor opens the role editor in library mode: the draft edits a
// catalog entry (index, or -1 for a new one) instead of a chat role, and the
// save and the delete go to the catalog through saveLibraryRole and
// deleteLibraryRole. The main-role toggle is hidden — being main belongs to
// the chat, not to the catalog.
async function openRoleLibEditor(index) {
  roleLibMode = true;
  roleLibEdit = index;
  rolePickerFrom = false;
  const existing = index >= 0 ? roleLibCache[index] : null;
  roleDraft = {
    name: existing ? existing.name : "",
    model: existing ? existing.model || "" : "",
    system: existing ? existing.system || "" : "",
    tools: existing ? (existing.tools || []).slice() : [],
    main: false,
    reasoning: existing ? existing.reasoning || "" : "",
    limits: existing?.limits,
  };
  el("role-title").textContent = existing ? "Роль библиотеки «" + existing.name + "»" : "Новая роль в библиотеку";
  el("role-delete").classList.toggle("hidden", !existing);
  el("role-status").textContent = "";
  el("role-modal").classList.remove("hidden");
  await loadToolsCache();
  renderRoleTools();
  fillRoleForm();
  el("role-name").focus();
}

// saveLibraryRole writes the draft back into the catalog and saves the whole
// list; a rename replaces the entry under the old name because the list is
// sent in full. A copy in the chat is not touched: it keeps its own team.
async function saveLibraryRole(automatic=false) {
  const name = el("role-name").value.trim();
  if (!name) {
    el("role-status").textContent = "укажите название роли";
    return;
  }
  if (!readRoleLimits(roleDraft)) return;
  roleDraft.name = name;
  roleDraft.system = el("role-system").value.trim();
  const roles = roleLibCache.map((role) => ({
    name: role.name, model: role.model || "", system: role.system || "", tools: role.tools || [], limits: role.limits, reasoning: role.reasoning || "",
  }));
  const at = roleLibEdit >= 0 ? roleLibEdit : -1;
  if (at >= 0) roles[at] = roleDraft;
  else roles.push(roleDraft);
  el("role-status").textContent = "сохраняю…";
  try {
    await api("/api/role-library", { method: "POST", body: { roles: roles } });
    roleLibCache = roles.map((role) => ({ ...role }));
    el("role-status").textContent = "сохранено";
    if(!automatic)setTimeout(closeRoleEditor, 400);
  } catch (err) {
    el("role-status").textContent = err.message;
  }
}

// deleteLibraryRole removes a catalog entry and saves the list without it;
// the entry disappears from the library and from the picker, while a copy
// already in the chat stays until it is deleted there.
async function deleteLibraryRole(index) {
  const role = roleLibCache[index];
  if (!role) return;
  if (!confirm("Убрать роль «" + role.name + "» из библиотеки?")) return;
  const roles = roleLibCache
    .filter((_, at) => at !== index)
    .map((entry) => ({ name: entry.name, model: entry.model || "", system: entry.system || "", tools: entry.tools || [], limits: entry.limits, reasoning: entry.reasoning || "" }));
  try {
    await api("/api/role-library", { method: "POST", body: { roles: roles } });
    roleLibCache = roles;
    openSettings("roles");
  } catch (err) {
    el("roles-status").textContent = "не удалось удалить: " + err.message;
  }
}

// fillRoleForm writes the draft into the editor fields.
function fillRoleForm() {
  fillRoleLimits(roleDraft, roleLibMode ? null : state.roles[roleEdit]);
  el("role-name").value = roleDraft.name;
  el("role-system").value = roleDraft.system;
}

// liveRoleIndex maps the index of a role in the whole card list to its index
// among the editable ones, which is the index the saved list uses: the roles
// of a project specification are read-only and never join the save.
function liveRoleIndex(index) {
  let live = -1;
  for (let at = 0; at <= index && at < state.roles.length; at++) {
    if (state.roles[at].readOnly) continue;
    live++;
  }
  return live;
}

// saveRole writes the draft back into the card list and saves it: the server
// validates the document and applies the new team live, so the change is live
// without a restart. A role of a project specification is read-only, so it is
// never written back.
async function saveRole(automatic=false) {
  const name = el("role-name").value.trim();
  if (!name) {
    el("role-status").textContent = "укажите название роли";
    return;
  }
  if (roleEdit >= 0 && state.roles[roleEdit]?.readOnly) {
    el("role-status").textContent = "эту роль задаёт спецификация проекта: она только для чтения";
    return;
  }
  if (!readRoleLimits(roleDraft)) return;
  roleDraft.name = name;
  roleDraft.system = el("role-system").value.trim();
  const roles = state.roles
    .filter((role) => !role.readOnly)
    .map((role) => ({
      name: role.name, model: role.model, system: role.system, tools: role.tools, main: !!role.main, limits: role.limits, reasoning: role.reasoning || "",
    }));
  const at = roleEdit >= 0 ? liveRoleIndex(roleEdit) : -1;
  if (at >= 0) roles[at] = roleDraft;
  else roles.push(roleDraft);
  const mains = roles.filter((role) => role.main);
  if (mains.length !== 1) {
    el("role-status").textContent = mains.length
      ? "главная роль уже есть: снимите галочку с прежней или отмените"
      : "нужна ровно одна главная роль: отметьте её галочкой";
    return;
  }
  const dialog = currentDialog();
  el("role-status").textContent = "сохраняю…";
  try {
    const saved = await api("/api/roles", { method: "POST", body: { roles } });
    dialog.roles = roles;
    saveDialogs();
    if (!saved.applied) {
      el("role-status").textContent = saved.note;
      return;
    }
    if(!automatic)closeRoleEditor();
    else el("role-status").textContent="Изменения сохранены";
    await refresh();
  } catch (err) {
    el("role-status").textContent = err.message;
  }
}

let roleAutosaveTimer=0;
let roleSaveQueue=Promise.resolve();
function persistRoleEdit(automatic) {
  const draft=roleDraft;
  const dialog=state.current;
  clearTimeout(roleAutosaveTimer);
  roleAutosaveTimer=0;
  roleSaveQueue=roleSaveQueue.then(async()=>{
    if(roleDraft!==draft||(!roleLibMode&&state.current!==dialog))return;
    await (roleLibMode ? saveLibraryRole(automatic) : saveRole(automatic));
  });
}
function flushRoleAutosave(){
  if(roleAutosaveTimer)persistRoleEdit(true);
}
function queueRoleAutosave(){
  if(roleLibMode?roleLibEdit<0:roleEdit<0)return;
  clearTimeout(roleAutosaveTimer);
  roleAutosaveTimer=setTimeout(()=>persistRoleEdit(true),650);
}

// deleteRole removes the edited card from the list and saves it. The chat may
// have been talking to the deleted role; the selection falls back to main. The
// run applies the new team live, so the card simply disappears.
async function deleteRole() {
  if (roleEdit < 0) return;
  const removed = state.roles[roleEdit];
  if (removed.readOnly) {
    el("role-status").textContent = "эту роль задаёт спецификация проекта: удалить её нельзя";
    return;
  }
  const live = state.roles.filter((role) => !role.readOnly);
  const roles = live
    .filter((_, index) => index !== liveRoleIndex(roleEdit))
    .map((role) => ({ name: role.name, model: role.model, system: role.system, tools: role.tools, main: !!role.main, limits: role.limits, reasoning: role.reasoning || "" }));
  // The team of the open chat loses the deleted card, so the chat keeps its own.
  const dialog = currentDialog();
  if (Array.isArray(dialog.roles)) {
    dialog.roles = roles;
    saveDialogs();
  }
  el("role-status").textContent = "удаляю…";
  try {
    const saved = await api("/api/roles", { method: "POST", body: { roles } });
    if (!saved.applied) {
      el("role-status").textContent = saved.note;
      return;
    }
    closeRoleEditor();
    await refresh();
  } catch (err) {
    el("role-status").textContent = err.message;
  }
}

// settingsDoc and settingsTab hold the settings dialog state while it is
// open: the providers as editable objects, and the active tab.
let settingsDoc = null;
let settingsTab = "form";
const settingsAutosaves = new Map();
const savedSettings = new Map();
let settingsWrite = Promise.resolve();

function providerSettingsBody(restart=false) {
  if (!settingsDoc) throw new Error("настройки ещё не загружены");
  const providers=settingsDoc.providers.map(providerToJSON);
  for (const p of providers) {
    if(!p.name||(!p.endpoint&&!["chatgpt","anthropic","qwen"].includes(p.auth))) {
      throw new Error("у каждого провайдера нужны имя и endpoint");
    }
  }
  return {providers,restart};
}

function settingsAutosave(tab) {
  const previous=settingsAutosaves.get(tab);
  if(previous)clearTimeout(previous);
  settingsAutosaves.set(tab,setTimeout(()=>{
    settingsAutosaves.delete(tab);
    let derived;
    try {
      derived=tab==="form"?providerSettingsBody():{text:el("settings-text").value};
      if(tab==="json")JSON.parse(derived.text);
    } catch {return;}
    const body=JSON.stringify(derived);
    settingsWrite=settingsWrite.then(async()=>{
      if(savedSettings.get(tab)===body)return;
      const visible=el("provider-edit-modal").classList.contains("hidden")?el("settings-modal-status"):el("provider-edit-status");
      try{
        const result=await api(tab==="form"?"/api/providers":"/api/settings",{method:"POST",body:derived});
        savedSettings.set(tab,body);
        savedSettings.delete(tab==="form"?"json":"form");
        visible.textContent=result.note||"Изменения сохранены";
      }catch(e){visible.textContent=e.message}
    });
  },600));
}

// openSettings loads the settings into the dialog and shows the form tab.
async function openSettings(tab) {
  el("settings-modal-status").textContent = "загружаю…";
  el("settings-modal").classList.remove("hidden");
  loadSettingsPathHint();
  settingsTab = tab || "form";
  syncTabs();
  if (settingsTab === "roles") {
    // The roles pane draws itself from the live state through syncTabs; the
    // provider fetch below would only flash its own status text.
    el("settings-modal-status").textContent = "";
    return;
  }
  try {
    const data = await api("/api/providers");
    settingsDoc = {
      model: data.model || "",
      providers: (data.providers || []).map(cloneProvider),
    };
    try{savedSettings.set("form",JSON.stringify(providerSettingsBody()))}catch{}
    el("settings-modal-status").textContent = "";
    renderProvidersForm();
  } catch (err) {
    el("settings-modal-status").textContent = err.message;
  }
}

// cloneProvider copies one provider into the editable form state; the local
// mark becomes a three-state string so an explicit "false" is not lost. The
// key itself never arrives from the server: apiKey is what the user types,
// keyDirty tells the save whether to send it, hasApiKey only reports that a
// key is stored locally.
function cloneProvider(cfg) {
  return {
    name: cfg.name || "",
    endpoint: cfg.endpoint || "",
    apiKeyEnv: cfg.apiKeyEnv || "",
    fallback: cfg.fallback || "",
    auth: cfg.auth || "",
    local: cfg.local === true ? "yes" : cfg.local === false ? "no" : "auto",
    pricing: {
      inputPer1M: (cfg.pricing && cfg.pricing.inputPer1M) || 0,
      outputPer1M: (cfg.pricing && cfg.pricing.outputPer1M) || 0,
    },
    models: Array.isArray(cfg.models) ? cfg.models.slice() : [],
    apiKey: "",
    keyDirty: false,
    hasApiKey: !!cfg.hasApiKey,
  };
}

// providerToJSON turns the form state back into one provider of the settings
// document, dropping the empty optional fields. The raw key travels only
// when the user typed one: an absent key leaves the stored key alone.
function providerToJSON(cfg) {
  const out = { name: cfg.name.trim(), endpoint: cfg.endpoint.trim() };
  if (cfg.apiKeyEnv.trim()) out.apiKeyEnv = cfg.apiKeyEnv.trim();
  if (cfg.fallback.trim()) out.fallback = cfg.fallback.trim();
  if (cfg.auth) out.auth = cfg.auth;
  if (cfg.local === "yes") out.local = true;
  if (cfg.local === "no") out.local = false;
  const pricing = {
    inputPer1M: Number(cfg.pricing.inputPer1M) || 0,
    outputPer1M: Number(cfg.pricing.outputPer1M) || 0,
  };
  if (pricing.inputPer1M || pricing.outputPer1M) out.pricing = pricing;
  out.models = cfg.models.map((model) => model.trim()).filter(Boolean);
  if (cfg.keyDirty) out.apiKey = cfg.apiKey;
  return out;
}

// syncTabs switches the dialog between the providers, the roles, the JSON
// editor, and the notifications; the roles tab draws its list when it becomes
// visible and the notifications tab loads its config.
const SETTINGS_TITLES = {
  economy: "Оптимизация токенов",
  form: "Провайдеры и модели",
  network: "Вычислительная сеть",
  roles: "Роли",
  notify: "Уведомления",
  appearance: "Оформление",
  json: "JSON",
};


// loadSettingsPathHint shows which file the dialog edits; an empty hint
// means the path is unknown and the section still works.
async function loadSettingsPathHint() {
  try {
    const data = await api("/api/settings");
    el("settings-path").textContent = data.path || "";
  } catch (_) {
    el("settings-path").textContent = "";
  }
}

// SETTINGS_TABS maps the dialog state to the button and the pane it shows:
// the providers section is stored as "form", so its button id is not derivable
// from the state name.
const SETTINGS_TABS = [
  ["form", "tab-providers", "pane-form"],
  ["network", "tab-network", "pane-network"],
  ["roles", "tab-roles", "pane-roles"],
  ["economy", "tab-economy", "pane-economy"],
  ["notify", "tab-notify", "pane-notify"],
  ["appearance", "tab-appearance", "pane-appearance"],
  ["json", "tab-json", "pane-json"],
];

function syncTabs() {
  for (const [tab, button, pane] of SETTINGS_TABS) {
    el(button).classList.toggle("active", settingsTab === tab);
    el(pane).classList.toggle("hidden", settingsTab !== tab);
  }
  el("settings-title").textContent = SETTINGS_TITLES[settingsTab] || "";
  if (settingsTab === "json") loadSettingsText();
  if (settingsTab === "roles") renderRolesList();
  if (settingsTab === "notify") loadNotifyConfig();
  if(settingsTab==="economy")window.chatWorkflow?.openEconomy();
  el("settings-save-apply").classList.toggle("hidden", settingsTab === "network"||settingsTab==="economy");
  if (settingsTab === "network") openNetwork();
  else stopNetworkView();
  if (settingsTab === "appearance") loadAppearanceConfig();
}

// notifyEvents lists the notification rows the pane draws, in order: the
// config key, the backend event name, the label, and the hint under it.
const notifyEvents = [
  ["taskDone", "task_done", "Задача завершена", "роль закончила задачу"],
  ["taskFail", "task_failed", "Задача не выполнена", "ошибка или отказ"],
  ["question", "question", "Роль задаёт вопрос", "ждёт вашего ответа или разрешения"],
  ["budget", "budget", "Исчерпан бюджет", "лимит токенов роли"],
  ["policy", "policy", "Отказ политики", "данные не ушли наружу"],
  ["cancelled", "cancelled", "Задача отменена", "вы отменили работу"],
];

// loadNotifyConfig fills the pane from the server; a run without a notifier
// disables the controls and says so.
async function loadNotifyConfig() {
  const status = el("notify-status");
  try {
    const cfg = await api("/api/notify");
    el("notify-enabled").checked = !!cfg.enabled;
    renderNotifyEvents(cfg.events || {}, cfg.sounds || {});
    setNotifyEnabled(true);
    status.textContent = "";
  } catch (err) {
    status.textContent = err.message;
    setNotifyEnabled(false);
  }
}

// renderNotifyEvents draws one row per notification: the toggle on the left,
// the name with its gray hint, the sound toggle of the event, and the button
// that previews this very notification and sound.
function renderNotifyEvents(events, sounds) {
  const list = el("notify-events");
  list.textContent = "";
  for (const [key, event, label, hint] of notifyEvents) {
    const item = node("li", "notify-item");

    const box = node("input");
    box.type = "checkbox";
    box.id = "notify-ev-" + key;
    box.checked = !!events[key];
    box.addEventListener("change", saveNotifyConfig);
    item.appendChild(box);

    const text = node("div", "notify-text");
    text.appendChild(node("span", "notify-name", label));
    text.appendChild(node("span", "muted notify-hint", hint));
    item.appendChild(text);

    const soundLabel = node("label", "notify-sound-toggle");
    const sound = node("input");
    sound.type = "checkbox";
    sound.id = "notify-snd-" + key;
    sound.checked = !!sounds[key];
    sound.addEventListener("change", saveNotifyConfig);
    soundLabel.appendChild(sound);
    soundLabel.appendChild(document.createTextNode(" звук"));
    item.appendChild(soundLabel);

    const test = node("button", "ghost notify-test");
    test.type = "button";
    test.id = "notify-test-" + key;
    test.textContent = "Проверить";
    test.addEventListener("click", () => testNotify(event));
    item.appendChild(test);

    list.appendChild(item);
  }
}

// setNotifyEnabled locks or frees the whole pane.
function setNotifyEnabled(on) {
  el("notify-enabled").disabled = !on;
  for (const [key] of notifyEvents) {
    const box = el("notify-ev-" + key);
    const sound = el("notify-snd-" + key);
    const test = el("notify-test-" + key);
    if (box) box.disabled = !on;
    if (sound) sound.disabled = !on;
    if (test) test.disabled = !on;
  }
}

// saveNotifyConfig reads the pane and saves it right away.
async function saveNotifyConfig() {
  const status = el("notify-status");
  const events = {};
  const sounds = {};
  for (const [key] of notifyEvents) {
    events[key] = el("notify-ev-" + key).checked;
    sounds[key] = el("notify-snd-" + key).checked;
  }
  const cfg = {
    enabled: el("notify-enabled").checked,
    events: events,
    sounds: sounds,
  };
  status.textContent = "сохраняю…";
  try {
    await api("/api/notify", { method: "POST", body: cfg });
    status.textContent = "сохранено";
  } catch (err) {
    status.textContent = err.message;
  }
}

// testNotify previews one notification of the given event: its look and its
// own sound, whatever the toggles say.
async function testNotify(event) {
  const status = el("notify-status");
  status.textContent = "отправляю…";
  try {
    await api("/api/notify/test", { method: "POST", body: { event: event } });
    status.textContent = "отправлено: проверьте центр уведомлений и звук";
  } catch (err) {
    status.textContent = err.message;
  }
}

// The appearance pane: the display preference of the run. The server stores
// the keys and the numbers; the pane maps the font keys to real families and
// applies everything to CSS variables the moment a control moves.
const APPEAR_FONTS = {
  ui: [
    ["mono", "Моноширинный (системный, по умолчанию)"],
    ["system", "Системный (SF Pro / Segoe)"],
    ["georgia", "Georgia (с засечками)"],
    ["times", "Times New Roman"],
    ["arial", "Arial"],
    ["verdana", "Verdana"],
    ["trebuchet", "Trebuchet MS"],
    ["courier", "Courier New"],
  ],
  code: [
    ["menlo", "Menlo (по умолчанию)"],
    ["mono", "Моноширинный (системный)"],
    ["monaco", "Monaco"],
    ["courier", "Courier New"],
    ["consolas", "Consolas"],
  ],
};
const APPEAR_FAMILIES = {
  mono: "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace",
  system: "-apple-system, BlinkMacSystemFont, 'Segoe UI', system-ui, sans-serif",
  georgia: "Georgia, 'Times New Roman', serif",
  times: "'Times New Roman', Times, serif",
  arial: "Arial, Helvetica, sans-serif",
  verdana: "Verdana, Geneva, sans-serif",
  trebuchet: "'Trebuchet MS', sans-serif",
  courier: "'Courier New', Courier, monospace",
  menlo: "Menlo, Monaco, monospace",
  monaco: "Monaco, Menlo, monospace",
  consolas: "Consolas, Menlo, monospace",
};
const APPEAR_DEFAULT = { scale: 1, fontSize: 13, fontUI: "mono", fontCode: "menlo" };

// appearanceState holds the preference in use and its zoom, so the popovers
// that pin themselves in viewport coordinates can compensate for the scale.
let appearanceState = { ...APPEAR_DEFAULT };
let appearanceZoom = 1;

// applyAppearance pushes the preference into the document: the font size and
// the two families ride CSS variables, the scale zooms the whole body.
function applyAppearance(a) {
  appearanceState = { ...APPEAR_DEFAULT, ...(a || {}) };
  const root = document.documentElement;
  root.style.setProperty("--font-size", appearanceState.fontSize + "px");
  root.style.setProperty("--font-ui", APPEAR_FAMILIES[appearanceState.fontUI] || APPEAR_FAMILIES.mono);
  root.style.setProperty("--font-code", APPEAR_FAMILIES[appearanceState.fontCode] || APPEAR_FAMILIES.menlo);
  appearanceZoom = appearanceState.scale || 1;
  document.body.style.zoom = appearanceZoom === 1 ? "" : String(appearanceZoom);
}

// fillAppearanceSelects fills the two font selects once, from the key tables.
function fillAppearanceSelects() {
  const box = el("appear-font-ui");
  if (box.options.length) return;
  for (const [kind, id] of [["ui", "appear-font-ui"], ["code", "appear-font-code"]]) {
    const select = el(id);
    for (const [key, label] of APPEAR_FONTS[kind]) {
      const option = node("option");
      option.value = key;
      option.textContent = label;
      select.appendChild(option);
    }
  }
}

// loadAppearanceConfig fills the pane from the server and wires the controls
// on the first call; every change applies and saves right away, like the
// notification config.
let appearanceWired = false;
async function loadAppearanceConfig() {
  fillAppearanceSelects();
  let a;
  try {
    a = await api("/api/appearance");
  } catch (err) {
    el("appear-status").textContent = err.message;
    return;
  }
  applyAppearance(a);
  fillAppearancePane(a);
  if (appearanceWired) return;
  appearanceWired = true;
  const save = async () => {
    const status = el("appear-status");
    status.textContent = "сохраняю…";
    try {
      const data = await api("/api/appearance", { method: "POST", body: readAppearancePane() });
      applyAppearance(data.appearance || readAppearancePane());
      fillAppearancePane(data.appearance || readAppearancePane());
      status.textContent = data.note || "сохранено";
    } catch (err) {
      status.textContent = err.message;
    }
  };
  for (const id of ["appear-scale", "appear-size"]) {
    el(id).addEventListener("input", () => { fillAppearancePane(readAppearancePane()); });
    el(id).addEventListener("change", save);
  }
  for (const id of ["appear-font-ui", "appear-font-code"]) {
    el(id).addEventListener("change", save);
  }
  el("appear-reset").addEventListener("click", () => {
    applyAppearance(APPEAR_DEFAULT);
    fillAppearancePane(APPEAR_DEFAULT);
    save();
  });
}

// readAppearancePane reads the controls into the preference shape.
function readAppearancePane() {
  return {
    scale: Number(el("appear-scale").value) / 100,
    fontSize: Number(el("appear-size").value),
    fontUI: el("appear-font-ui").value,
    fontCode: el("appear-font-code").value,
  };
}

// fillAppearancePane pushes the preference into the controls and their
// value labels.
function fillAppearancePane(a) {
  el("appear-scale").value = String(Math.round((a.scale || 1) * 100));
  el("appear-scale-val").textContent = Math.round((a.scale || 1) * 100) + "%";
  el("appear-size").value = String(a.fontSize || 13);
  el("appear-size-val").textContent = (a.fontSize || 13) + " px";
  el("appear-font-ui").value = a.fontUI || "mono";
  el("appear-font-code").value = a.fontCode || "menlo";
}

// loadSettingsText fills the JSON editor from the settings file.
async function loadSettingsText() {
  try {
    const data = await api("/api/settings");
    el("settings-text").value = data.text || "";
  } catch (err) {
    el("settings-modal-status").textContent = err.message;
  }
}

// Role library state: roleLibMode marks the editor as editing a catalog entry
// instead of a chat role; roleLibEdit is its index (-1 for a new one), and
// roleLibCache is the catalog as the settings list last loaded it.
let roleLibMode = false;
let roleLibEdit = -1;
let roleLibCache = [];

// renderRolesList draws the settings roles tab as ONE merged list without
// duplicates: the roles of the open chat come first as the live cards (their
// save upserts the catalog), and the catalog entries the chat does not carry
// follow with a «не в чате» badge. Every role name appears exactly once.

async function renderRolesList() {
  const list = el("roles-list");
  const status = el("roles-status");
  list.textContent = "";
  status.textContent = state.rolesReadOnly ? "роли задаёт спецификация проекта: карточки только для чтения" : "";
  // The catalog is fetched fresh on every render and merged with the chat
  // team into one list: every role appears once. A role that is in the chat
  // is drawn as the chat card — saving it upserts the catalog, so the two
  // copies never drift apart unnoticed.
  let lib = [];
  if (!state.rolesReadOnly) {
    try {
      const data = await api("/api/role-library");
      lib = data.roles || [];
    } catch (err) {
      // The project mode keeps no catalog; that is a normal absence.
      if (!String(err.message).includes("спецификация")) {
        list.appendChild(node("div", "set-card-system", "библиотека ролей: " + err.message));
      }
    }
  }
  roleLibCache = lib;
  const chatNames = new Set(state.roles.map((role) => role.name));
  if (!state.roles.length && !lib.length) {
    list.appendChild(node("div", "set-empty", "ролей нет — добавьте первую кнопкой ниже"));
  }
  for (let index = 0; index < state.roles.length; index++) {
    const role = state.roles[index];
    const item = node("li", "set-card" + (role.main ? " main" : ""));

    const head = node("div", "set-card-head");
    head.appendChild(node("span", "set-card-title" + (role.main ? " gold" : ""), role.name));
    if (role.main) head.appendChild(node("span", "set-badge gold", "★ главная"));
    head.appendChild(node("span", "set-badge " + (role.busy ? "warn" : "ok"), role.busy ? "занята" : "свободна"));
    if (!role.readOnly) {
      const actions = node("div", "set-card-actions");
      const edit = node("button", "ghost", "Изменить");
      edit.type = "button";
      edit.title = "Настроить контекст, бюджет, инструменты и промпт роли";
      edit.addEventListener("click", () => {
        closeSettings();
        openRoleEditor(index);
      });
      actions.appendChild(edit);
      head.appendChild(actions);
    }
    item.appendChild(head);

    const body = node("div", "set-card-body");
    body.appendChild(node("span", null, role.model || "модель не выбрана"));
    body.appendChild(node("span", null,
      role.tools && role.tools.length ? role.tools.join(", ") : "инструментов нет"));
    if (role.system) body.appendChild(node("span", "set-card-system", role.system));
    item.appendChild(body);

    list.appendChild(item);
  }
  // The library entries that the chat does not carry yet: editable and
  // deletable here, addable to the chat with «+ Роль».
  for (let index = 0; index < lib.length; index++) {
    const role = lib[index];
    if (chatNames.has(role.name)) continue;
    const item = node("li", "set-card");
    const head = node("div", "set-card-head");
    head.appendChild(node("span", "set-card-title", role.name));
    head.appendChild(node("span", "set-badge", "не в чате"));
    const actions = node("div", "set-card-actions");
    const edit = node("button", "ghost", "Изменить");
    edit.type = "button";
    edit.title = "изменить название, инструменты и промпт роли в библиотеке";
    edit.addEventListener("click", () => {
      closeSettings();
      openRoleLibEditor(index);
    });
    const del = node("button", "ghost", "Удалить");
    del.type = "button";
    del.title = "убрать роль из библиотеки";
    del.addEventListener("click", () => deleteLibraryRole(index));
    actions.appendChild(edit);
    actions.appendChild(del);
    head.appendChild(actions);
    item.appendChild(head);

    const body = node("div", "set-card-body");
    body.appendChild(node("span", null, role.model || "модель не выбрана"));
    body.appendChild(node("span", null,
      role.tools && role.tools.length ? role.tools.join(", ") : "инструментов нет"));
    if (role.system) body.appendChild(node("span", "set-card-system", role.system));
    item.appendChild(body);

    list.appendChild(item);
  }
  const add = node("button", "set-add", "＋ Добавить роль в библиотеку");
  add.type = "button";
  add.addEventListener("click", () => {
    closeSettings();
    openRoleLibEditor(-1);
  });
  list.appendChild(add);
}

// renderProvidersForm draws the provider cards from the form state.
function renderProvidersForm() {
  if(settingsDoc)settingsAutosave("form");
  const list = el("providers");
  list.textContent = "";
  if (!settingsDoc.providers.length) {
    list.appendChild(node("div", "set-empty", "провайдеров нет — добавьте первый кнопкой ниже"));
    return;
  }
  for (let index = 0; index < settingsDoc.providers.length; index++) {
    list.appendChild(providerRow(settingsDoc.providers[index], index));
  }
}

// providerTemplates are the quick-add presets: the known servers and cloud
// providers, ready to edit, so a provider is added from the dialog instead of
// typing everything. The chatgpt provider signs in through the browser and
// spends the subscription limit; the anthropic one speaks the Messages API
// with its own default address; both may leave the endpoint empty.
const providerTemplates = {
  local: { name: "lan", endpoint: "http://127.0.0.1:11434/v1", apiKeyEnv: "" },
  openai: { name: "openai", endpoint: "https://api.openai.com/v1", apiKeyEnv: "OPENAI_API_KEY", local: false },
  openrouter: { name: "openrouter", endpoint: "https://openrouter.ai/api/v1", apiKeyEnv: "OPENROUTER_API_KEY", local: false },
  deepseek: { name: "deepseek", endpoint: "https://api.deepseek.com/v1", apiKeyEnv: "DEEPSEEK_API_KEY", local: false, models: ["deepseek-flash", "deepseek-v4-pro"] },
  qwen: { name: "qwen", endpoint: "https://dashscope.aliyuncs.com/compatible-mode/v1", apiKeyEnv: "DASHSCOPE_API_KEY", local: false, models: ["qwen-max", "qwen-plus", "qwen-turbo"] },
  anthropic: { name: "anthropic", endpoint: "", auth: "anthropic", apiKeyEnv: "ANTHROPIC_API_KEY", local: false, models: ["claude-sonnet-4-5", "claude-opus-4-1", "claude-haiku-4-5"] },
  // chatgpt signs in through the browser and spends the subscription limit;
  // the endpoint is optional — the resolver defaults it to the backend.
  chatgpt: { name: "chatgpt", endpoint: "", apiKeyEnv: "", auth: "chatgpt", local: false },
  // qwenOAuth signs in through the browser against auth.qwen.ai and spends
  // the Qwen subscription limit; the models ride the OpenAI-compatible
  // subscription endpoint (api.qwen.ai).
  qwenOAuth: { name: "qwen", endpoint: "", auth: "qwen", local: false, models: ["qwen4-max", "qwen3.8-max", "qwen3.8-flash"] },
  custom: { name: "", endpoint: "", apiKeyEnv: "" },
};

// vendorHints names each cloud vendor of the add dialog in one line.
const vendorHints = {
  chatgpt: "Вход в браузер — расходуется лимит подписки ChatGPT (Plus и т.п.), API-ключ не нужен.",
  openai: "Официальный API OpenAI по ключу Platform.",
  openrouter: "Агрегатор моделей по одному ключу.",
  deepseek: "Нужен API-ключ с platform.deepseek.com. Обычный вход на сайте или в приложении DeepSeek не подключает API. Запросы оплачиваются отдельно.",
  qwen: "Alibaba Cloud DashScope (модели Qwen) по ключу.",
  qwenOAuth: "Вход в браузер (chat.qwen.ai) — расходуется лимит Qwen, API-ключ не нужен. Модели — через DashScope-совместимый API.",
  anthropic: "Официальный API Anthropic (Claude) по ключу с console.anthropic.com.",
  custom: "Свой облачный сервер, совместимый с OpenAI.",
};

// addProviderTemplate appends a provider from a quick-add preset.
function addProviderTemplate(kind) {
  if (!settingsDoc) return;
  const preset = providerTemplates[kind] || providerTemplates.custom;
  settingsDoc.providers.push(cloneProvider(preset));
  renderProvidersForm();
}

// openProviderAdd opens the add-provider dialog: the location pick and, for
// the cloud, the vendor list. The preset lands on the form as a new card.
function openProviderAdd() {
  if (!settingsDoc) return;
  el("provider-modal-status").textContent = "";
  el("provider-kind").value = "local";
  fillVendorSelect("local");
  el("provider-modal").classList.remove("hidden");
}

// fillVendorSelect fills the vendor list for the picked location: the local
// one has no vendors — every local server is the plain OpenAI-compatible form.
function fillVendorSelect(kind) {
  const field = el("provider-vendor-field");
  const select = el("provider-vendor");
  const hint = el("provider-vendor-hint");
  select.textContent = "";
  if (kind !== "cloud") {
    field.classList.add("hidden");
    hint.textContent = "";
    return;
  }
  field.classList.remove("hidden");
  const vendors = [
    ["chatgpt", "ChatGPT — по подписке (вход в браузере)"],
    ["qwenOAuth", "Qwen — по подписке (вход в браузере)"],
    ["openai", "OpenAI API"],
    ["openrouter", "OpenRouter"],
    ["deepseek", "DeepSeek"],
    ["qwen", "Qwen (Alibaba) API"],
    ["anthropic", "Anthropic (Claude) API"],
    ["custom", "Другой облачный (OpenAI-совместимый)"],
  ];
  for (const [value, label] of vendors) {
    const option = node("option", null, label);
    option.value = value;
    select.appendChild(option);
  }
  hint.textContent = vendorHints[select.value] || "";
  select.onchange = () => { hint.textContent = vendorHints[select.value] || ""; };
}

// confirmProviderAdd adds the picked preset and closes the dialog.
function confirmProviderAdd() {
  const kind = el("provider-kind").value;
  const vendor = kind === "cloud" ? el("provider-vendor").value : "local";
  addProviderTemplate(vendor);
  el("provider-modal").classList.add("hidden");
}

// field builds one labelled input of a provider card.
function field(labelText, value, onInput, type, placeholder) {
  const label = node("label", "field");
  label.appendChild(node("span", "field-label", labelText));
  const input = node("input", null, null);
  input.type = type || "text";
  input.spellcheck = false;
  if (placeholder) input.placeholder = placeholder;
  input.value = value === 0 ? "" : (value || "");
  input.addEventListener("input", () => onInput(input.value));
  label.appendChild(input);
  return label;
}

// providerRow draws one compact provider line: the name, the default badge,
// the account state of a cloud provider, and the model summary. Clicking the
// row opens the full editor of the provider in its own window.
function providerRow(cfg, index) {
  const card = node("div", "set-card provider-row");
  const head = node("div", "set-card-head");
  const title = node("span", "set-card-title", cfg.name || "новый провайдер");
  head.appendChild(title);
  const badge = node("span", "set-badge gold", "по умолчанию");
  badge.classList.toggle("hidden", !settingsDoc.model || settingsDoc.model.trim() !== cfg.name.trim() + "/");
  head.appendChild(badge);
  const status = node("span", "muted provider-account", "");
  head.appendChild(status);
  const actions = node("div", "set-card-actions");
  const remove = node("button", "ghost", "Удалить");
  remove.type = "button";
  remove.addEventListener("click", (event) => {
    event.stopPropagation();
    settingsDoc.providers.splice(index, 1);
    renderProvidersForm();
  });
  actions.appendChild(remove);
  head.appendChild(actions);
  card.appendChild(head);
  // The model summary keeps one line: the identifiers, truncated by the CSS.
  const models = node("div", "provider-models muted", cfg.models.length ? cfg.models.join(" · ") : "модели не заданы");
  card.appendChild(models);
  // The account line of a cloud provider: the sign-in of the subscription or
  // the state of its API key.
  if (cfg.auth === "chatgpt" || cfg.auth === "qwen") {
    api("/api/" + cfg.auth + "/status").then((data) => {
      if (data.loggedIn) {
        if (cfg.auth === "chatgpt") {
          const who = data.email || data.account || "";
          const plan = data.plan ? " (" + data.plan + ")" : "";
          const src = data.source === "codex-cli" ? " · вход Codex CLI" : "";
          status.textContent = who + plan + src;
        } else {
          const src = data.source === "qwen-cli" ? " · вход Qwen Code CLI" : "";
          status.textContent = "вход Qwen" + src;
        }
      } else {
        status.textContent = "входа нет";
      }
    }).catch(() => {});
  } else if (cfg.auth === "anthropic" || (cfg.local !== "yes" && !isLocalEndpoint(cfg.endpoint))) {
    status.textContent = cfg.hasApiKey ? "ключ сохранён" : "ключ не задан";
  }
  card.addEventListener("click", () => openProviderEdit(index));
  return card;
}

// isLocalEndpoint guesses the loopback shape of an address for the row hint;
// the settings themselves decide with the resolver.
function isLocalEndpoint(endpoint) {
  return /^https?:\/\/(127\.|localhost$|localhost:|0\.0\.0\.0|\[::1\]|192\.168\.|10\.|172\.(1[6-9]|2\d|3[01])\.)/i.test((endpoint || "").trim());
}

// providerEditIndex is the provider the edit window shows; -1 keeps it closed.
let providerEditIndex = -1;

// openProviderEdit opens the full editor of one provider in its own window.
function openProviderEdit(index) {
  if (!settingsDoc || index < 0 || index >= settingsDoc.providers.length) return;
  providerEditIndex = index;
  const cfg = settingsDoc.providers[index];
  el("provider-edit-title").textContent = cfg.name.trim() ? "Провайдер «" + cfg.name.trim() + "»" : "Новый провайдер";
  el("provider-edit-status").textContent = "";
  const body = el("provider-edit-body");
  body.textContent = "";
  body.appendChild(providerEditorBody(cfg));
  el("provider-edit-modal").classList.remove("hidden");
}

// closeProviderEdit hides the editor and refreshes the compact rows, so a
// rename or new models show on the list right away.
function closeProviderEdit() {
  providerEditIndex = -1;
  el("provider-edit-modal").classList.add("hidden");
  renderProvidersForm();
}

// providerEditorBody builds the full form of one provider: the essential
// fields on top, the model chips with manual and server fetch, and the
// advanced settings folded away. The fields write straight into the state.
function providerEditorBody(cfg) {
  const wrap = node("div", "provider-editor");
  const refreshName = () => {
    el("provider-edit-title").textContent = cfg.name.trim() ? "Провайдер «" + cfg.name.trim() + "»" : "Новый провайдер";
  };
  const grid = node("div", "card-grid");
  grid.appendChild(field("ID провайдера", cfg.name, (v) => { cfg.name = v; refreshName(); }, "text", "например lan"));
  if (cfg.auth === "chatgpt" || cfg.auth === "qwen") {
    // The subscription provider signs in through the browser; its model
    // catalog comes from the sign-in backend behind /api/<kind>/models.
    const baseHint = cfg.auth === "chatgpt" ? "по умолчанию — бэкенд Codex" : "по умолчанию — DashScope compatible";
    grid.appendChild(field("Base URL", cfg.endpoint, (v) => { cfg.endpoint = v; }, "text", baseHint));
    grid.appendChild(signInCell(cfg.auth));
    const fetchCell = node("div", "field");
    fetchCell.appendChild(node("span", "field-label", "Модели с сервера"));
    const fetchRow = node("div", "fetch-row");
    const fetchButton = node("button", "ghost", "Загрузить");
    fetchButton.type = "button";
    fetchButton.title = "спросить у бэкенда подписки список моделей и заполнить чипы";
    const fetchStatus = node("span", "muted", "");
    fetchRow.appendChild(fetchButton);
    fetchRow.appendChild(fetchStatus);
    fetchCell.appendChild(fetchRow);
    grid.appendChild(fetchCell);
    fetchButton.addEventListener("click", async () => {
      fetchStatus.textContent = "запрашиваю…";
      try {
        const data = await api("/api/" + cfg.auth + "/models", { method: "POST", body: {} });
        cfg.models = Array.isArray(data.models) ? data.models : [];
        renderModelChips(chips, cfg);
        fetchStatus.textContent = cfg.models.length ? "загружено моделей: " + cfg.models.length : "сервер не вернул моделей";
      } catch (err) {
        fetchStatus.textContent = err.message;
      }
    });
  } else {
    const basePlaceholder = cfg.auth === "anthropic" ? "по умолчанию — api.anthropic.com" : "http://127.0.0.1:11434/v1";
    grid.appendChild(field("Base URL", cfg.endpoint, (v) => { cfg.endpoint = v; }, "text", basePlaceholder));
    const keyLabel = node("label", "field");
    keyLabel.appendChild(node("span", "field-label", "API-ключ"));
    const keyInput = node("input", null, null);
    keyInput.type = "password";
    keyInput.spellcheck = false;
    keyInput.placeholder = cfg.hasApiKey ? "ключ сохранён" : "вставьте ключ";
    keyInput.addEventListener("input", () => { cfg.apiKey = keyInput.value; cfg.keyDirty = true; });
    keyLabel.appendChild(keyInput);
    grid.appendChild(keyLabel);
    // The server fetch sits next to the API key: the fourth cell of the grid.
    const fetchCell = node("div", "field");
    fetchCell.appendChild(node("span", "field-label", "Модели с сервера"));
    const fetchRow = node("div", "fetch-row");
    const fetchButton = node("button", "ghost", "Загрузить");
    fetchButton.type = "button";
    fetchButton.title = "спросить у сервера список моделей и заполнить чипы";
    const fetchStatus = node("span", "muted", "fetch-status");
    fetchRow.appendChild(fetchButton);
    fetchRow.appendChild(fetchStatus);
    fetchCell.appendChild(fetchRow);
    grid.appendChild(fetchCell);
    fetchButton.addEventListener("click", () => loadProviderModels(cfg, chips, fetchStatus));
  }
  wrap.appendChild(grid);
  // The reference hint is for the new card only; an added provider does not
  // need to be told how its models are named.
  if (!cfg.name.trim()) {
    wrap.appendChild(node("div", "item-body muted", "модель будет называться «ID/имя», например lan/qwen3"));
  }

  // The chips carry the manual and the server-fetched identifiers.
  const chips = node("div", "models");
  wrap.appendChild(chips);
  renderModelChips(chips, cfg);

  // The rarely touched settings stay folded away: the key from the
  // environment, the fallback, the prices, and the local mark.
  const details = node("details", "advanced");
  details.appendChild(node("summary", null, "Дополнительно"));
  const advGrid = node("div", "card-grid");
  advGrid.appendChild(field("имя переменной с ключом", cfg.apiKeyEnv, (v) => { cfg.apiKeyEnv = v; }, "text", "если задано — важнее сохранённого"));
  advGrid.appendChild(field("fallback (ID/модель)", cfg.fallback, (v) => { cfg.fallback = v; }, "text", "при сбое сервера"));
  advGrid.appendChild(field("цена ввода, $/1M токенов", String(cfg.pricing.inputPer1M || ""), (v) => { cfg.pricing.inputPer1M = Number(v) || 0; }, "text", "0"));
  advGrid.appendChild(field("цена вывода, $/1M токенов", String(cfg.pricing.outputPer1M || ""), (v) => { cfg.pricing.outputPer1M = Number(v) || 0; }, "text", "0"));
  const localLabel = node("label", "field");
  localLabel.appendChild(node("span", "field-label", "расположение (для политики данных)"));
  const localSelect = node("select", null, null);
  for (const [value, label] of [["auto", "авто (по IP адреса)"], ["yes", "локальный — можно в политике"], ["no", "облачный — запрещён при deny_cloud"]]) {
    const option = node("option", null, label);
    option.value = value;
    localSelect.appendChild(option);
  }
  localSelect.value = cfg.local;
  localSelect.addEventListener("change", () => { cfg.local = localSelect.value; });
  localLabel.appendChild(localSelect);
  advGrid.appendChild(localLabel);
  details.appendChild(advGrid);
  wrap.appendChild(details);

  return wrap;
}

// signInCell draws the sign-in block of a subscription card — ChatGPT or
// Qwen: the account status, the browser login, and the logout. The login
// runs on the server; the cell polls the status while the browser tab is
// open. kind is "chatgpt" or "qwen" and picks the endpoints and the label.
function signInCell(kind) {
  const cell = node("div", "field");
  const names = { chatgpt: "ChatGPT", qwen: "Qwen" };
  cell.appendChild(node("span", "field-label", "Вход " + (names[kind] || kind) + " (подписка)"));
  const row = node("div", "fetch-row");
  const status = node("span", "muted", "");
  const login = node("button", "ghost", "Войти через браузер");
  login.type = "button";
  const logout = node("button", "ghost", "Выйти");
  logout.type = "button";
  row.appendChild(login);
  row.appendChild(logout);
  row.appendChild(status);
  cell.appendChild(row);
  let polling = 0;
  const refresh = async () => {
    try {
      const data = await api("/api/" + kind + "/status");
      if (data.loggedIn) {
        const who = data.email || data.account || (kind === "qwen" ? "вход Qwen" : "");
        const plan = data.plan ? " (" + data.plan + ")" : "";
        const src = data.source === "codex-cli" ? " — вход Codex CLI" : data.source === "qwen-cli" ? " — вход Qwen Code CLI" : "";
        status.textContent = (who ? "вошли: " + who : "вход выполнен") + plan + src;
      } else if (data.userCode) {
        status.textContent = "подтвердите вход в браузере" + (data.userCode ? " (код: " + data.userCode + ")" : "");
      } else {
        status.textContent = data.busy ? "вход выполняется…" : (data.error || "входа нет");
      }
    } catch (err) {
      status.textContent = err.message;
    }
  };
  login.addEventListener("click", async () => {
    status.textContent = "открываю браузер…";
    try {
      await api("/api/" + kind + "/login", { method: "POST", body: {} });
    } catch (err) {
      status.textContent = err.message;
      return;
    }
    if (polling) clearInterval(polling);
    let tries = 0;
    polling = setInterval(async () => {
      tries += 1;
      await refresh();
      if (tries >= 90) {
        clearInterval(polling);
        polling = 0;
      }
    }, 2000);
  });
  logout.addEventListener("click", async () => {
    try {
      await api("/api/" + kind + "/logout", { method: "POST", body: {} });
    } catch (err) {
      status.textContent = err.message;
    }
    await refresh();
  });
  refresh();
  return cell;
}

// loadProviderModels asks the server which models it serves and fills the
// chip list with the answer.
async function loadProviderModels(cfg, chipsBox, statusEl) {
  const selfKnown = cfg.auth === "chatgpt" || cfg.auth === "anthropic" || cfg.auth === "qwen";
  if (!cfg.endpoint.trim() && !selfKnown) {
    statusEl.textContent = "сначала укажите Base URL";
    return;
  }
  statusEl.textContent = "запрашиваю…";
  try {
    // The key of the form travels with the request so an unsaved entry can be
    // checked; the stored key is used when the user typed none.
    const body = { endpoint: cfg.endpoint.trim(), apiKeyEnv: cfg.apiKeyEnv.trim(), provider: cfg.name.trim(), auth: cfg.auth || "" };
    if (cfg.keyDirty) body.apiKey = cfg.apiKey;
    const data = await api("/api/providers/models", { method: "POST", body: body });
    if (!Array.isArray(data.models) || !data.models.length) {
      statusEl.textContent = "Сервер доступен, список моделей пуст. Запустите модель на сервере и повторите поиск. Сохранённые модели оставлены.";
      return;
    }
    cfg.models = data.models;
    renderModelChips(chipsBox, cfg);
    statusEl.textContent = "загружено моделей: " + cfg.models.length;
  } catch (err) {
    statusEl.textContent = err.message;
  }
}

// renderModelChips redraws the model chips of one card.
function renderModelChips(box, cfg) {
  if(settingsDoc)settingsAutosave("form");
  box.textContent = "";
  if (!cfg.models.length) {
    box.appendChild(node("span", "item-body muted", "модели не заданы — ссылка вида имя/модель работает, список необязателен"));
    return;
  }
  cfg.models.forEach((model, index) => {
    const chip = node("span", "chip");
    chip.appendChild(document.createTextNode(model));
    const remove = node("button", "chip-x", "×");
    remove.type = "button";
    remove.title = "убрать модель";
    remove.addEventListener("click", () => {
      cfg.models.splice(index, 1);
      renderModelChips(box, cfg);
    });
    chip.appendChild(remove);
    box.appendChild(chip);
  });
}

// closeSettings hides the dialog and gives the composer the focus back.
function closeSettings() {
  stopNetworkView();
  el("settings-modal").classList.add("hidden");
  el("prompt").focus();
}

// saveSettings saves the active tab: the form state or the JSON text.
async function saveSettings(restart) {
  if(settingsTab==="economy")return window.chatWorkflow?.saveEconomy();
  if (settingsTab === "network") return saveNetwork(false);
  const status = el("settings-modal-status");
  const scheduled=settingsAutosaves.get(settingsTab);
  clearTimeout(scheduled);
  settingsAutosaves.delete(settingsTab);
  await settingsWrite;
  status.textContent = restart ? "сохраняю и перезапускаю…" : "сохраняю…";
  try {
    let data;
    if (settingsTab === "json") {
      data = await api("/api/settings", { method: "POST", body: { text: el("settings-text").value, restart: !!restart } });
    } else {
      data = await api("/api/providers", {
        method: "POST",
        body: providerSettingsBody(!!restart),
      });
    }
    status.textContent = data.note || "сохранено";
    // The note stays visible for a moment, so the save confirms itself before
    // the dialog closes; a restart keeps the dialog, the page reconnects.
    if (!restart) setTimeout(closeSettings, 500);
  } catch (err) {
    status.textContent = err.message;
  }
}

// currentKey and collapsedKey are the small pieces of view state the browser
// keeps: which dialog is open, and whether the list is folded away. The dialogs
// themselves live only on the server, because browser storage is shared by every
// contour of a run and would leak one contour's conversations into another.
const currentKey = "agentum.current";
const collapsedKey = "agentum.collapsed";

// cleanDialogs turns a stored or received dialog list into the clean shape the
// UI works with, dropping malformed entries and messages. A non-array yields
// an empty list, so a broken copy never crashes the page.
function cleanDialogs(raw) {
  if (!Array.isArray(raw)) return [];
  return raw
    .filter((item) => item && typeof item.id === "string")
    .map((item) => ({
      id: item.id,
      title: item.title || "Диалог",
      role: item.role || "",
      mode: ["single","developer","operator"].includes(item.mode) ? item.mode : "single",
      // The team of this chat: an array when the dialog knows one, and absent
      // on a dialog made before teams became per-chat — such a dialog takes
      // the live team as its own when the page first sees it.
      roles: Array.isArray(item.roles) ? item.roles.map(cleanRoleCard).filter(Boolean) : undefined,
      messages: Array.isArray(item.messages)
        ? item.messages.filter((m) => m && typeof m.text === "string")
        : [],
    }));
}

// cleanRoleCard normalizes one card of a dialog team to the shape the role
// endpoints take: a name, a model reference, the prompt, the tools, and the
// main mark. The live-only fields of a card — busy, spent, status — are
// dropped, so a stored team compares and posts clean.
function cleanRoleCard(role) {
  if (!role || typeof role.name !== "string" || !role.name.trim()) return null;
  return {
    name: role.name,
    model: role.model || "",
    system: role.system || "",
    tools: Array.isArray(role.tools) ? role.tools.slice() : [],
    main: !!role.main,
    limits: role.limits, reasoning: role.reasoning || "",
  };
}

// initDialogs loads this contour's dialog list from the server and draws it.
// The server file is the single source of truth: the browser keeps no copy of
// the dialogs, because browser storage is shared by every contour of a run and
// would leak one contour's conversations into another. The server is the same
// process that serves this page, so it is reachable whenever the page works; a
// list that cannot be read simply starts a fresh dialog to write into.
async function initDialogs() {
  state.collapsed = localStorage.getItem(collapsedKey) === "1";
  let dialogs = [];
  try {
    const data = await api("/api/dialogs");
    dialogs = cleanDialogs(data.dialogs);
  } catch (_) {
    dialogs = [];
  }
  if (!dialogs.length) {
    const fresh = newDialog(false); // creates and draws one, without saving it
    // An auto-made first dialog takes the live team as its own, like a legacy
    // one: a start with no saved chats must never wipe the team of the run.
    fresh.roles = undefined;
    return;
  }
  state.dialogs = dialogs;
  const wanted = localStorage.getItem(currentKey) || "";
  state.current = dialogs.some((item) => item.id === wanted) ? wanted : dialogs[dialogs.length - 1].id;
  renderDialogs();
  renderThread(true);
  updatePromptPlaceholder();
  // The live run must carry the team of the open dialog. The live list is
  // loaded first, so a legacy dialog is seeded from a team that exists.
  await refresh();
  await applyDialogTeam();
}

// saveDialogs posts the dialog list to the server — the persistent copy that
// survives a restart in every kind of window — and keeps only the small pieces
// of view state (the open dialog, the folded panel) in the browser. The post is
// immediate, not batched: a reply that finishes moments before the window
// closes must already be on the server, because a pending timer would die with
// the process. A failed post is silent; the dialogs live on the server and the
// next save carries them again.
function saveDialogs() {
  try {
    localStorage.setItem(currentKey, state.current);
    localStorage.setItem(collapsedKey, state.collapsed ? "1" : "0");
  } catch (_) {
    // The browser may refuse the storage; it holds only view state here, so
    // nothing that matters is lost.
  }
  api("/api/dialogs", { method: "POST", body: { dialogs: state.dialogs } }).catch(() => {});
}

// teamApplying locks the team switch while it runs, so one dialog switch asks
// for one application and never for a race of them.
let teamApplying = false;

// liveTeam is the team of the live run in the shape a dialog stores it.
function liveTeam() {
  return state.roles.map(cleanRoleCard).filter(Boolean);
}

// teamKey renders one team to a comparable string: every field that reaches
// the role file, with the tools in a stable order. Two teams are the same when
// their keys are equal, and that is what decides whether a switch needs to
// apply the team at all.
function teamKey(roles) {
  if (!Array.isArray(roles)) return "";
  return JSON.stringify(roles.map(cleanRoleCard).filter(Boolean).map((card) => [
    card.name, card.model, card.system, card.tools.slice().sort(), card.main, card.reasoning, { ...defaultRoleLimits, ...card.limits },
  ]));
}

// applyDialogTeam makes the live run carry the team of the open dialog. The
// roles are the slots of the run, so a team that differs from the live one is
// applied live through /api/roles — the run rebuilds the changed slots and
// carries the conversation over, without a restart of the program. A dialog
// without a team of its own takes the live one as its own. In the project mode
// the specification owns the roles, and nothing is applied.
async function applyDialogTeam() {
  if (teamApplying || state.rolesReadOnly) return;
  const dialog = currentDialog();
  if (!Array.isArray(dialog.roles)) {
    // A dialog made before the teams became per-chat: the live team becomes
    // its own, and nothing is applied.
    dialog.roles = liveTeam();
    saveDialogs();
    return;
  }
  if (teamKey(dialog.roles) === teamKey(state.roles)) return;
  teamApplying = true;
  el("status").textContent = "применяю роли диалога…";
  try {
    const roles = dialog.roles.map(cleanRoleCard).filter(Boolean);
    await api("/api/roles", { method: "POST", body: { roles: roles } });
    // The live run now carries the new team; refresh the cards so the page
    // shows it, and clear the lock.
    await refresh();
    el("status").textContent = "";
  } catch (err) {
    el("status").textContent = "роли диалога: " + err.message;
  } finally {
    teamApplying = false;
  }
}

// dialogSeq numbers the dialogs so a new one gets a stable identifier.
let dialogSeq = 0;

// newDialog creates an empty dialog and opens it. The title follows the first
// question later, until then it is the plain number.
function newDialog(notify) {
  dialogSeq++;
  // A new chat starts without a team of its own: the user builds it inside the
  // chat, and the team stays with this chat alone.
  const dialog = { id: "d" + Date.now() + "-" + dialogSeq, title: "Новый диалог", role: "", roles: [], messages: [] };
  state.dialogs.push(dialog);
  state.current = dialog.id;
  if (notify !== false) saveDialogs();
  renderDialogs();
  renderThread(true);
  updatePromptPlaceholder();
  return dialog;
}

// currentDialog returns the open dialog, creating one when the list is empty.
function currentDialog() {
  let dialog = state.dialogs.find((item) => item.id === state.current);
  if (!dialog) {
    dialog = state.dialogs.length ? state.dialogs[state.dialogs.length - 1] : newDialog(false);
    state.current = dialog.id;
  }
  return dialog;
}

// selectDialog opens one dialog and redraws its thread. The run follows the
// team of the opened dialog, so a conversation always chats with its own roles.
function selectDialog(id) {
  if (state.current === id) return;
  state.current = id;
  saveDialogs();
  renderDialogs();
  renderThread(true);
  updatePromptPlaceholder();
  applyDialogTeam();
}

// deleteDialog removes one dialog. The last one cannot go: the chat would have
// nowhere to write, so it is emptied instead.
function deleteDialog(id) {
  const at = state.dialogs.findIndex((item) => item.id === id);
  if (at < 0) return;
  if (state.dialogs.length === 1) {
    state.dialogs[0].messages = [];
    state.dialogs[0].title = "Новый диалог";
  } else {
    state.dialogs.splice(at, 1);
  }
  if (state.current === id) {
    const next = state.dialogs[Math.min(at, state.dialogs.length - 1)];
    state.current = next.id;
  }
  saveDialogs();
  renderDialogs();
  renderThread(true);
  updatePromptPlaceholder();
  // The opened dialog may carry a team of its own; the run follows it.
  applyDialogTeam();
}

// TRASH_SVG is the basket icon of the dialog row; it inherits the button
// colour, so the grey-to-red hover is pure CSS.
const TRASH_SVG = '<svg width="12" height="12" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">' +
  '<path d="M6 1.5a.5.5 0 0 1 .5-.5h3a.5.5 0 0 1 .5.5V2h3v1.5H3V2h3v-.5z"/>' +
  '<path d="M4 5h8l-.6 9.1a1.5 1.5 0 0 1-1.5 1.4H6.1a1.5 1.5 0 0 1-1.5-1.4L4 5zm2.5 2v6.5h1V7h-1zm2.5 0v6.5h1V7H9z"/></svg>';

// BRAIN_SVG is the reasoning icon of the role card corner: the brain
// silhouette the reasoning models are drawn with; it inherits the colour too.
const BRAIN_SVG = '<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' +
  '<path d="M12 5a3 3 0 1 0-5.997.125 4 4 0 0 0-2.526 5.77 4 4 0 0 0 .556 6.588A4 4 0 1 0 12 18Z"/>' +
  '<path d="M12 5a3 3 0 1 1 5.997.125 4 4 0 0 1 2.526 5.77 4 4 0 0 1-.556 6.588A4 4 0 1 1 12 18Z"/>' +
  '<path d="M15 13a4.5 4.5 0 0 1-3-4 4.5 4.5 0 0 1-3 4"/></svg>';

// REASONING_EFFORTS lists the menu of the effort button: the empty value is
// «авто» — the model decides; the rest are the levels the providers speak.
const REASONING_EFFORTS = [
  { value: "", label: "Авто — модель решает" },
  { value: "none", label: "Без рассуждений" },
  { value: "minimal", label: "Минимальное" },
  { value: "low", label: "Низкое" },
  { value: "medium", label: "Среднее" },
  { value: "high", label: "Высокое" },
];

// openReasoningMenu floats the effort menu below the brain button of one
// role: the picked effort goes to the live slot through /api/reasoning and
// into the card of the open chat, so the chat remembers its choice like the
// model.
let reasoningMenu = null;

function openReasoningMenu(role, button) {
  closeReasoningMenu();
  const menu = node("div", "reasoning-menu");
  reasoningMenu = menu;
  for (const option of REASONING_EFFORTS) {
    if (option.value === "none" && !role.localReasoning) continue;
    const item = node("button");
    item.type = "button";
    item.dataset.effort = option.value;
    if (option.value === "none") item.title = "Со следующей попытки, в том числе после паузы. Поддержка зависит от модели и сервера.";
    item.textContent = option.label;
    const active = role.reasoning === "none" && !role.localReasoning ? "" : role.reasoning || "";
    if (active === option.value) item.classList.add("on");
    item.addEventListener("click", () => {
      closeReasoningMenu();
      setRoleReasoning(role.name, option.value);
    });
    menu.appendChild(item);
  }
  // The menu rides on the body, pinned below the button in viewport
  // coordinates: the role strip clips its overflow, so a menu inside a card
  // would be cut by the strip. Down and out beats up and clipped. The body
  // may be zoomed by the appearance scale; the rect is in visual pixels
  // while the fixed position reads layout ones, so the coordinates divide
  // back out by the zoom.
  document.body.appendChild(menu);
  const rect = button.getBoundingClientRect();
  menu.style.left = rect.left / appearanceZoom + "px";
  menu.style.top = (rect.bottom + 6) / appearanceZoom + "px";
  // A click anywhere else shuts the menu, like every other popover.
  setTimeout(() => {
    document.addEventListener("click", closeReasoningMenuOnce, { once: true });
  }, 0);
}

function closeReasoningMenuOnce(event) {
  if (reasoningMenu && !event.target.closest(".reasoning-menu") && event.target !== reasoningMenu) {
    closeReasoningMenu();
  }
}

// closeReasoningMenu removes the floating effort menu, when it is open.
function closeReasoningMenu() {
  if (reasoningMenu) reasoningMenu.remove();
  reasoningMenu = null;
}

// setRoleReasoning switches the effort of one role: the live slot takes it
// through /api/reasoning, the card of the open chat keeps a copy like the
// model switch does, and the strip redraws with the lit corner button.
async function setRoleReasoning(name, effort) {
  if (state.rolesReadOnly) return;
  const dialog = currentDialog();
  try {
    const data = await api("/api/reasoning", { method: "POST", body: { role: name, reasoning: effort } });
    if (dialog !== currentDialog()) return;
    const role = state.roles.find((item) => item.name === name);
    if (role) role.reasoning = data.reasoning || effort;
    if (dialog && Array.isArray(dialog.roles)) {
      const card = dialog.roles.find((item) => item.name === name);
      if (card) card.reasoning = data.reasoning || effort;
      saveDialogs();
    }
    const label = REASONING_EFFORTS.find(x => x.value === effort)?.label;
    el("status").textContent = name + " · " + label + " · со следующего запроса";
    renderRoleStrip({ roles: state.roles, main: state.main, readOnly: state.rolesReadOnly });
    if (role?.localReasoning) await window.chatWorkflow?.syncReasoning(role);
  } catch (err) {
    el("status").textContent = "усилие рассуждения: " + err.message;
  }
}

// renamingId marks the dialog whose title is being edited inline.
let renamingId = "";

// renderDialogs draws the dialog list of the left panel: pinned dialogs
// first, then the rest in creation order.
function renderDialogs() {
  const list = el("dialogs");
  list.textContent = "";
  el("layout").classList.toggle("collapsed", state.collapsed);
  el("side-open").classList.toggle("hidden", !state.collapsed);
  const ordered = state.dialogs.slice()
    .sort((a, b) => (b.pinned ? 1 : 0) - (a.pinned ? 1 : 0));
  for (const dialog of ordered) {
    const item = node("li", "dialog-item" + (dialog.id === state.current ? " active" : ""));
    const body = node("div", "dialog-body");
    if (dialog.id === renamingId) {
      body.appendChild(renameInput(dialog));
    } else {
      const title = node("div", "dialog-title");
      if (dialog.pinned) {
        const pin = node("span", "dialog-pin", "📌");
        pin.title = "закреплён";
        title.appendChild(pin);
      }
      title.appendChild(document.createTextNode(dialog.title));
      body.appendChild(title);
      const count = dialog.messages.length;
      body.appendChild(node("div", "item-body muted", count ? count + " сообщ." : "пусто"));
    }
    item.appendChild(body);
    const remove = node("button", "dialog-del");
    remove.type = "button";
    remove.title = "Удалить диалог";
    remove.setAttribute("aria-label", "Удалить диалог");
    remove.innerHTML = TRASH_SVG;
    remove.addEventListener("click", (event) => {
      event.stopPropagation();
      deleteDialog(dialog.id);
    });
    item.appendChild(remove);
    item.addEventListener("click", () => selectDialog(dialog.id));
    item.addEventListener("contextmenu", (event) => {
      event.preventDefault();
      showCtxMenu(event.clientX, event.clientY, dialog.id);
    });
    list.appendChild(item);
  }
}

// renameInput is the inline title editor: Enter or the focus loss saves it,
// Escape gives the old name back.
function renameInput(dialog) {
  const input = node("input", "dialog-rename-input");
  input.value = dialog.title;
  input.spellcheck = false;
  let done = false;
  const finish = (save) => {
    if (done) return;
    done = true;
    const value = input.value.trim();
    renamingId = "";
    if (save && value) dialog.title = value;
    saveDialogs();
    renderDialogs();
    el("prompt").focus();
  };
  input.addEventListener("keydown", (event) => {
    if (event.key === "Enter") {
      event.preventDefault();
      finish(true);
    } else if (event.key === "Escape") {
      event.preventDefault();
      finish(false);
    }
  });
  input.addEventListener("blur", () => finish(true));
  setTimeout(() => { input.focus(); input.select(); }, 0);
  return input;
}

// showCtxMenu opens the right-click menu of one dialog at the cursor, kept
// inside the window.
function showCtxMenu(x, y, id) {
  const dialog = state.dialogs.find((item) => item.id === id);
  if (!dialog) return;
  const menu = el("ctx-menu");
  menu.textContent = "";
  const items = [
    [dialog.pinned ? "Открепить" : "Закрепить", () => togglePin(id), false],
    ["Переименовать", () => startRename(id), false],
    ["Дублировать", () => forkDialog(id), false],
    ["Удалить", () => deleteDialog(id), true],
  ];
  for (const [label, action, danger] of items) {
    const button = node("button", danger ? "danger" : null, label);
    button.type = "button";
    button.addEventListener("click", (event) => {
      event.stopPropagation();
      hideCtxMenu();
      action();
    });
    menu.appendChild(button);
  }
  menu.classList.remove("hidden");
  const rect = menu.getBoundingClientRect();
  menu.style.left = Math.max(4, Math.min(x, window.innerWidth - rect.width - 4)) + "px";
  menu.style.top = Math.max(4, Math.min(y, window.innerHeight - rect.height - 4)) + "px";
}

// hideCtxMenu closes the right-click menu.
function hideCtxMenu() {
  el("ctx-menu").classList.add("hidden");
}

// togglePin moves a dialog between the pinned head and the normal list.
function togglePin(id) {
  const dialog = state.dialogs.find((item) => item.id === id);
  if (!dialog) return;
  dialog.pinned = !dialog.pinned;
  saveDialogs();
  renderDialogs();
}

// startRename puts a dialog title into the inline editor.
function startRename(id) {
  renamingId = id;
  renderDialogs();
}

// forkDialog copies one dialog into a new one — the same messages and role
// under a new identity — and opens the copy; the original stays untouched.
function forkDialog(id) {
  const source = state.dialogs.find((item) => item.id === id);
  if (!source) return;
  dialogSeq++;
  const fork = {
    id: "d" + Date.now() + "-" + dialogSeq,
    title: source.title + " (копия)",
    role: source.role || "",
    roles: Array.isArray(source.roles) ? source.roles.map(cleanRoleCard).filter(Boolean) : undefined,
    messages: JSON.parse(JSON.stringify(source.messages || [])),
    pinned: false,
  };
  state.dialogs.push(fork);
  selectDialog(fork.id);
}

// touchDialog renames the dialog after its first question, so the list reads as
// a list of topics rather than a list of numbers.
function touchDialog(text) {
  const dialog = currentDialog();
  if (dialog.messages.length > 1) return;
  const clean = String(text || "").trim().replace(/\s+/g, " ");
  if (!clean) return;
  dialog.title = clean.length > 40 ? clean.slice(0, 39) + "…" : clean;
  saveDialogs();
  renderDialogs();
}

// thread returns the messages of the open dialog.
function thread() {
  const dialog = currentDialog();
  return dialog.messages;
}

// messageNode builds one bubble; its text node is kept so that streaming can
// append without rebuilding the whole thread.
function messageNode(item) {
  const box = node("div", "msg " + item.kind);
  if (item.who) box.appendChild(node("div", "who", item.kind==="user"?"Вы":item.who));
  const body=node("div","msg-body");
  item.textNode = document.createTextNode(item.text);
  body.appendChild(item.textNode);
  // The attachments of a sent question ride under its text in the thread.
  if (Array.isArray(item.attachments) && item.attachments.length) {
    box.appendChild(attachmentStrip(item.attachments));
  }
  box.appendChild(body);
  item.el = box;
  if (item.kind==="answer" && item.text && !item.streaming) renderChatText(body,item.text);
  if (item.job) window.chatWorkflow?.mount(item,box);
  else if(item.imageRun&&!item.streaming) window.chatWorkflow?.picture(item);
  return box;
}

// addMessage appends a message to the thread of the selected slot. The view
// follows the new bubble only while the reader stays near the bottom: someone
// scrolled up to re-read is left in place. force drags the view down whatever
// the position — the user's own question always arrives in sight.
function addMessage(kind, who, text, force, attachments) {
  const item = { kind: kind, who: who, text: text };
  if (attachments && attachments.length) item.attachments = attachments.map(({name,mime,size})=>({name,mime,size}));
  thread().push(item);
  const list = el("messages");
  // The position is measured before the append: a tall new bubble must not
  // push the view out of the follow band by itself.
  const follow = force || nearBottom();
  list.appendChild(messageNode(item));
  if (follow) list.scrollTop = list.scrollHeight;
  saveDialogs();
  return item;
}

// nearBottom reports whether the chat sits close enough to the bottom that
// streaming text should carry the view down with it; the same 80px band the
// role drawer uses.
function nearBottom() {
  const list = el("messages");
  return list.scrollHeight - list.scrollTop - list.clientHeight < 80;
}

// renderThread redraws the messages of the selected slot. It scrolls down only
// for a deliberate switch: opening a dialog, a new chat, or the startup load.
// A bare redraw must not fight a reader who scrolled up — the periodic refresh
// reaches here through renderRoleStrip, and dragging the view down on every
// tick is exactly the auto-scroll bug. Callers that mean "land at the bottom"
// pass scrollDown.
function renderThread(scrollDown) {
  const list = el("messages");
  list.textContent = "";
  for (const item of thread()) list.appendChild(messageNode(item));
  window.chatWorkflow?.sync();
  window.chatWorkflow?.paintRoles();
  if (scrollDown) list.scrollTop = list.scrollHeight;
}

// paint refreshes the text of one message in place. The streaming view only
// follows the text while the reader is near the bottom, so scrolling up to
// re-read an answer is not fought by every arriving token.
function paint(item) {
  if (item.textNode) {
    item.textNode.data = item.text;
    const list = el("messages");
    if (nearBottom()) list.scrollTop = list.scrollHeight;
    return;
  }
  renderThread();
}

// markError turns a message into the error report of a failed question.
function markError(item, text) {
  item.kind = "error";
  item.text = item.text ? item.text + "\nошибка: " + text : "ошибка: " + text;
  paint(item);
}

// ask sends one question to the main role and streams the answer: the other
// roles receive their work from it as tasks, never from the user directly.
async function ask(prompt, attachments) {
  if (state.busy || !state.main) return;
  setBusy(true);
  touchDialog(prompt);
  // The user's own question drags the view down even from the top of a long
  // thread; the answer that streams in follows only while the reader stays.
  addMessage("user", state.main, prompt, true, attachments);
  const answer = addMessage("answer", state.main, "");
  const access=window.chatWorkflow?.takeAccess();
  if(access?.Image) answer.imageRun=access.Image;
  Object.defineProperty(answer,"streaming",{value:true,writable:true});
  state.abort = new AbortController();
  try {
    const response = await fetch("/api/chat", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Agentum-Token": token },
      // The attachments join the existing chat body as one more field; the
      // prompt stays the field the server has always read.
      body: JSON.stringify({prompt,attachments:attachments?.length?attachments:undefined,Access:access,MCP:window.chatWorkflow?.takeTools()}),
      signal: state.abort.signal,
    });
    if (!response.ok) {
      const data = await response.json().catch(() => ({}));
      throw new Error(data.error || "ошибка " + response.status);
    }
    await readFrames(response.body, (frame) => applyFrame(answer, frame));
  } catch (err) {
    if (err && err.name === "AbortError") {
      answer.text += (answer.text ? "\n" : "") + "(вопрос отменён)";
      paint(answer);
    } else {
      markError(answer, err && err.message ? err.message : String(err));
    }
  } finally {
    answer.streaming=false;
    if(answer.imageRun)window.chatWorkflow?.picture(answer);
    if(answer.kind==="answer")renderChatText(answer.el?.querySelector(".msg-body"),answer.text);
    state.abort = null;
    state.taskID = "";
    setBusy(false);
    saveDialogs();
    refresh();
  }
}

// applyFrame folds one chat frame of the stream into the message.
function applyFrame(item, frame) {
  const data = frame.payload || {};
  switch (frame.event) {
    case "ready":
      state.taskID = data.task || "";
      el("status").textContent = "задача " + (data.task || "");
      break;
    case "delta":
      if (item.afterTool && data.text) {
        item.text += "\n";
        item.afterTool = false;
      }
      item.text += data.text || "";
      paint(item);
      break;
    case "tool":
      item.text += (item.text ? "\n" : "") + "[инструмент] " + (data.name || "");
      item.afterTool = true;
      paint(item);
      break;
    case "done":
      if (data.cancelled) {
        item.text += (item.text ? "\n" : "") + data.cancelled;
        paint(item);
      }
      break;
    case "error":
      markError(item, data.message || "задача не выполнена");
      break;
  }
}

// readFrames reads a Server-Sent Events response body frame by frame.
async function readFrames(body, onFrame) {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  for (;;) {
    const chunk = await reader.read();
    if (chunk.done) break;
    buffer += decoder.decode(chunk.value, { stream: true });
    let gap;
    while ((gap = buffer.indexOf("\n\n")) >= 0) {
      const raw = buffer.slice(0, gap);
      buffer = buffer.slice(gap + 2);
      const frame = parseFrame(raw);
      if (frame) onFrame(frame);
    }
  }
}

// onConfirmation follows the run_command questions carried by the journal:
// a pending one opens the dialog, a closing one takes it down.
function onConfirmation(ev) {
  const data = ev.payload || {};
  const id = data.id || "";
  if (!id) return;
  const found = state.confirmations.findIndex((item) => item.id === id);
  if (data.state === "pending") {
    if (found < 0) {
      state.confirmations.push({ id: id, command: data.command || "" });
      showConfirmation();
    }
    return;
  }
  if (found >= 0) state.confirmations.splice(found, 1);
  showConfirmation();
}

// showConfirmation shows the oldest pending question, if there is one. The
// approve button takes the focus, so the dialog is operable from the keyboard,
// and the composer gets it back when the dialog closes.
function showConfirmation() {
  const current = state.confirmations[0];
  el("modal-status").textContent = "";
  if (!current) {
    const open = !el("modal").classList.contains("hidden");
    el("modal").classList.add("hidden");
    if (open) el("prompt").focus();
    return;
  }
  el("modal-command").textContent = current.command;
  el("modal").classList.remove("hidden");
  el("modal-yes").focus();
}

// answerConfirmation sends the user's answer to the pending question.
async function answerConfirmation(approved) {
  const current = state.confirmations[0];
  if (!current) return;
  el("modal-status").textContent = "отправка…";
  try {
    await api("/api/confirm", { method: "POST", body: { id: current.id, approved: approved } });
    // The closing event comes from the journal; drop the question right away so
    // the dialog does not wait for that round trip.
    const found = state.confirmations.findIndex((item) => item.id === current.id);
    if (found >= 0) state.confirmations.splice(found, 1);
  } catch (err) {
    el("modal-status").textContent = err.message;
  }
  showConfirmation();
}

// onQuestion follows the questions a role put to the user: a pending one opens
// the dialog, a closing one takes it down. The ready answers of the question
// travel with the pending event as a JSON array and become the buttons above
// the answer field.
function onQuestion(ev) {
  const data = ev.payload || {};
  const id = data.id || "";
  if (!id) return;
  const found = state.questions.findIndex((item) => item.id === id);
  if (data.state === "pending") {
    if (found < 0) {
      state.questions.push({ id: id, question: data.question || "", options: parseQuestionOptions(data.options) });
      showQuestion();
    }
    return;
  }
  if (found >= 0) state.questions.splice(found, 1);
  showQuestion();
}

// parseQuestionOptions decodes the ready answers of a question; a broken or
// absent list simply offers no buttons, and the free text stays.
function parseQuestionOptions(raw) {
  if (!raw) return [];
  try {
    const list = JSON.parse(raw);
    if (!Array.isArray(list)) return [];
    return list.map((item) => String(item).trim()).filter(Boolean);
  } catch (_) {
    return [];
  }
}

// renderQuestionOptions draws one button per ready answer: clicking it answers
// the question with exactly that text, like the options of a Cline question.
function renderQuestionOptions(options) {
  const box = el("question-options");
  box.textContent = "";
  box.classList.toggle("hidden", !options.length);
  for (const option of options) {
    const button = node("button", "question-option", option);
    button.type = "button";
    button.title = "ответить: " + option;
    button.addEventListener("click", () => answerQuestion(option));
    box.appendChild(button);
  }
}

// showQuestion shows the oldest pending question, if there is one. The answer
// field takes the focus, so it can be typed into right away, and the composer
// gets the focus back when the dialog closes.
function showQuestion() {
  const current = state.questions[0];
  el("question-status").textContent = "";
  if (!current) {
    const open = !el("question-modal").classList.contains("hidden");
    el("question-modal").classList.add("hidden");
    if (open && !state.confirmations.length) el("prompt").focus();
    return;
  }
  el("question-text").textContent = current.question;
  renderQuestionOptions(current.options || []);
  el("question-modal").classList.remove("hidden");
  el("question-answer").focus();
}

// answerQuestion sends the user's reply to the pending question: the text of
// the field, or the ready answer a button was clicked with.
async function answerQuestion(preset) {
  const current = state.questions[0];
  if (!current) return;
  const typed = el("question-answer").value.trim();
  const answer = typeof preset === "string" ? preset : typed;
  if (!answer) {
    el("question-status").textContent = "введите ответ или выберите вариант";
    return;
  }
  const status = el("question-status");
  status.textContent = "отправка…";
  try {
    await api("/api/answer", { method: "POST", body: { id: current.id, answer: answer } });
    // The closing event comes from the journal; drop the question right away so
    // the dialog does not wait for that round trip.
    const found = state.questions.findIndex((item) => item.id === current.id);
    if (found >= 0) state.questions.splice(found, 1);
    el("question-answer").value = "";
  } catch (err) {
    status.textContent = err.message;
  }
  showQuestion();
}

// connectEvents opens the journal stream, which carries both the events and the
// confirmation questions.
function connectEvents() {
  const url = "/api/events" + (token ? "?token=" + encodeURIComponent(token) : "");
  const source = new EventSource(url);
  // The status line stays silent while the journal is healthy: it speaks only
  // when the stream drops, so a normal run shows nothing here.
  source.addEventListener("open", () => {
    el("conn").textContent = "";
  });
  source.addEventListener("error", () => {
    el("conn").textContent = "журнал: переподключение…";
  });
  source.addEventListener("journal", (message) => {
    let ev;
    try {
      ev = JSON.parse(message.data);
    } catch (_) {
      return;
    }
    pushDrawerEvent(ev);
    if (ev.kind === "command_confirm") onConfirmation(ev);
    if (ev.kind === "user_question") onQuestion(ev);
    if (typeof ev.kind === "string" && ev.kind.indexOf("task_") === 0) refresh();
  });
}

// refresh reloads the state of the run: the header, the role cards, and the
// project strip.
async function refresh() {
  try {
    const [info, rolesView, projectsView] = await Promise.all([
      api("/api/info"),
      api("/api/roles"),
      api("/api/projects"),
    ]);
    renderContour(info);
    renderRoleStrip(rolesView);
    renderProjects(projectsView);
    el("board-open").hidden = !info.foundation;
    window.chatWorkflow?.availability(info.foundation,info.workspace);
  } catch (err) {
    el("conn").textContent = err.message;
  }
}

// ===== Вложения: файлы к сообщению =====
// The composer carries files as data URLs in pendingAttachments; they ride the
// existing chat body as one more field, so the streaming, the journal, and
// every endpoint stay untouched. Plain FileReader and fetch — no libraries.

// MAX_ATTACHMENT_BYTES is 8 MiB, the same limit Caddy enforces on the request
// body (request_body max_size 8MiB), so the client rejects what the server
// would drop anyway. The check weighs the data URL, the whole JSON body grows
// with the base64 overhead and nothing more.
const MAX_ATTACHMENT_BYTES = 6 * 1024 * 1024 - 128;

// TEXT_ATTACHMENT_BYTES keeps the inline text kinds small: up to ~64 KiB of
// source travel in the same attachments array, a bigger file is refused with
// the same clear message as an unsupported type.
const TEXT_ATTACHMENT_BYTES = 64 * 1024;

// MAX_ATTACHMENT_COUNT and MAX_ATTACHMENT_TOTAL are the limits the backend
// enforces on one request: no more than three attachments, and no more than
// 16 MiB across them. The browser cuts them off first, so the user never sees
// the server refuse a pile of files.
const MAX_ATTACHMENT_COUNT = 3;
const MAX_ATTACHMENT_TOTAL = 12 * 1024 * 1024 - 512;

// ATTACH_MIMES are the accepted types: images and small text kinds. The map
// holds the emoji the non-image previews wear.
const ATTACH_MIMES = {
  "application/pdf": "PDF",
  "application/vnd.openxmlformats-officedocument.wordprocessingml.document": "DOCX",
  "application/vnd.oasis.opendocument.text": "ODT",
  "image/png": "🖼", "image/jpeg": "🖼", "image/webp": "🖼", "image/gif": "🖼",
  "text/plain": "📄", "text/markdown": "📄", "application/json": "🧾", "text/csv": "📊",
};

// pendingAttachments holds the files picked for the next message: one entry
// per file — { name, mime, size, data, thumb }, where data is the full
// "data:<mime>;base64,..." and thumb the small copy drawn in the previews.
let pendingAttachments = [];

// attachmentKindOf validates one file by its MIME type: images and the small
// text kinds are accepted, everything else gets a clear Russian refusal.
function attachmentKindOf(mime) {
  if(["PDF","DOCX","ODT"].includes(ATTACH_MIMES[mime]))return "document";
  if (ATTACH_MIMES[mime]) return mime.indexOf("image/") === 0 ? "image" : "text";
  return "";
}

// humanSize formats a byte count the way the file cards read.
function humanSize(bytes) {
  if (bytes < 1024) return bytes + " Б";
  if (bytes < 1024 * 1024) return Math.round(bytes / 1024) + " КБ";
  return (bytes / (1024 * 1024)).toFixed(1) + " МиБ";
}

// readAsDataURL reads one file into its data URL.
function readAsDataURL(file) {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result));
    reader.onerror = () => reject(reader.error || new Error("не удалось прочитать файл"));
    reader.readAsDataURL(file);
  });
}

// shrinkImage re-encodes an image down to fit at most maxPx on its long side,
// so a phone photo becomes a thumbnail the tray and the history can draw. A
// canvas that refuses (a broken image, a tainted context) simply fails the
// promise, and the caller keeps the original data.
function shrinkImage(dataUrl, maxPx) {
  return new Promise((resolve, reject) => {
    const image = new Image();
    image.onload = () => {
      try {
        const scale = Math.min(1, maxPx / Math.max(image.naturalWidth, image.naturalHeight));
        const canvas = document.createElement("canvas");
        canvas.width = Math.max(1, Math.round(image.naturalWidth * scale));
        canvas.height = Math.max(1, Math.round(image.naturalHeight * scale));
        canvas.getContext("2d").drawImage(image, 0, 0, canvas.width, canvas.height);
        resolve(canvas.toDataURL("image/jpeg", 0.8));
      } catch (err) {
        reject(err);
      }
    };
    image.onerror = () => reject(new Error("не удалось открыть изображение"));
    image.src = dataUrl;
  });
}

// addFiles validates the picked files and stages the good ones in the tray.
// Every check runs before anything is sent, so a rejected file never breaks
// the chat: the tray keeps what passed and the status line reports the rest.
async function addFiles(fileList) {
  const status = el("status");
  const notes = [];
  // The tally follows what the tray already holds; a file rejected below is
  // never counted, so only the staged ones weigh against the limits.
  let trayCount = pendingAttachments.length;
  let trayBytes = pendingAttachments.reduce((sum, item) => sum + item.size, 0);
  for (const file of Array.from(fileList || [])) {
    if (file.size > MAX_ATTACHMENT_BYTES) {
      notes.push("«" + file.name + "» превышает лимит 6 МиБ");
      continue;
    }
    const ext = file.name.split(".").at(-1).toLowerCase();
    const known = {pdf:"application/pdf",docx:"application/vnd.openxmlformats-officedocument.wordprocessingml.document",odt:"application/vnd.oasis.opendocument.text",md:"text/markdown",txt:"text/plain",csv:"text/csv",json:"application/json"};
    const mime = Object.hasOwn(known,ext)?known[ext]:file.type||"";
    const kind = attachmentKindOf(mime);
    if (!kind) {
      notes.push(ext==="doc"?"«"+file.name+"»: сохраните старый документ Word как DOCX":"этот тип файла не поддерживается: «" + file.name + "»");
      continue;
    }
    if (kind === "text" && file.size > TEXT_ATTACHMENT_BYTES) {
      notes.push("«" + file.name + "»: текст больше 64 КиБ — не приложен");
      continue;
    }
    if (trayCount >= MAX_ATTACHMENT_COUNT) {
      notes.push("«" + file.name + "»: можно приложить не больше 3 файлов");
      continue;
    }
    if (trayBytes + file.size > MAX_ATTACHMENT_TOTAL) {
      notes.push("«" + file.name + "»: суммарно можно приложить до 12 МиБ");
      continue;
    }
    try {
      const source = file.type===mime?file:new Blob([file],{type:mime});
      const data = await readAsDataURL(source);
      let thumb = "";
      if (kind === "image") {
        thumb = await shrinkImage(data, 64).catch(() => data);
      }
      pendingAttachments.push({ name: file.name, mime: mime, size: file.size, data: data, thumb: thumb });
      trayCount += 1;
      trayBytes += file.size;
    } catch (err) {
      notes.push("«" + file.name + "»: " + (err && err.message ? err.message : "ошибка чтения"));
    }
  }
  renderTray();
  updateSendButton();
  if (notes.length) status.textContent = notes.join("; ");
}

// clearTray empties the staged attachments and redraws the tray.
function clearTray() {
  pendingAttachments = [];
  renderTray();
  updateSendButton();
}

// attachmentStrip draws one row of attachment previews, the same look the
// tray and the history share: a thumbnail or a type icon, the name, and the
// size. withRemove adds the cross that drops the file from the tray.
function attachmentStrip(items, withRemove, onRemove) {
  const strip = node("div", "attach-strip");
  for (const item of items) {
    const chip = node("span", "attach-chip" + (item.mime.indexOf("image/") === 0 ? " image" : ""));
    if (item.mime.indexOf("image/") === 0) {
      // The thumbnail is the small copy when one exists; the full data URL is
      // the fallback for images a canvas refused.
      const img = node("img", "attach-thumb");
      if(item.thumb||item.data)img.src = item.thumb || item.data;
      else {chip.appendChild(node("span","attach-icon","▧"))}
      img.alt = item.name;
      img.title = item.name;
      if(item.thumb||item.data)chip.appendChild(img);
    } else {
      chip.appendChild(node("span", "attach-icon", ATTACH_MIMES[item.mime] || "📎"));
    }
    chip.appendChild(node("span", "attach-name", item.name));
    chip.appendChild(node("span", "attach-size muted", humanSize(item.size)));
    if (withRemove) {
      const cross = node("button", "attach-x", "×");
      cross.type = "button";
      cross.title = "убрать вложение";
      cross.addEventListener("click", () => onRemove(item));
      chip.appendChild(cross);
    }
    strip.appendChild(chip);
  }
  return strip;
}

// renderTray redraws the preview row above the composer; an empty tray keeps
// the row hidden, so the input area never grows on its own.
function renderTray() {
  const tray = el("attach-tray");
  tray.textContent = "";
  tray.classList.toggle("hidden", !pendingAttachments.length);
  if (!pendingAttachments.length) return;
  tray.appendChild(attachmentStrip(pendingAttachments, true, (item) => {
    const at = pendingAttachments.indexOf(item);
    if (at >= 0) pendingAttachments.splice(at, 1);
    renderTray();
    updateSendButton();
  }));
}

// readTray turns the staged files into the wire shape of the attachments:
// { name, mime, size, data } with data as "data:<mime>;base64,...". The small
// thumbnail copy stays a UI-only field and does not travel.
function readTray() {
  return pendingAttachments.map((item) => ({ name: item.name, mime: item.mime, size: item.size, data: item.data }));
}

// wireAttachments connects the three ways files reach the composer: the
// paperclip button, the drop onto the chat, and the paste of an image.
function wireAttachments() {
  const chat = document.querySelector(".chat");
  const hint = el("drop-hint");
  let dragDepth = 0;
  el("attach").addEventListener("click", () => el("attach-input").click());
  el("attach-input").addEventListener("change", () => {
    addFiles(el("attach-input").files);
    // The same file must be pickable twice in a row.
    el("attach-input").value = "";
  });
  // The drop covers the whole chat column; the counter keeps the highlight on
  // while the cursor travels over children that re-raise dragleave.
  chat.addEventListener("dragenter", (event) => {
    if (!event.dataTransfer || Array.prototype.indexOf.call(event.dataTransfer.types, "Files") < 0) return;
    event.preventDefault();
    dragDepth += 1;
    hint.classList.remove("hidden");
    chat.classList.add("dragover");
  });
  chat.addEventListener("dragover", (event) => {
    if (!event.dataTransfer || Array.prototype.indexOf.call(event.dataTransfer.types, "Files") < 0) return;
    event.preventDefault();
  });
  chat.addEventListener("dragleave", () => {
    dragDepth = Math.max(0, dragDepth - 1);
    if (!dragDepth) {
      hint.classList.add("hidden");
      chat.classList.remove("dragover");
    }
  });
  chat.addEventListener("drop", (event) => {
    event.preventDefault();
    dragDepth = 0;
    hint.classList.add("hidden");
    chat.classList.remove("dragover");
    if (event.dataTransfer && event.dataTransfer.files.length) addFiles(event.dataTransfer.files);
  });
  // The paste grabs images out of the clipboard; typed text is left alone.
  document.addEventListener("paste", (event) => {
    const items = (event.clipboardData && event.clipboardData.items) || [];
    const files = [];
    for (const item of items) {
      if (item.kind !== "file") continue;
      const file = item.getAsFile();
      if (file) files.push(file);
    }
    if (!files.length) return;
    event.preventDefault();
    addFiles(files);
  });
}

// submitPrompt sends the text of the composer with the staged attachments.
function submitPrompt() {
  const input = el("prompt");
  const text = input.value.trim();
  const attachments = readTray();
  // The tray counts as something to send, like the text does.
  if ((!text && !attachments.length) || state.busy) return;
  if(window.chatWorkflow?.submit(text,attachments))return;
  // The safety net: files dropped or pasted in one tick may have slipped past
  // the checks of addFiles, so the limits are weighed once more before the
  // request — the server never has to refuse the pile itself.
  const totalBytes = attachments.reduce((sum, item) => sum + item.size, 0);
  if (attachments.length > MAX_ATTACHMENT_COUNT || totalBytes > MAX_ATTACHMENT_TOTAL) {
    clearTray();
    el("status").textContent = attachments.length > MAX_ATTACHMENT_COUNT
      ? "не больше 3 вложений в одном сообщении — уберите лишние из лотка"
      : "суммарно до 12 МиБ в одном сообщении — уберите часть из лотка";
    return;
  }
  input.value = "";
  clearTray();
  ask(text, attachments);
}

// updateSendButton paints the single composer button: it sends the prompt and
// glows blue while there is something to send; while a question streams it
// becomes the stop button, so the cancel never needs a second control.
function updateSendButton() {
  const btn = el("send");
  if (!btn) return;
  if (state.busy) {
    btn.textContent = "■";
    btn.className = "send-btn stop";
    btn.title = "Отменить ответ";
    btn.setAttribute("aria-label", "Отменить ответ");
    btn.disabled = false;
    return;
  }
  const text = (el("prompt").value || "").trim();
  // Attached files count as something to send, like the typed text does.
  const hasContent = Boolean(text) || Boolean(el("attach-tray").children.length);
  btn.textContent = "↑";
  btn.className = "send-btn" + (hasContent ? " active" : "");
  btn.title = hasContent ? "Отправить" : "Отправить (нет текста)";
  btn.setAttribute("aria-label", "Отправить");
  btn.disabled = !hasContent;
}

// initAutoApprove wires the auto-approval bolt left of the send button: it
// shows the server state of the switch, toggles it on click, and says the
// new state in the composer status. While the switch is on, run_command
// runs without the confirm dialog.
async function initAutoApprove() {
  const btn = el("auto-approve");
  if (!btn) return;
  const paint = (data) => {
    const on = !!data.auto;
    btn.classList.toggle("active", on);
    btn.setAttribute("aria-pressed", on ? "true" : "false");
    btn.title = "Автоподтверждение команд: " +
      (on ? "включено — команды выполняются без вопросов" : "выключено — каждая команда спрашивает");
    if (data.available === false) {
      btn.disabled = true;
      btn.title = "Автоподтверждение недоступно в этом запуске";
    }
  };
  try {
    paint(await api("/api/approve"));
  } catch (err) {
    btn.disabled = true;
  }
  btn.addEventListener("click", async () => {
    const next = !btn.classList.contains("active");
    try {
      const data = await api("/api/approve", { method: "POST", body: { auto: next } });
      paint(data);
      const status = el("status");
      if (status) {
        status.textContent = data.auto
          ? "автоподтверждение: включено — команды выполняются без вопросов"
          : "автоподтверждение: выключено";
      }
    } catch (err) {
      const status = el("status");
      if (status) status.textContent = err.message;
    }
  });
}

// init wires the interface to the API.
function init() {
  if (!token) {
    el("conn").textContent = "нет токена сессии: откройте ссылку, напечатанную в терминале";
  }
  // The display preference applies at startup, so a saved scale or font is
  // in place before the first paint of the chat; a failed fetch simply keeps
  // the shipped look.
  api("/api/appearance").then(applyAppearance).catch(() => {});
  el("composer").addEventListener("submit", (event) => {
    event.preventDefault();
    // The same button sends the prompt, or stops the answer in flight.
    if (state.busy) cancelRun();
    else submitPrompt();
  });
  wireAttachments();
  el("prompt").addEventListener("input", updateSendButton);
  el("prompt").addEventListener("keydown", (event) => {
    if (event.key === "Enter" && !event.shiftKey && !event.isComposing) {
      event.preventDefault();
      submitPrompt();
    }
  });
  for (const button of el("contour-switch").querySelectorAll(".contour-opt")) {
    button.addEventListener("click", () => switchContour(button.dataset.contour));
  }
  el("side-new").addEventListener("click", () => { newDialog(true); applyDialogTeam(); });
  el("side-collapse").addEventListener("click", () => { state.collapsed = true; saveDialogs(); renderDialogs(); });
  el("side-open").addEventListener("click", () => { state.collapsed = false; saveDialogs(); renderDialogs(); });
  // The right-click menu closes on the next click, Escape, resize, or scroll
  // of the dialog list; the menu buttons stop their own clicks, so they are
  // not caught here.
  document.addEventListener("click", hideCtxMenu);
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape") hideCtxMenu();
  });
  window.addEventListener("resize", hideCtxMenu);
  el("dialogs").addEventListener("scroll", hideCtxMenu);
  el("role-save").addEventListener("click", () => persistRoleEdit(false));
  el("role-modal").addEventListener("input",queueRoleAutosave);
  el("role-modal").addEventListener("change",queueRoleAutosave);
  el("role-delete").addEventListener("click", () => {
    clearTimeout(roleAutosaveTimer);
    roleAutosaveTimer=0;
    if (!roleLibMode) { deleteRole(); return; }
    if (roleLibEdit >= 0) {
      el("role-modal").classList.add("hidden");
      deleteLibraryRole(roleLibEdit);
    }
  });
  el("role-back").addEventListener("click", backFromRoleEditor);
  wireGrip("role-system-grip", "role-system");
  el("role-picker-new").addEventListener("click", () => {
    closeRolePicker();
    openRoleEditor(-1, true);
  });
  el("drawer-close").addEventListener("click", closeRoleDrawer);
  wireDrawerResize();
  el("drawer-model-btn").addEventListener("click", () => {
    if (state.drawerRole) openRoleModel(state.drawerRole);
  });
  el("model-apply").addEventListener("click", applyRoleModel);
  el("model-fetch").addEventListener("click", fetchProviderModels);
  // The event object must not ride into openSettings as the tab name: a
  // listener passed straight through would set the active tab to the event.
  el("settings-open").addEventListener("click", () => openSettings());
  el("tab-providers").addEventListener("click", () => { settingsTab = "form"; syncTabs(); });
  el("tab-network").addEventListener("click", () => { settingsTab = "network"; syncTabs(); });
  el("tab-roles").addEventListener("click", () => { settingsTab = "roles"; syncTabs(); });
  el("tab-economy").addEventListener("click", () => { settingsTab = "economy"; syncTabs(); });
  el("tab-notify").addEventListener("click", () => { settingsTab = "notify"; syncTabs(); });
  el("tab-appearance").addEventListener("click", () => { settingsTab = "appearance"; syncTabs(); });
  el("tab-json").addEventListener("click", () => { settingsTab = "json"; syncTabs(); });
  el("notify-enabled").addEventListener("change", saveNotifyConfig);
  el("role-add").addEventListener("click", () => {
    if (state.rolesReadOnly) {
      el("roles-status").textContent = "роли задаёт спецификация проекта: карточки только для чтения";
      return;
    }
    closeSettings();
    openRoleEditor(-1);
  });
  el("provider-add").addEventListener("click", openProviderAdd);
  el("provider-kind").addEventListener("change", () => fillVendorSelect(el("provider-kind").value));
  el("provider-modal-add").addEventListener("click", confirmProviderAdd);
  el("provider-edit-done").addEventListener("click", closeProviderEdit);
  el("provider-edit-remove").addEventListener("click", () => {
    if (providerEditIndex >= 0 && providerEditIndex < settingsDoc.providers.length) {
      settingsDoc.providers.splice(providerEditIndex, 1);
    }
    closeProviderEdit();
  });
  el("settings-save").addEventListener("click", () => saveSettings(false));
  el("settings-save-apply").addEventListener("click", () => saveSettings(true));
  el("provider-edit-body").addEventListener("input",()=>settingsAutosave("form"));
  el("provider-edit-body").addEventListener("change",()=>settingsAutosave("form"));
  el("settings-text").addEventListener("input",()=>settingsAutosave("json"));
  el("settings-close").addEventListener("click", closeSettings);
  el("modal-yes").addEventListener("click", () => answerConfirmation(true));
  el("question-send").addEventListener("click", () => answerQuestion());
  el("question-answer").addEventListener("keydown", (event) => {
    if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      answerQuestion();
    }
  });
  el("project-browse").addEventListener("click", pickProjectFolder);
  el("project-add-confirm").addEventListener("click", addProjectFolder);
  el("project-path").addEventListener("keydown", (event) => {
    if (event.key === "Enter") {
      event.preventDefault();
      addProjectFolder();
    }
  });
  // Every dialog closes the same way: its corner cross or the Escape key.
  wireDialogDismiss();
  initDialogs();
  initAutoApprove();
  connectEvents();
  refresh();
  setInterval(refresh, 3000);
}

// parseFrame turns one raw SSE frame into an event name and a JSON payload.
function parseFrame(raw) {
  let event = "message";
  const data = [];
  for (const line of raw.split("\n")) {
    if (line.charAt(0) === ":") continue; // a comment keeps the stream alive
    if (line.indexOf("event:") === 0) event = line.slice(6).trim();
    else if (line.indexOf("data:") === 0) data.push(line.slice(5).trim());
  }
  if (!data.length) return null;
  let payload = {};
  try {
    payload = JSON.parse(data.join("\n"));
  } catch (_) {
    payload = { text: data.join("\n") };
  }
  return { event: event, payload: payload };
}

// cancelRun stops the question that is running, or every task when its
// identifier is not known yet.
async function cancelRun() {
  try {
    await api("/api/cancel", { method: "POST", body: { id: state.taskID || "" } });
    if (state.abort) state.abort.abort();
    el("status").textContent = "отмена отправлена";
  } catch (err) {
    el("status").textContent = err.message;
  }
}

// setBusy locks the composer while a question streams; the send button turns
// into the stop button, so cancelRun stays reachable.
function setBusy(value) {
  state.busy = value;
  if (!value) el("status").textContent = "";
  updateSendButton();
}

init();
