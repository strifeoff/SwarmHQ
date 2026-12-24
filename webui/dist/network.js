"use strict";

// Live telemetry is refreshed separately from the form. Never overwrite an
// unsaved model selection or a freshly entered secret when a poll completes.
let netGeneration = 0;
let netTimer = 0;
let netConfig = null;
const netRules = ["enabled", "roleTools", "autoModel", "autoNode", "parallel", "reassign", "verify"];
const netField = name => el("net-" + name);

function networkModels(data) {
  return (data.nodes || []).filter(n => n.online && !n.paused)
    .flatMap(n => (n.models || []).map(m => n.id + "/" + m.id));
}

async function addNetworkProvider(list) {
  try {
    const data = await api("/api/network");
    if (["client", "mixed"].includes(data.config.mode)) {
      list.push({ name: "Network", network: true, models: networkModels(data) });
    }
  } catch (_) { /* local providers remain usable offline */ }
}

function stopNetworkView() {
  netGeneration++;
  clearTimeout(netTimer);
  netField("client-key").value = "";
  netField("node-key").value = "";
  netConfig = null;
}

function netLayout() {
  const mode = netField("mode").value;
  const host = ["mixed", "node"].includes(mode);
  const client = ["mixed", "client"].includes(mode);
  const show = (name, visible) => netField(name).classList.toggle("hidden", !visible);
  show("host", host);
  show("client", client);
  show("client-field", client);
  show("node-field", host);
  show("intro", mode === "local");
  show("connection", mode !== "local");
  show("rules", netField("enabled").checked);
  netField("max").disabled = !netField("parallel").checked;
}

function netCheck(parent, label, checked) {
  const box = node("label", "net-check");
  const input = node("input");
  input.type = "checkbox";
  input.checked = !!checked;
  box.append(input, document.createTextNode(label));
  parent.appendChild(box);
  return input;
}

function drawShares(items, selected) {
  const selectedIDs = new Set(selected.map(m => m.id));
  const models = new Map(items.map(m => [m.id, m]));
  for (const m of selected) models.set(m.id, m);
  const list = netField("shares");
  list.replaceChildren();
  for (const model of models.values()) {
    const box = node("div", "net-share");
    const enabled = netCheck(box, model.id, selectedIDs.has(model.id));
    const details = node("div", "net-grid");
    const tools = netCheck(details, "Вызовы функций", model.tools);
    const vision = netCheck(details, "Изображения", model.vision);
    const field = (label, type, value) => {
      const row = node("label", "field");
      const input = node("input");
      input.type = type;
      input.value = value || "";
      if (type === "number") { input.min = "0"; input.max = "10000000"; }
      else input.maxLength = 100;
      row.append(node("span", "field-label", label), input);
      details.appendChild(row);
      return input;
    };
    const specialty = field("Специализация", "text", model.specialty);
    const context = field("Контекст в токенах", "number", model.context);
    box.appendChild(details);
    const toggle = () => details.classList.toggle("hidden", !enabled.checked);
    enabled.onchange = toggle;
    toggle();
    box.readShare = () => enabled.checked ? {
      ...model, tools: tools.checked, vision: vision.checked, context: Number(context.value),
      specialty: specialty.value.trim()
    } : null;
    list.appendChild(box);
  }
}

function readShares() {
  return [...netField("shares").children].map(box => box.readShare()).filter(Boolean);
}

function netRead() {
  const routing = { ...netConfig.routing, pins: { ...netConfig.routing.pins } };
  for (const k of netRules) routing[k] = netField(k).checked;
  routing.max = Number(netField("max").value);
  routing.preference = netField("preference").value;
  for (const input of netField("pins").querySelectorAll("input")) routing.pins[input.value] = input.checked;
  return {
    ...netConfig, routing, shares: readShares(),
    mode: netField("mode").value, url: netField("url").value.trim(),
    device: netField("device").value, limit: Number(netField("limit").value),
    localFirst: netField("first").checked, clientKey: netField("client-key").value,
    shareMetrics: netField("share-metrics").checked,
    keepRam: Number(netField("ram").value), keepVram: Number(netField("vram").value),
    maxCpu: Number(netField("cpu").value), maxTemp: Number(netField("temp").value),
    nodeKey: netField("node-key").value
  };
}

function fillNetwork(data) {
  netConfig = data.config;
  const c = netConfig;
  for (const k of ["mode", "url", "device", "limit"]) netField(k).value = c[k];
  netField("first").checked = c.localFirst;
  netField("share-metrics").checked = !!c.shareMetrics;
  netField("ram").value = c.keepRam || 0;
  netField("vram").value = c.keepVram || 0;
  netField("cpu").value = c.maxCpu || 0;
  netField("temp").value = c.maxTemp || 0;
  for (const k of netRules) netField(k).checked = c.routing[k];
  netField("max").value = c.routing.max || 4;
  netField("preference").value = c.routing.preference || "баланс";
  netField("client-key").placeholder = data.hasClient ? "Ключ сохранён" : "ag_client_…";
  netField("node-key").placeholder = data.hasNode ? "Ключ сохранён" : "ag_node_…";
  netField("pins").replaceChildren();
  for (const role of state.roles.filter(r => !r.main && r.name !== state.main)) {
    const input = netCheck(netField("pins"), role.name + " · " + role.model, c.routing.pins?.[role.name]);
    input.value = role.name;
  }
  netField("found").textContent = "";
  drawShares([], c.shares || []);
  netLayout();
}

