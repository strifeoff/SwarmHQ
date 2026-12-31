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
  clearPairing();
  clearTimeout(netTimer);
  netField("client-key").value = "";
  netField("node-key").value = "";
  netConfig = null;
  cloudView = null;
}

let pairTimer, pairDeadline=0, pairHasKeys=false, pairGeneration=0, pairList="", pairNext=0;
function pairNote(text, bad=false){
  const n=netField("pair-note");n.textContent=text;n.classList.toggle("error",bad);
}
function removeCode(){
  clearInterval(pairTimer);pairDeadline=0;
  netField("invitation").hidden=true;
  netField("code").textContent="";
}
function clearPairing(){
  removeCode();pairGeneration++;pairNext=0;pairList="";pairHasKeys=false;
  netField("join-code").value="";
  netField("identity").textContent="";
  netField("members").replaceChildren();
  netField("client-options").replaceChildren();
  netField("owner").hidden=true;netField("join-form").hidden=false;pairNote("");
}
function fillPairing(data){
  pairHasKeys=data.hasClient||data.hasNode||!!data.pairedId;
  netField("join-form").open=!pairHasKeys;
  netField("join-url").value=data.config.url||"https://static-page.ru";
  netField("join-name").value=data.config.device||"";
  netField("manual").hidden=!!data.pairedId;
  netField("url").readOnly=!!data.pairedId;
  netField("identity").textContent=data.pairedId||"";
  for(const opt of netField("mode").options){
    opt.disabled=!!data.pairedId && ((["client","mixed"].includes(opt.value)&&!data.hasClient)||(["node","mixed"].includes(opt.value)&&!data.hasNode));
  }
}
function pairCall(op,body={}){
  return api("/api/network/pair/"+op,{method:"POST",body});
}
async function refreshPairing(generation,force=false){
  if(!force&&Date.now()<pairNext)return;
  pairNext=Date.now()+(pairDeadline?3500:12000);
  const seq=++pairGeneration,code=netField("code").textContent;
  try{
    const info=await pairCall("list",{code});
    if(generation!==netGeneration||seq!==pairGeneration)return;
    netField("identity").textContent=(info.owner?"Владелец · ":"ID · ")+info.id;
    netField("owner").hidden=!info.owner;
    netField("join-form").hidden=!!info.owner;
    if(code&&code===netField("code").textContent&&!info.seconds){removeCode();pairNote("Код использован или больше не действует.")}
    const stamp=JSON.stringify(info.devices||[]);
    if(stamp===pairList)return;
    pairList=stamp;
    const members=netField("members"),choices=netField("client-options");
    members.replaceChildren();choices.replaceChildren();
    for(const device of info.devices||[]){
      if(device.client){
        const option=node("option");option.value=device.id;option.label=device.name||device.id;choices.append(option);
      }
      if(!info.owner)continue;
      const title=device.name?device.name+" · "+device.id:device.id;
      const row=node("div","net-row"),label=node("div");
      const mode=device.node?(device.client?"Смешанный":"Узел"):"Клиент";
      label.append(node("strong","",title),node("div","muted",mode+(device.id===info.id?" · Этот ПК":"")));
      row.append(label);
      if(device.paired&&device.id!==info.id){
        const revoke=node("button","ghost","Отозвать");revoke.type="button";
        revoke.onclick=async()=>{
          if(!await confirmDialog("Устройство "+title+" потеряет доступ к этой сети. Для повторного входа потребуется новый код.","Отозвать доступ?"))return;
          if(generation===netGeneration)pairAction("revoke",{id:device.id});
        };
        row.append(revoke);
      }
      members.append(row);
    }
  }catch(e){
    if(generation===netGeneration&&seq===pairGeneration){
      netField("owner").hidden=true;
      netField("identity").textContent=e.message;
    }
  }
}
async function pairAction(op,body){
  const generation=netGeneration,pane=el("pane-network");
  pane.inert=true;pairGeneration++;
  try{
    if(op==="join")clearTimeout(netAutosave);
    await netWrites;
    if(generation!==netGeneration)return;
    const info=await pairCall(op,body);
    if(generation!==netGeneration)return;
    if(op==="join"){
      openNetwork();
      pairNote("Подключено · "+info.id+(body.mode==="client"?"":". Выберите модели в «Мои ресурсы»."));
      return;
    }
    if(op==="invite"){
      removeCode();
      netField("code").textContent=info.code;
      netField("invitation").hidden=false;
      pairDeadline=Date.now()+info.seconds*1000;
      const tick=()=>{
        const s=Math.ceil((pairDeadline-Date.now())/1000);
        if(s<=0){removeCode();pairNote("Срок действия кода истёк.");return}
        netField("expires").textContent=({node:"Узел",client:"Клиент",mixed:"Узел и клиент"}[body.mode])+" · "+Math.floor(s/60)+":"+String(s%60).padStart(2,"0");
      };
      tick();pairTimer=setInterval(tick,1000);pairNote("");
    }else if(op==="cancel"){removeCode();pairNote("Код отменён.")}
    else pairNote("Доступ отозван.");
    await refreshPairing(generation,true);
  }catch(e){if(generation===netGeneration)pairNote(e.message,true)}
  finally{pane.inert=false}
}
netField("join").onclick=async()=>{
  if(!netConfig)return;
  const generation=netGeneration,body={replace:pairHasKeys,url:netField("join-url").value.trim(),mode:netField("join-mode").value,
    name:netField("join-name").value.trim(),code:netField("join-code").value.trim()};
  if(body.replace&&!await confirmDialog("Заменить текущее подключение к сети? На этом ПК прежние ключи сети и выбор ресурсов будут заменены. Доступ старого устройства на Gateway отзывается отдельно.","Подключить другую сеть"))return;
  if(generation===netGeneration)pairAction("join",body);
};
netField("invite").onclick=()=>pairAction("invite",{mode:netField("invite-mode").value});
netField("cancel").onclick=()=>pairAction("cancel",{code:netField("code").textContent});
netField("copy").onclick=async()=>{
  try{await navigator.clipboard.writeText(netField("code").textContent);pairNote("Код скопирован.")}
  catch{pairNote("Выделите и скопируйте код вручную.",true)}
};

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

