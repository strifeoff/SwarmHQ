"use strict";

const defaultRoleLimits = {
  autoContext: true, contextSize: 500000, threshold: 80, compress: true,
  keepFacts: true, unlimited: true, taskTokens: 0, sessionTokens: 0,
  detectRepeats: true, stopStalled: true, maxErrors: 3,
  firstTokenSec:300, idleSec:180, maxRunSec:0, retries:3,checkMinutes:5
};
const tokenFormat = new Intl.NumberFormat("ru-RU");
const tokenCount = n => tokenFormat.format(n || 0);
const budgetText = n => n ? tokenCount(n) : "∞";
const limitField = key => el("limit-" + key);

function fillRoleLimits(draft, live) {
  const values = { ...defaultRoleLimits, ...draft.limits };
  const serverSize = live?.contextSource === "server" && live.contextModel === draft.model ? live.contextLimit : 0;
  el("limits-model").textContent = "Модель · " + (draft.model || "по умолчанию") + "  ·  Для смены удерживайте карточку роли";
  for (const [key, value] of Object.entries(values)) {
    const field = limitField(key);
    if (!field) continue;
    if (typeof value === "boolean") field.checked = value;
    else field.value = value || (["maxRunSec","retries","checkMinutes"].includes(key) ? "0" : "");
  }
  function sync() {
    const auto = limitField("autoContext").checked;
    el("limit-size-title").textContent = auto ? "Запасной размер" : "Размер контекста";
    el("limit-source").textContent = auto
      ? (serverSize ? "Сервер сообщил " + tokenCount(serverSize) + " токенов."
          : "Пока нет данных от сервера. Проверьте запасной размер в настройках модели.")
      : "Укажите доступный размер окна в токенах.";
    limitField("threshold").disabled = limitField("keepFacts").disabled = !limitField("compress").checked;
    const unlimited = limitField("unlimited").checked;
    for (const key of ["taskTokens", "sessionTokens"]) {
      const field = limitField(key);
      if (unlimited && !field.disabled) {
        field.dataset.saved = field.value;
        field.value = "";
      } else if (!unlimited && field.disabled) {
        field.value = field.dataset.saved || "";
      }
      field.disabled = unlimited;
    }
  }
  for (const key of ["taskTokens", "sessionTokens"]) limitField(key).disabled = false;
  for (const key of ["autoContext","compress","unlimited"]) limitField(key).onchange = sync;
  sync();
}

function readRoleLimits(draft) {
  const limits = {};
  for (const [key, value] of Object.entries(defaultRoleLimits)) {
    const field = limitField(key);
    if (!field.reportValidity()) return false;
    if (typeof value === "boolean") limits[key] = field.checked;
    else limits[key] = Number(field.disabled && key.endsWith("Tokens") ? field.dataset.saved || 0 : field.value);
  }
  if (!limits.unlimited && !limits.taskTokens && !limits.sessionTokens) {
    el("role-status").textContent = "Задайте хотя бы один лимит или выберите «Без ограничений».";
    limitField("taskTokens").focus();
    return false;
  }
  draft.limits = limits;
  return true;
}

function roleCounters(role, full) {
  const box = node("span", "role-counters" + (full ? " detailed" : ""));
  const row = (title, text) => {
    const line = node("span", "counter-line");
    line.append(node("span", "muted", title), node("span", null, text));
    box.appendChild(line);
    return line;
  };
  if (role.contextLimit) {
    const n = role.contextUsed || 0;
    const percent = n * 100 / role.contextLimit;
    const ratio = percent.toLocaleString("ru-RU", {minimumFractionDigits:1, maximumFractionDigits:1}) + "%";
    const source = {server:"по данным сервера", manual:"задан вручную", fallback:"запасной размер, сервер не сообщил окно"}[role.contextSource];
    const label = row("Контекст", tokenCount(n) + " / " + tokenCount(role.contextLimit));
    label.title = "Оценка последнего запроса и ответа. Размер окна " + source;
    const track = node("span", "token-track");
    const bar = node("progress", percent >= (role.limits?.threshold || 80) ? "hot" : "");
    bar.max = role.contextLimit;
    bar.value = Math.min(n, role.contextLimit);
    bar.setAttribute("aria-label", "Заполнение контекста");
    track.append(bar, node("span", null, ratio));
    box.appendChild(track);
    if (full) {
      box.appendChild(node("span", "muted", "Окно · " + source + (role.compressed ? " · история сжата" : "")));
      if (role.contextModel && role.contextModel !== role.model) row("Исполнитель", role.contextModel);
    }
  }
  row("Расход", (role.estimated?'≈ ':'')+tokenCount(role.spent) + " / " + budgetText(role.budget)).title = "Расход обычного чата и этапов этого диалога";
  if (full) row(role.stageStatus?"За этап":"За задачу", tokenCount(role.taskSpent) + " / " + budgetText(role.limits?.unlimited ? 0 : role.limits?.taskTokens));
  const status = role.stageStatus || (role.busy ? "Работает · " + role.running : role.status === "offline" ? "Нет связи" : role.status === "steady" ? "Нет в списке моделей" : "Ожидает");
  if (full && role.statusNote) box.appendChild(node("span", "muted", role.statusNote));
  if(role.speed)row("Скорость",role.speed).title="Оценка выхода за последние 10 секунд, без токенов запроса";
  row("Статус", status).classList.toggle("running", !!role.busy);
  return box;
}
