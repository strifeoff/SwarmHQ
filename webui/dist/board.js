"use strict";
(() => {
  const box = el("board"), list = el("board-list"), model = el("board-model");
  const source = el("board-source"), quote = el("board-quote"), fact = el("board-fact");
  const more = el("board-more"), status = el("board-status");
  const sections = {requirements:"Требования", architecture:"Архитектура", dependencies:"Зависимости",
    components:"Компоненты", tests:"Тесты", constraints:"Ограничения"};
  const labels = {"pipeline.started":"Создано", "task.failed":"Ошибка", "task.cancelled":"Отменено",
    "approval.required":"Ждёт решения", "approval.rejected":"Отклонено", "knowledge.applied":"Принято",
    "task.retried":"Повтор", "permission.denied":"В доступе отказано"};
  const reasons = {invalid_output:"Ответ не соответствует формату или цитате", interrupted:"Выполнение прервано",
    timeout:"Истекло время ожидания", model_error:"Ошибка локальной модели", permission_denied:"Нет доступа к модели"};
  let tab = "drafts", project = "", timer, cursor = 0, busy = false, generation = 0;
  let pending, stream;
  function watch(after) {
    if (stream || !window.EventSource) return;
    const query = new URLSearchParams({project, after:String(after), token});
    stream = new EventSource("/api/v1/events/stream?" + query);
    stream.addEventListener("change", () => {
      if (busy || !box.open || cursor > 100) return;
      clearTimeout(timer);
      timer = setTimeout(() => load(), 120);
    });
  }
  function text(parent, tag, value) {
    const item = document.createElement(tag);
    item.textContent = value;
    parent.append(item);
    return item;
  }
  function toggle() {
    el("board-manual").hidden = !!model.value;
    fact.required = !model.value;
    el("board-hint").textContent = model.value
      ? "Локальная модель получит имя файла и цитату. Не включайте секреты. Перед публикацией вы проверите текст."
      : "Без обращения к модели. Цитата должна совпадать с текстом файла. После проверки подтвердите черновик.";
  }
  for (const [id,label] of Object.entries(sections)) el("board-section").add(new Option(label,id));
  model.onchange = toggle;
  function renderRun(r) {
    const card = document.createElement("article");
    const sub = r.input.model || "Вручную";
    text(card,"small",r.input.source+" · "+sub+" · "+new Date(r.created_at).toLocaleString());
    if (r.output) {
      text(card,"p",sections[r.output.section]+" · "+r.output.fact);
      text(card,"blockquote",r.output.evidence);
    } else {
      text(card,"p",r.state === "running" ? "Проверяем цитату и готовим черновик…" : reasons[r.failure] || "Ошибка");
      text(card,"blockquote",r.input.quote);
    }
    const actions = document.createElement("div");
    function action(label, op) {
      const button = text(actions,"button",label);
      button.type = "button";
      if (op === "approve") button.className = "board-accept";
      button.onclick = () => {
        const decision = op === "approve" || op === "reject";
        submit("/runs/"+r.id+"/"+(decision?"decision":op),
          decision ? {decision:op,input_digest:r.digest} : {},r.revision);
      };
    }
    if (r.state === "waiting_approval") {
      action("Принять","approve");
      action("Отклонить","reject");
    } else {
      if (r.state === "failed" && r.attempt < 3) action("Повторить","retry");
      action("Отменить","cancel");
    }
    card.append(actions);
    list.append(card);
  }
  async function load(append=false) {
    clearTimeout(timer);
    const stamp = ++generation;
    try {
      const view = await api("/api/v1/runs");
      if (stamp !== generation || !box.open) return;
      if (project && view.project_id !== project) {
        box.close();
        return;
      }
      project = view.project_id;
      watch(view.cursor);
      if (!source.options.length) {
        source.replaceChildren(...view.sources.map(name => new Option(name,name)));
        model.replaceChildren(new Option("Вручную",""),...view.models.map(id => new Option(id,id)));
        toggle();
      }
      for (const name of ["drafts","facts","history"]) el("board-"+name).setAttribute("aria-pressed",String(name===tab));
      if (!append) { list.replaceChildren(); cursor=0; }
      more.hidden = true;
      if (tab === "drafts") {
        const drafts = view.runs.filter(r => ["running","waiting_approval","failed"].includes(r.state));
        drafts.forEach(renderRun);
        if (drafts.some(r => r.state==="running")) timer=setTimeout(()=>load(),1200);
      } else {
        const rows = await api("/api/v1/"+(tab==="facts"?"board":"events")+"?after="+cursor);
        if (stamp !== generation || !box.open) return;
        for (const item of rows) {
          const card = document.createElement("article");
          if (tab === "facts") {
            text(card,"small","№"+item.revision+" · "+sections[item.section]+" · "+item.source);
            text(card,"p",item.fact);
            text(card,"blockquote",item.evidence);
            text(card,"small","Подтверждено "+new Date(item.approved_at).toLocaleString()+" · "+item.snapshot.slice(0,12));
            cursor=item.revision;
          } else {
            text(card,"small",new Date(item.at).toLocaleString()+" · "+item.run_id.slice(0,8));
            text(card,"p",(labels[item.type] || item.type)+(item.reason?" · "+(reasons[item.reason]||item.reason):""));
            cursor=item.sequence;
          }
          list.append(card);
        }
        more.hidden=rows.length<100;
      }
      if (!list.childElementCount) text(list,"p",tab==="drafts"?"Здесь появятся черновики для вашей проверки.":"Записей пока нет.");
    } catch (error) {status.textContent=error.message;}
  }
  async function submit(path,body,rev) {
    if (busy || !project) return;
    busy=true;
    clearTimeout(timer);
    generation++;
    const signature=JSON.stringify([project,path,body,rev]);
    if (pending?.signature!==signature) pending={signature,key:crypto.randomUUID()};
    const headers={"X-Agentum-Project":project,"Idempotency-Key":pending.key};
    if (rev) headers["If-Match"]='"'+rev+'"';
    status.textContent="Сохраняем…";
    try {
      const result=await api("/api/v1"+path,{method:"POST",body,headers});
      pending=null;
      if (!rev) {quote.value="";fact.value="";}
      tab=result.state==="completed"?"facts":"drafts";
      status.textContent=result.state==="completed"?"Записано в знания проекта · №"+result.board_revision:"";
    } catch (error) {status.textContent=error.message;}
    finally {busy=false; if (box.open) await load();}
  }
  el("board-form").onsubmit=event=>{
    event.preventDefault();
    const input={source:source.value,quote:quote.value};
    if (model.value) input.model=model.value;
    else input.manual={section:el("board-section").value,fact:fact.value.trim(),evidence:quote.value};
    submit("/runs",input);
  };
  el("board-close").onclick=()=>box.close();
  box.onclose=()=>{
    clearTimeout(timer);
    if (stream) stream.close();
    stream=null;
    generation++;
  };
  el("board-open").onclick=async()=>{
    status.textContent="";
    list.replaceChildren();
    project="";
    box.showModal();
    try {
      const info=await api("/api/info");
      if (el("board-path").textContent!==info.workspace) {
        el("board-form").reset();
        project="";
        pending=null;
      }
      el("board-path").textContent=info.workspace;
      source.replaceChildren();
      tab="drafts";
      await load();
    } catch(error) {status.textContent=error.message;}
  };
  more.onclick=()=>load(true);
  el("board-refresh").onclick=()=>{status.textContent="";load();};
  for (const name of ["drafts","facts","history"]) el("board-"+name).onclick=()=>{tab=name;status.textContent="";load();};
})();