function drawShares(items, selected, list = netField("shares"), decorate) {
  const selectedIDs = new Set(selected.map(m => m.id));
  const models = new Map(selected.map(m => [m.id, m]));
  for (const m of items) if (!models.has(m.id)) models.set(m.id, m);
  list.replaceChildren();
  for (const model of models.values()) {
    const box = node("div", "net-share");
    const enabled = netCheck(box, model.id, selectedIDs.has(model.id));
    box.dataset.name = model.id.toLowerCase();
    box.readShare = box.readCloud = () => null;
    list.appendChild(box);
    // Providers can list hundreds of models. Create controls only on demand.
    let details;
    enabled.onchange = () => {
      if (enabled.checked && !details) {
        details = node("div", "net-grid");
        drawShareOptions(box, enabled, details, model, decorate);
      }
      details?.classList.toggle("hidden", !enabled.checked);
    };
    enabled.onchange();
  }
}

function drawShareOptions(box, enabled, details, model, decorate) {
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
    if (decorate) decorate(box, details, model, enabled, vision);
    box.appendChild(details);
    box.readShare = () => enabled.checked ? {
      ...model, tools: tools.checked, vision: vision.checked, context: Number(context.value),
      specialty: specialty.value.trim()
    } : null;
}

function readShares() {
  return [...netField("shares").children].map(box => box.readShare()).filter(Boolean);
}

let cloudView = null;
function cloudDirty(dirty = true) {
  netField("cloud-apply").disabled = netField("cloud-reset").disabled = !dirty;
  netField("cloud-note").textContent = dirty ? "Права изменятся после применения" : "";
}

function filterCloud() {
  const search = netField("cloud-search").value.toLowerCase().trim();
  for (const box of netField("cloud-list").children) box.hidden = !box.dataset.name.includes(search);
}

