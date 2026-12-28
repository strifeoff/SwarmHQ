// Project-scoped orchestration. Only static markup is used for the shell.
// User files, prompts, model output and network names always use textContent.
(() => {
  const root = document.createElement('dialog');
  root.id = 'automation';
  root.setAttribute('aria-label','Оркестрация');
  root.innerHTML = `
    <div class="au-head"><strong>Оркестрация</strong><span id="au-stats"></span>
      <button id="au-refresh">Обновить</button><button id="au-close" aria-label="Закрыть">×</button></div>
    <div id="au-nav"></div>
    <div id="au-notice" role="status"></div>
    <div class="au-body">
      <section id="au-launch">
        <form id="au-form" class="au-form">
          <label>Режим<select id="au-mode"><option value="single">Один агент</option><option value="developer">Разработчик</option><option value="operator">Оператор</option></select></label>
          <label><span id="au-leadname">Агент</span><select id="au-lead" required></select></label>
          <div class="au-wide" id="au-empty">Сначала создайте агента на вкладке «Агенты». Модели берутся из настроек провайдеров и сети.</div>
          <div class="au-wide" id="au-parent" hidden></div>
          <label class="au-wide">Задача<textarea required id="au-goal" rows="4" placeholder="Что нужно получить и как проверить результат?"></textarea></label>
          <label data-mode="developer">Сценарий<select id="au-pipeline"><option value="initial">Новый проект</option><option value="maintenance">Сопровождение</option><option value="onboarding">Изучение без изменений</option></select></label>
          <label data-mode="operator">Когда запускать<select id="au-trigger"><option value="once">Однократно</option><option value="interval">Через интервал</option><option value="daily">Ежедневно</option><option value="continuous">Сразу и регулярно</option><option value="event">По событию</option></select></label>
          <label id="au-when">Интервал, минут<input type="number" value="15" min="1" max="43200" id="au-interval"></label>
          <label id="au-at">Местное время<input type="time" value="09:00" id="au-daily"></label>
          <label data-mode="developer operator">Назначения<select id="au-strategy"><option value="assisted">Предложение Прораба</option><option value="manual">Назначу вручную</option><option value="automatic">Автоматически</option></select></label>
          <label data-mode="developer operator">Параллельных задач<input type="number" id="au-parallel" min="1" max="6" value="2"></label>
          <div class="au-wide" data-mode="developer operator">Команда · Прораб включён автоматически<div id="au-team" class="au-line"></div></div>
          <div class="au-wide muted" id="au-hint"></div>
          <label class="au-wide">Файлы проекта · по одному относительному пути в строке, всего до 96 КиБ<textarea id="au-paths" rows="2" placeholder="README.md&#10;src/main.go"></textarea></label>
          <label class="au-wide" data-mode="single">Изображения · до трёх, суммарно до 4 МиБ<input type="file" id="au-images" multiple accept="image/png,image/jpeg,image/webp"></label>
          <label class="au-wide au-check" data-mode="single"><input type="checkbox" id="au-read"> Разрешить локальной модели читать приложенные файлы через read_snapshot</label>
          <label class="au-wide au-check"><input type="checkbox" id="au-board"> Использовать последние 20 подтверждённых записей доски знаний</label>
          <div class="au-wide" id="au-routes" aria-live="polite"></div>
          <label class="au-wide au-check" id="au-out"><input type="checkbox" id="au-external"><span id="au-consent"></span></label>
          <div class="au-wide au-line"><button class="au-main" id="au-submit">Запустить</button><button type="button" id="au-reset">Очистить</button></div>
        </form>
      </section>
      <section id="au-agents" hidden>
        <div class="au-split"><div id="au-roster"></div>
          <form id="au-agent" class="au-form">
            <label class="au-wide">Шаблон из настроек ролей<select id="au-template"></select></label>
            <label>Имя<input required id="au-name" placeholder="Прораб"></label>
            <label>Роль<input required id="au-role" placeholder="Оркестратор"></label>
            <label class="au-wide">Провайдер и модель<select id="au-model" required></select></label>
            <label class="au-wide">Инструкции<textarea id="au-system" rows="6"></textarea></label>
            <label>Резерв RAM, МиБ<input type="number" id="au-ram" min="0" value="0"></label>
            <label>Резерв VRAM, МиБ<input type="number" id="au-vram" min="0" value="0"></label>
            <label class="au-check au-wide"><input type="checkbox" id="au-disabled"> Отключить агента</label>
            <div class="muted au-wide" id="au-modelhint"></div>
            <div class="au-line au-wide"><button class="au-main">Сохранить агента</button><span id="au-version"></span></div>
          </form>
        </div>
      </section>
      <section id="au-jobs" hidden><div class="au-split"><div id="au-list"></div><div id="au-detail"></div></div></section>
      <section id="au-operators" hidden></section>
      <section id="au-nodes" hidden></section>
    </div>`;
  document.body.append(root);
  const $ = id => root.querySelector('#au-'+id);
  const url='/api/v1/automation';
  const pages={launch:'Запуск',agents:'Агенты',jobs:'Задачи',operators:'Операторы',nodes:'Узлы и модели'};
  const names={completed:'Готово',running:'В работе',blocked:'Заблокировано',paused:'Пауза',stopped:'Остановлен',waiting_plan:'Подтвердите план',waiting_input:'Нужен ответ',waiting_release:'На приёмке',needs_revision:'На доработку',cancelled:'Отменено',rejected:'Отклонено',ready:'Ожидание',done:'Готово',active:'Активен',failed:'Ошибка',interrupted:'Прервано',single:'Один агент',operator:'Оператор',developer:'Разработчик',interval:'Интервал',daily:'Ежедневно',continuous:'Регулярно',event:'По событию',local:'Локально',network:'Сеть',cloud:'Облако',available:'Доступен',unavailable:'Нет связи',offline:'Нет связи',resource_limited:'Лимит владельца',parallel_limit:'Лимит параллелизма',worker_busy:'Узел занят',busy:'Занят',ram_unavailable:'Недостаточно данных или RAM',vram_unavailable:'Недостаточно данных или VRAM',provider_changed:'Изменился провайдер',agent_disabled:'Агент отключён',invalid_output:'Ответ не прошёл проверку этапа',retry_limit:'Лимит попыток',timeout:'Тайм-аут',provider_error:'Ошибка провайдера',permission_denied:'Запрещено политикой'};
  Object.assign(names,{cloud:'Облако',local:'На этом ПК',lan:'Локальная сеть',network:'Узел Agentum',provider_auth:'Провайдер отклонил авторизацию. Проверьте активный ключ API',model_missing:'Проверьте адрес API и ID модели',context_window:'Превышено окно модели. Сократите входные данные или выберите другую модель'});
  const tr = k => names[k] || k || '';
  const say = s => $('notice').textContent=s;
  const fail = e => say(e.message || String(e));
  function put(parent,tag,text='',cls=''){
    const n=document.createElement(tag); n.textContent=text; n.className=cls;
    parent.append(n); return n;
  }
  function btn(parent,text,fn,cls=''){
    const b=put(parent,'button',text,cls);b.type='button';
    b.onclick=async()=>{b.disabled=true;try{await fn()}catch(e){fail(e)}finally{b.disabled=false}};
    return b;
  }
  function choices(select,items,value){
    select.replaceChildren(...items.map(([id,text])=>new Option(text,id)));
    if(items.some(([id])=>id===value))select.value=value;
  }
  function line(n){return put(n,'div','','au-line')}
  const val = id => $(id).value;
  const on = id => $(id).checked;
  const when = v => new Date(v).toLocaleString('ru-RU');
  let view={},catalog={},page='launch',agent={},parentID='',editOp=null,selected='',current=null;
  let seq=0, pending=null, saving=false, loading=false;
  async function send(command){
    if(saving)throw new Error('Сохранение ещё выполняется');
    saving=true;
    const body=JSON.stringify(command);
    if(pending?.body!==body)pending={body,key:crypto.randomUUID()};
    try{
      const answer=await api(url,{method:'POST',headers:{'X-Agentum-Project':view.Project,'Idempotency-Key':pending.key},body:command});
      pending=null;say('');return answer.id;
    }finally{saving=false}
  }
  function show(key){
    page=key;
    for(const k in pages){$(k).hidden=k!==key; $('tab-'+k).setAttribute('aria-pressed',String(k===key))}
    root.querySelector('.au-body').scrollTop=0;
    if(key==='jobs')details().catch(fail);
    if(key==='nodes')refresh(true).catch(fail);
  }
  for(const [key,title] of Object.entries(pages))btn($('nav'),title,()=>show(key)).id='au-tab-'+key;
  function setup(){
    const available=(view.Agents||[]).filter(a=>!a.Disabled);
    const chosen=new Set(Array.from($('team').querySelectorAll('input:checked'),i=>i.value));
    choices($('lead'),available.map(a=>[a.ID,a.Name+' · '+a.Role]),val('lead'));
    $('team').replaceChildren();
    for(const a of available){
      const label=put($('team'),'label','','au-check');
      const box=put(label,'input');box.type='checkbox';box.value=a.ID;box.checked=chosen.has(a.ID);
      label.append(a.Name);
    }
    $('empty').hidden=available.length>0;
    $('submit').disabled=!available.length;
    $('roster').replaceChildren();
    btn($('roster'),'+ Новый агент',()=>fillAgent({}),'au-main');
    for(const a of view.Agents||[])btn($('roster'),a.Name+' · v'+a.Version+(a.Disabled?' · отключён':'')+'\n'+a.Model,()=>fillAgent(a),'au-row');
    choices($('template'),[['','Свой агент'],...(catalog.Roles||[]).map((a,i)=>[String(i),a.Role])],val('template'));
    const models=catalog.Models||[];
    choices($('model'),models.map(m=>[m.Ref,tr(m.Class)+' · '+m.Ref]),val('model'));
    $('modelhint').textContent=models.length?'Модель закрепляется на время запуска. Резерв 0 означает отсутствие требования.':'Добавьте модель в настройках провайдера или подключите узел и обновите список.';
    mode();
  }
  function fillAgent(a){
    agent=a;
    $('agent').reset();$('template').value='';
    for(const key of ['Name','Role','RAM','VRAM'])$(key.toLowerCase()).value=a[key]??(key.endsWith('RAM')?0:'');
    $('system').value=a.Instructions||'';
    $('disabled').checked=!!a.Disabled;
    if(a.Model){
      if(!Array.from($('model').options).some(o=>o.value===a.Model))$('model').add(new Option(a.Model+' · недоступна',a.Model));
      $('model').value=a.Model;
    }
    $('version').textContent=a.Version?'Версия '+a.Version:'Новый агент';
  }
  $('template').onchange=()=>{
    if(val('template')==='')return;
    const a=catalog.Roles[Number(val('template'))];
    $('role').value=a.Role;$('name').value=a.Name;$('system').value=a.Instructions;
    if(catalog.Models?.some(m=>m.Ref===a.Model))$('model').value=a.Model;
  };
  $('agent').onsubmit=async ev=>{
    ev.preventDefault();
    try{
      const id=await send({Action:'agent',ID:agent.ID||'',Version:agent.Version||0,Agent:{Name:val('name'),Role:val('role'),Model:val('model'),Instructions:val('system'),RAM:+val('ram'),VRAM:+val('vram'),Disabled:on('disabled')}});
      await refresh(true);fillAgent(view.Agents.find(a=>a.ID===id));say('Агент сохранён. Выберите его на вкладке «Запуск».');
    }catch(e){fail(e)}
  };
  function teamRoutes(){
    const ids=[val('lead')];
    if(val('mode')!=='single')$('team').querySelectorAll('input:checked').forEach(n=>{
      if(n.value!==ids[0])ids.push(n.value);
    });
    return ids.filter(Boolean).map(id=>{
      const a=view.Agents?.find(item=>item.ID===id);
      const p=catalog.Models?.find(item=>item.Ref===a?.Model);
      return {id,a,p,label:a?a.Name+' · '+a.Model:id};
    });
  }
  let consentScope='';
  function renderRoutes(){
    const routes=teamRoutes(),scheduled=val('mode')==='operator'&&val('trigger')!=='once';
    const scope=JSON.stringify([val('mode'),scheduled?val('trigger'):'once',routes.map(r=>[r.id,r.a?.Version,r.p?.Class,r.p?.Binding])]);
    if(consentScope!==scope)$('external').checked=false;
    consentScope=scope;
    $('routes').replaceChildren();
    for(const {label,p} of routes){
      const state=!p?'Модель недоступна':tr(p.Class)+(p.Status==='available'?'':' · '+tr(p.Status));
      put($('routes'),'div',label+' · '+state,p?.Status==='available'?'muted':'au-warn');
    }
    $('out').hidden=!routes.some(r=>r.p&&r.p.Class!=='local');
    $('consent').textContent=(scheduled?'При каждом запуске этого оператора':'Для этого запуска')+
      ' разрешаю передачу задачи, истории, вложений, знаний и результатов другим ПК и облачным моделям из списка выше.';
    return routes;
  }
  function mode(){
    const m=val('mode'),trigger=val('trigger'),scheduled=m==='operator'&&trigger!=='once';
    root.querySelectorAll('[data-mode]').forEach(n=>n.hidden=!n.dataset.mode.split(' ').includes(m));
    $('leadname').textContent=m==='single'?'Агент':'Прораб';
    $('team').querySelectorAll('input').forEach(n=>n.parentNode.hidden=n.value===val('lead'));
    $('when').hidden=!(scheduled&&['continuous','interval'].includes(trigger));
    $('at').hidden=!(scheduled&&trigger==='daily');
    $('strategy').disabled=scheduled;
    if(scheduled)$('strategy').value='automatic';
    renderRoutes();
    $('submit').textContent=scheduled?(editOp?'Обновить расписание':'Создать оператора'):'Запустить';
    $('hint').textContent=m==='single'?'Один агент ответит напрямую. Приложения и ответ сохранятся в базе проекта.':
      m==='developer'?'Для сопровождения и изучения укажите файлы. Утвердите план, затем проверьте результат перед экспортом. Приложение не перезапишет проект.':
      'Оператор подготовит отчёт без выполнения внешних команд. Расписания работают, пока открыт проект.';
    if(m!=='single'||(parentID&&val('lead')!==$('parent').dataset.lead)){parentID='';$('parent').hidden=true}
  }
  for(const k of ['mode','lead','trigger','team'])$(k).onchange=()=>{say('');mode()};
  $('external').onchange=()=>say('');
  function reset(){
    $('form').reset();parentID='';$('parent').hidden=true;editOp=null;
    $('mode').disabled=false;$('trigger').options[0].disabled=false;mode();
  }
  $('reset').onclick=reset;
  function editSchedule(op){
    reset();editOp=op;const s=op.Spec;
    $('mode').value='operator';$('mode').disabled=true;$('trigger').options[0].disabled=true;
    for(const k of ['Lead','Trigger','Goal','Parallel','Daily','Interval'])$(k.toLowerCase()).value=s[k];
    $('board').checked=s.UseBoard;
    $('paths').value=(s.Paths||[]).join('\n');
    $('team').querySelectorAll('input').forEach(n=>n.checked=s.Team.includes(n.value));
    mode();show('launch');
  }
  $('form').onsubmit=async ev=>{
    ev.preventDefault();
    try{
      const m=val('mode'),single=m==='single',lead=val('lead'),trig=m==='operator'?val('trigger'):'once';
      const routes=renderRoutes(),team=routes.map(r=>r.id),images=[];
      const missing=routes.filter(r=>!r.p);
      if(missing.length)throw new Error('Проверьте провайдера, узел и политику проекта. Модель недоступна у '+missing.map(r=>r.label).join(', '));
      const remote=routes.filter(r=>r.p.Class!=='local');
      if(remote.length&&!on('external'))throw new Error('Для передачи данных за пределы ПК отметьте разрешение внизу формы. Получатели — '+remote.map(r=>r.label).join(', '));
      if(remote.length&&single&&on('read'))throw new Error(remote[0].label+' — read_snapshot доступен только на этом ПК. Отключите инструмент или смените модель.');
      const targets=Object.fromEntries(routes.map(r=>[r.id,r.p.Binding]));
      const approvedScope=consentScope;
      if(single){
        const files=Array.from($('images').files);
        if(files.length>3||files.reduce((n,f)=>n+f.size,0)>4*1024*1024)throw new Error('До трёх изображений суммарно до 4 МиБ');
        for(const f of files)images.push(await new Promise((ok,no)=>{
          const reader=new FileReader();reader.onload=()=>ok(reader.result);reader.onerror=()=>no(reader.error);reader.readAsDataURL(f);
        }));
      }
      if(approvedScope!==consentScope||(remote.length&&!on('external')))throw new Error('Проверьте получателей и повторите запуск.');
      const spec={Mode:m,Goal:val('goal').trim(),Lead:lead,Team:team,Pipeline:m==='developer'?val('pipeline'):'',
        Strategy:val('strategy'),Parallel:single?1:+val('parallel'),Paths:val('paths').split('\n').map(s=>s.trim().replaceAll('\\','/')).filter(Boolean),
        External:remote.length>0&&on('external'),ReadTool:single&&on('read'),Images:images,Parent:parentID,UseBoard:on('board'),Trigger:trig,Interval:+val('interval'),Daily:val('daily')};
      if(m==='developer'&&spec.Pipeline!=='initial'&&!spec.Paths.length)throw new Error('Укажите файлы проекта для анализа');
      if(spec.ReadTool&&!spec.Paths.length)throw new Error('Выберите файлы для read_snapshot');
      const action=trig==='once'?'start':editOp?'edit':'schedule';
      const id=await send({Action:action,Spec:spec,Targets:targets,ID:editOp?.ID||'',Version:editOp?.Version||0});
      reset();if(action==='start')selected=id;
      await refresh();show(action==='start'?'jobs':'operators');
    }catch(e){fail(e)}
  };
  function jobList(){
    const list=$('list'),jobs=view.Jobs||[];
    if(!selected)selected=jobs[0]?.ID||'';
    const old=list.scrollTop;list.replaceChildren();
    for(const j of jobs){
      const tasks=j.Tasks||[],done=tasks.filter(t=>t.State==='done').length;
      const b=btn(list,tr(j.State)+' · '+done+'/'+tasks.length+'\n'+j.Spec.Goal.slice(0,84),()=>{selected=j.ID;jobList();return details()},'au-row');
      b.setAttribute('aria-pressed',String(j.ID===selected));
    }
    list.scrollTop=old;
    if(!jobs.length)$('detail').textContent='Создайте задачу на вкладке «Запуск».';
  }
  async function act(j,Action,extra={}){
    await send({Action,ID:j.ID,Version:j.Version,...extra});
    await refresh();
  }
  async function details(){
    if(!selected||page!=='jobs')return;
    const j=view.Jobs?.find(a=>a.ID===selected);
    if(!j)return;
    if(current?.ID!==j.ID||j.Version!==current.Version){
      const full=await api(url+'/'+j.ID);
      if(selected!==full.ID||page!=='jobs'||(current?.ID===full.ID&&current.Version>=full.Version))return;
      current=full;
      renderJob(full);
    }
    if($('live'))$('live').textContent=(view.Active||[]).filter(l=>l.Job===selected&&l.Text).map(l=>l.Task+' · '+l.Text.slice(-2400)).join('\n');
  }
  function renderJob(j){
    const box=$('detail');box.replaceChildren();
    const st=j.State,s=j.Spec;
    put(box,'div',tr(s.Mode)+' / '+j.Stage+' · '+when(j.Created),'muted');
    put(box,'h3',tr(st)+(j.Reason?' · '+tr(j.Reason):''));
    put(box,'pre',s.Goal);
    if(s.Paths?.length)put(box,'div','Снимок · '+s.Paths.join(', '),'muted');
    if(j.History?.length){
      const d=put(box,'details');put(d,'summary','Предыдущие сообщения');
      for(const h of j.History)put(d,'pre',(h.Role==='user'?'Вы':'Агент')+' · '+h.Text);
    }
    const attempts=j.Tasks.flatMap(t=>t.Attempts||[]);
    const total=attempts.reduce((n,a)=>n+a.Input+a.Output,0);
    put(box,'div','Расход · '+(attempts.some(a=>a.Estimated)?'≈ ':'')+total.toLocaleString('ru-RU')+' токенов / ∞ · '+attempts.length+' попыток','muted');
    if(j.Summary)put(box,'pre',j.Summary);
    if(j.Question)put(box,'pre',j.Question,'au-warn');
    if(j.Report)put(box,'pre',j.Report,'au-report');
    put(box,'pre','','au-live').id='au-live';
    for(const t of j.Tasks){
      if(t.Kind==='single'&&st==='completed')continue;
      const card=put(box,'div','','au-card');
      put(card,'strong',t.id+' · '+tr(t.State)+(t.Reason?' · '+tr(t.Reason):''));
      put(card,'div',j.Team[t.agent].Name+' · '+j.Team[t.agent].Model+(t.depends?.length?' · после '+t.depends.join(', '):''),'muted');
      if(t.Kind==='work'){
        put(card,'pre',t.prompt);
        put(card,'div','Критерии · '+t.criteria,'muted');
      }
      if(t.Kind==='review')put(card,'pre',t.prompt);
      if(['paused','blocked','waiting_plan'].includes(st)&&!['done','running'].includes(t.State)){
        const row=line(card),pick=put(row,'select');
        choices(pick,Object.values(j.Team).map(a=>[a.ID,a.Name]),t.agent);
        btn(row,'Назначить',()=>act(j,'assign',{Task:t.id,Value:pick.value}));
      }
      if(t.Result&&t.Kind==='work')put(card,'pre',t.Result);
      for(const ch of t.Changes||[]){
        const d=put(card,'details');put(d,'summary',ch.path);
        const base=j.Sources?.find(f=>f.Path===ch.path);
        if(base){put(d,'b','До');put(d,'pre',base.Text)}
        put(d,'b','Предложение');put(d,'pre',ch.content);
      }
      if(t.Attempts?.length){
        const d=put(card,'details');put(d,'summary','Попытки · '+t.Attempts.length);
        for(const a of t.Attempts)put(d,'div',when(a.Start)+' · '+a.Worker+' · '+a.Model+' · '+a.Input+' → '+a.Output+(a.Priced?' · $'+a.Cost.toFixed(5):'')+' '+tr(a.Reason),'muted');
      }
    }
    const input=['waiting_input','needs_revision'].includes(st)?put(box,'textarea'):null;
    if(input)input.placeholder=st==='waiting_input'?'Ответ Прорабу':'Дополнительные замечания';
    const bar=line(box);
    const command=(name,action,cls)=>btn(bar,name,()=>act(j,action,{Value:input?.value||''}),cls);
    if(st==='running')command('Пауза','pause');
    if(['paused','blocked'].includes(st))command('Продолжить','resume','au-main');
    if(st==='waiting_input')command('Ответить','answer','au-main');
    if(st==='needs_revision')command('На доработку','revise','au-main');
    if(['waiting_plan','waiting_release'].includes(st))command(st==='waiting_plan'?'Утвердить план':'Принять результат','approve','au-main');
    if(['waiting_plan','waiting_release','needs_revision'].includes(st))command('Отклонить','reject');
    if(!['completed','rejected','cancelled'].includes(st))command('Отменить задачу','cancel');
    if(st==='completed'&&s.Mode==='developer')btn(bar,'Скачать ZIP',async()=>{
      const res=await fetch(url+'/'+j.ID+'/archive',{headers:{'X-Agentum-Token':token}});
      if(!res.ok)throw new Error('Не удалось получить архив');
      const a=document.createElement('a');a.href=URL.createObjectURL(await res.blob());a.download='Agentum-'+j.ID+'.zip';a.click();setTimeout(()=>URL.revokeObjectURL(a.href),30000);
    },'au-main');
    if(st==='completed'&&s.Mode==='operator')btn(bar,'Сохранить отчёт',()=>{
      const a=document.createElement('a');a.href=URL.createObjectURL(new Blob([j.Report],{type:'text/plain;charset=utf-8'}));
      a.download='Agentum-'+j.ID+'.txt';a.click();setTimeout(()=>URL.revokeObjectURL(a.href),30000);
    });
    if(st==='completed'&&s.Mode==='single')btn(bar,'Продолжить диалог',()=>{
      reset();$('lead').value=s.Lead;parentID=j.ID;
      $('parent').dataset.lead=s.Lead;$('parent').hidden=false;
      $('parent').textContent='Продолжение · '+s.Goal.slice(0,80)+' · вложения заново не отправляются';
      mode();show('launch');$('goal').focus();
    },'au-main');
    if(st==='completed'&&!j.Published){
      const d=put(box,'details');put(d,'summary','Сохранить цитату из отчёта в знания');
      const txt=put(d,'textarea');txt.value=Array.from(j.Report).slice(0,280).join('');
      const row=line(d),section=put(row,'select');
      choices(section,[['components','Компоненты'],['requirements','Требования'],['architecture','Архитектура'],['dependencies','Зависимости'],['tests','Тесты'],['constraints','Ограничения']]);
      btn(row,'Подтвердить цитату',()=>act(j,'publish',{Value:txt.value,Task:section.value}));
    }else if(j.Published)put(box,'p','Цитата добавлена в знания проекта');
  }
  function operators(){
    const area=$('operators');
    if(area.contains(document.activeElement)&&document.activeElement.tagName==='INPUT')return;
    const drafts=new Map(Array.from(area.querySelectorAll('input'),n=>[n.dataset.id,n.value]));
    area.replaceChildren();
    if(!view.Schedules?.length)put(area,'p','Выберите режим «Оператор» и укажите расписание на вкладке «Запуск».');
    for(const s of view.Schedules||[]){
      const n=put(area,'div','','au-card');
      put(n,'strong',tr(s.State)+' · '+tr(s.Spec.Trigger)+' · запусков '+s.Runs);
      if(s.Spec.External)put(n,'div','Передача за пределы ПК разрешена при каждом запуске','au-warn');
      put(n,'pre',s.Spec.Goal);
      if(s.Error)put(n,'div',s.Error,'au-warn');
      if(new Date(s.Next).getFullYear()>1)put(n,'div','Следующий запуск · '+when(s.Next),'muted');
      const bar=line(n);
      if(s.Last)btn(bar,'Последний отчёт',()=>{selected=s.Last;jobList();show('jobs')});
      if(s.State==='stopped')continue;
      if(s.State==='active'){
        const data=put(bar,'input');data.placeholder='Данные события';data.dataset.id=s.ID;data.value=drafts.get(s.ID)||'';
        btn(bar,'Запустить сейчас',async()=>{await send({Action:'trigger',ID:s.ID,Version:s.Version,Value:data.value});data.value='';await refresh()});
        btn(bar,'Приостановить расписание',()=>act(s,'pause_operator'));
      }else btn(bar,'Возобновить',()=>act(s,'resume_operator'));
      btn(bar,'Изменить',()=>editSchedule(s));
      btn(bar,'Остановить',()=>act(s,'stop_operator'));
    }
  }
  function nodes(){
    const area=$('nodes');area.replaceChildren();
    if(catalog.Warning)put(area,'p',catalog.Warning,'au-warn');
    for(const w of catalog.Workers||[]){
      const n=put(area,'div','','au-card');
      put(n,'strong',w.name+' · '+w.id);
      put(n,'div',(!w.online?'Нет связи':w.paused?'Приостановлен':'Доступен')+' · занято '+(w.busy||0)+' / '+w.limit);
      const r=w.resources;
      if(r){
        put(n,'div','CPU · '+r.cpu+' потоков · '+(r.load??'—')+' %   RAM · '+r.free+' / '+r.ram+' МиБ   Диск · '+r.disk+' МиБ свободно');
        if(r.gpu)put(n,'div',r.gpu+' · '+(r.vramFree||0)+' / '+r.vram+' МиБ · '+(r.util??'—')+' % · '+(r.temp??'—')+' °C · '+(r.watts??'—')+' Вт');
      }else put(n,'div','Узел не передаёт показатели','muted');
    }
    put(area,'h3','Доступные маршруты');
    for(const m of catalog.Models||[]){
      const card=put(area,'div','','au-card');
      put(card,'strong',m.Ref);
      put(card,'div',[tr(m.Class),tr(m.Status),m.Window?'Контекст '+m.Window:'',m.Speed?m.Speed+' ток/с':'',m.Latency?m.Latency+' мс':'',m.Tools?'Инструменты':'',m.Vision?'Изображения':'',m.InputPrice||m.OutputPrice?'$'+m.InputPrice+' / $'+m.OutputPrice+' за 1 млн токенов':''].filter(Boolean).join(' · '),'muted');
    }
  }
  async function refresh(withCatalog=false){
    const stamp=++seq;loading=true;
    try{
      const data=await api(url+(withCatalog?'?catalog=1':''));
      if(stamp!==seq)return;
      view=data;
      if(withCatalog){catalog=data.Catalog;setup();nodes()}
      const waiting=(view.Jobs||[]).filter(j=>['waiting_release','waiting_plan','waiting_input','needs_revision','blocked'].includes(j.State)).length;
      $('stats').textContent=(view.Active||[]).length+' в работе · '+waiting+' требуют внимания';
      el('auto-open').textContent='Оркестрация'+(waiting?' ('+waiting+')':'');
      jobList();operators();await details();
    }finally{if(stamp===seq)loading=false}
  }
  $('refresh').onclick=()=>{say('');refresh(true).catch(fail)};
  $('close').onclick=()=>root.close();
  el('auto-open').onclick=async()=>{
    root.showModal();say('Загрузка…');
    try{await refresh(true);say('');show(!view.Agents?.length?'agents':page)}catch(e){fail(e)}
  };
  setInterval(()=>{
    if(root.open&&!loading&&!saving&&['jobs','operators','nodes'].includes(page))refresh(page==='nodes').catch(fail);
  },3000);
})();