function netRow(parent, name, detail, note, status) {
  const line = node("div", "net-row");
  const summary = node("div");
  summary.append(node("strong", null, name), node("div", "muted", detail));
  line.append(summary, node("span", status, note));
  parent.appendChild(line);
}

function netLive(data, tasks) {
  const me = data.self;
  netField("status").textContent = data.status + (me.id ? " · " + me.id : "");
  netField("problem").textContent = [data.error, data.clientError].filter(Boolean).join(" · ");
  netField("pause").classList.toggle("hidden", !["node","mixed"].includes(data.config.mode));
  netField("pause").textContent = data.config.paused ? "Возобновить" : "Приостановить";
  netField("metrics").textContent = me.id ?
    "Активно " + me.busy + "/" + me.limit + " · Выполнено " + me.completed + " · Токенов " + me.tokens +
    " · " + me.tokensPerSecond.toFixed(1) + " ток/с · " + me.rttMs + " мс" : "";
  const nodes = netField("nodes");
  nodes.replaceChildren();
  for (const n of data.nodes || []) {
    const ready = n.online && !n.paused && n.models?.length;
    const label = !n.online ? "Нет связи" : n.paused ? "Пауза" : !ready ? "Нет моделей" :
      n.busy + "/" + n.limit + " · " + n.tokensPerSecond.toFixed(1) + " ток/с · " + n.rttMs + " мс";
    netRow(nodes, n.name + " · " + n.id, (n.models || []).map(m => m.id).join(", "), label, ready ? "net-good" : "muted");
  }
  if (!nodes.children.length) nodes.appendChild(node("div", "muted", "Нет доступных узлов. Проверьте подключение и группу ключа."));
  const jobs = netField("tasks");
  jobs.replaceChildren();
  const labels = {running:"В работе", done:"Готово", failed:"Ошибка", cancelled:"Отменено"};
  for (const t of tasks.filter(x => x.source === "model").slice(-12).reverse()) {
    netRow(jobs, t.id + " · " + t.role, t.model || "Модель роли", labels[t.state] || t.state,
      t.state === "done" ? "net-good" : "muted");
  }
  if (!jobs.children.length) jobs.appendChild(node("div", "muted", "Прораб ещё не делегировал задачи в этом сеансе."));
}

function openNetwork() {
  stopNetworkView();
  const generation = netGeneration;
  netField("status").textContent = "Проверка…";
  netField("problem").textContent = "";
  el("settings-modal-status").textContent = "";
  async function refresh() {
    try {
      const [data, work] = await Promise.all([api("/api/network"), api("/api/slots")]);
      if (generation !== netGeneration) return;
      if (!netConfig) fillNetwork(data);
      netLive(data, work.tasks || []);
    } catch (e) {
      if (generation !== netGeneration) return;
      netField("problem").textContent = e.message;
    }
    netTimer = setTimeout(refresh, 4000);
  }
  refresh();
}

async function saveNetwork(test) {
  const status = el("settings-modal-status");
  if (!netConfig) return;
  const config = netRead();
  const generation = netGeneration;
  status.textContent = test ? "Проверка…" : "Сохранение…";
  try {
    await api("/api/network" + (test ? "/test" : ""), {method:"POST", body:config});
    if (generation !== netGeneration) return;
    if (!test) openNetwork();
    status.textContent = test ? "Сервер и ключи проверены" : "Настройки сети применены";
  } catch (err) {
    if (generation === netGeneration) status.textContent = err.message;
  }
}

let netAutosave=0;
let netWrites=Promise.resolve();
function queueNetworkSave(){
  if(!netConfig)return;
  clearTimeout(netAutosave);
  const config=netRead();
  const generation=netGeneration;
  netAutosave=setTimeout(()=>{
    netWrites=netWrites.then(async()=>{
      try{
        await api("/api/network",{method:"POST",body:config});
        if(generation!==netGeneration)return;
        const {clientKey,nodeKey,...applied}=config;
        netConfig={...netConfig,...applied};
        for(const [field,key] of [["client-key",clientKey],["node-key",nodeKey]]){
          const input=netField(field);
          if(key&&input.value===key){input.value="";input.placeholder="Ключ сохранён"}
        }
        el("settings-modal-status").textContent="Настройки сети сохранены и применены";
      }catch(e){if(generation===netGeneration)el("settings-modal-status").textContent=e.message}
    });
  },650);
}
el("pane-network").addEventListener("input",event=>{
  if(!["INPUT","SELECT","TEXTAREA"].includes(event.target.tagName))return;
  queueNetworkSave();
});

netField("mode").onchange = netLayout;
netField("enabled").onchange = netLayout;
netField("parallel").onchange = netLayout;
netField("test").onclick = () => saveNetwork(true);
netField("discover").onclick = async () => {
  const generation = netGeneration;
  netField("found").textContent = "Поиск моделей…";
  try {
    const data = await api("/api/network/discover");
    if (generation !== netGeneration) return;
    drawShares(data.models || [], readShares());
    netField("found").textContent = [data.models?.length || data.notes?.length ? "Найдено " + (data.models?.length || 0) : "Нет локальных провайдеров. Укажите адрес 127.0.0.1 в разделе провайдеров и перезапустите Agentum.", ...(data.notes || [])].join(" · ");
  } catch (e) { netField("found").textContent = e.message; }
};
netField("pause").onclick = async () => {
  if (!netConfig) return;
  const paused = !netConfig.paused;
  try {
    await api("/api/network", {method:"POST", body:{...netConfig, paused}});
    netConfig.paused = paused;
    netField("pause").textContent = paused ? "Возобновить" : "Приостановить";
  } catch (err) { netField("problem").textContent = err.message; }
};