function drawCloud(data) {
  cloudView = data;
  const available = data.cloudModels || [];
  const selected = (netConfig.cloud || []).filter(s => !s.personal);
  const personal = (netConfig.cloud || []).filter(s => s.personal);
  const toggle = netField("personal-on");
  toggle.checked = !!personal.length;
  toggle.disabled = !personal.length && !data.personalModels?.length;
  netField("personal-note").textContent = data.personalNote || "";
  netField("claude-note").textContent = data.claudeInstalled ?
    "Claude Code найден. Войдите через claude auth login на этом ПК. Инструменты и MCP выполняет Agentum на ПК клиента с его разрешения." :
    "Для Claude Code установите официальный CLI, выполните claude auth login и перезапустите Agentum.";
  netField("personal-id").value = personal[0]?.clients[0]?.id || "";
  netField("personal-settings").hidden = !toggle.checked;
  drawShares(data.personalModels || [], personal.map(s => s.model), netField("personal-list"), (_, details, model, enabled, vision) => {
    if (model.id.startsWith("ClaudeCode/")) {
      vision.disabled = true;
      details.append(node("span", "muted", "Для инструментов на ПК клиента включите «Вызовы функций». Изображения недоступны."));
    }
  });
  const list = netField("cloud-list");
  netField("cloud-count").textContent = "Выбрано " + (selected.length + personal.length);
  netField("cloud-search").value = "";
  netField("cloud-search").hidden = available.length < 6;
  netField("cloud-notes").textContent = [
    ...(!available.length && !data.personalModels?.length ? ["Для доступа по API добавьте модели и ключ в разделе провайдеров, затем перезапустите Agentum."] : []),
    ...(data.cloudNotes || [])
  ].join("\n");
  drawShares(available, selected.map(s => s.model), list, (box, details, model, enabled) => {
    const saved = selected.find(s => s.model.id === model.id);
    const grants = node("div", "net-grants");
    const rows = node("div");
    const add = node("button", "ghost", "+ Клиент");
    add.type = "button";
    function append(client = {id:"", monthly:100000}) {
      const row = node("div", "net-grant");
      const field = (label, type, value) => {
        const wrapper = node("label", "field");
        const input = node("input");
        input.type = type;
        input.value = value;
        input.autocomplete = "off";
        wrapper.append(node("span", "field-label", label), input);
        row.append(wrapper);
        return input;
      };
      const id = field("ID клиента", "text", client.id);
      id.placeholder = "Выберите клиента";
      id.setAttribute("list","net-client-options");
      id.maxLength = 63;
      const monthly = field("Токенов в месяц", "number", client.monthly);
      monthly.min = "0"; monthly.max = "1000000000000"; monthly.step = "1";
      const remove = node("button", "ghost", "Убрать");
      remove.type = "button";
      remove.onclick = () => {
        row.remove();
        if (!rows.children.length) { enabled.checked = false; enabled.onchange(); }
        cloudDirty();
      };
      row.readGrant = () => {
        if (!monthly.value || !monthly.checkValidity() || !/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$/.test(id.value.trim()) ||
            /^(ag_client_|ag_node_|sk-)/.test(id.value.trim())) {
          throw Error(model.id + " · укажите ID клиента (не ключ) и целый лимит от 0");
        }
        return {id:id.value.trim(), monthly:Number(monthly.value)};
      };
      row.append(remove);
      rows.append(row);
      return id;
    }
    for (const g of saved?.clients || []) append(g);
    if (!rows.children.length) append();
    enabled.addEventListener("change", () => { if (enabled.checked && !rows.children.length) append(); });
    add.onclick = () => { append().focus(); cloudDirty(); };
    grants.append(rows, add);
    details.append(grants);
    box.readCloud = () => {
      const share = box.readShare();
      if (!share) return null;
      return {model:share, clients:[...rows.children].map(r => r.readGrant())};
    };
  });
  cloudDirty(false);
}

function readCloud() {
  const shares = [...netField("cloud-list").children].map(box => box.readCloud()).filter(Boolean);
  if (netField("personal-on").checked) {
    const id = netField("personal-id").value.trim();
    if (!id || /^(ag_client_|ag_node_|sk-)/i.test(id)) throw Error("Укажите ID своего клиента, например pc2. Ключ сюда вводить нельзя.");
    const models = [...netField("personal-list").children].map(box => box.readShare()).filter(Boolean);
    if (!models.length) throw Error("Выберите хотя бы одну личную модель или отключите доступ.");
    for (const model of models) shares.push({personal:true, model, clients:[{id, monthly:0}]});
  }
  return shares;
}

function showCloudUsage(data) {
  const list = netField("usage");
  const fmt = n => Number(n).toLocaleString("ru-RU");
  netField("usage-title").textContent = "Расход клиентов · " + data.month + " UTC";
  list.replaceChildren();
  for (const row of data.cloudUsage || []) {
    const share = data.config.cloud?.find(s => s.model.id === row.model);
    const limit = share?.clients.find(g => g.id === row.client)?.monthly;
    const total = row.input + row.output;
    const detail = ["Запросов " + fmt(row.requests), "Вход " + fmt(row.input), "Выход " + fmt(row.output),
      row.reserved && "Резерв " + fmt(row.reserved), row.errors && "Ошибок " + row.errors,
      row.estimated && "По оценке " + row.estimated, row.cost && "≈ $" + row.cost.toFixed(5)].filter(Boolean);
    netRow(list, row.client + " · " + row.model, detail.join(" · "),
      fmt(total) + (limit == null ? " · доступ закрыт" : share.personal ? " · подписка" : " / " + (limit ? fmt(limit) : "∞")),
      limit && total >= limit ? "net-warning" : "net-good");
    if (limit) {
      const bar = node("progress");
      bar.max = limit; bar.value = total + row.reserved;
      bar.setAttribute("aria-label", row.client + " · " + row.model);
      list.lastElementChild.firstElementChild.append(bar);
    }
  }
  if (!list.children.length) list.append(node("div","muted","В этом месяце облачных запросов ещё нет."));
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
  fillPairing(data);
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
  drawCloud(data);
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
  showCloudUsage(data);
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
    netRow(nodes, n.name + " · " + n.id, (n.models || []).map(m => (m.cloud ? "Облако · " : "") + m.id).join(", "), label, ready ? "net-good" : "muted");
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
      if(data.config.mode!=="local" && (data.hasClient||data.hasNode)) refreshPairing(generation);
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
    if (!test && !netField("cloud-apply").disabled && ["node","mixed"].includes(config.mode)) {
      status.textContent = "Для сохранения облачных моделей нажмите «Применить доступ»";
      return;
    }
    if (test && ["node","mixed"].includes(config.mode)) config.cloud = readCloud();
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
  if (event.target.closest("#net-pair")) return;
  if (event.target.closest("#net-cloud")) {
    if (event.target.id !== "net-cloud-search") {
      cloudDirty();
      const personal = netField("personal-on").checked;
      netField("personal-settings").hidden = !personal;
      const count = list => netField(list).querySelectorAll(".net-share > .net-check input:checked").length;
      netField("cloud-count").textContent = "Выбрано " + (count("cloud-list") + (personal ? count("personal-list") : 0));
    }
    return;
  }
  if(!["INPUT","SELECT","TEXTAREA"].includes(event.target.tagName))return;
  queueNetworkSave();
});

netField("cloud-search").oninput = filterCloud;
netField("cloud-reset").onclick = () => drawCloud(cloudView);
netField("cloud-apply").onclick = async () => {
  if (!netConfig) return;
  const generation = netGeneration;
  const note = netField("cloud-note");
  try {
    const cloud = readCloud();
    clearTimeout(netAutosave);
    el("pane-network").inert = true;
    note.textContent = "Применение…";
    await netWrites;
    if (generation !== netGeneration || !netConfig) return;
    const config = {...netRead(), cloud};
    await api("/api/network", {method:"POST",body:config});
    if (generation !== netGeneration) return;
    openNetwork();
    el("settings-modal-status").textContent = "Правила доступа сохранены";
  } catch (e) {
    if (generation === netGeneration) note.textContent = e.message;
  } finally { el("pane-network").inert = false; }
};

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
