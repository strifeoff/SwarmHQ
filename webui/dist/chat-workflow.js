// The chat owns the transcript and its current team. The coordinator owns
// each run, so a reload can recover progress by its ID.
function renderChatText(body,text) {
  if(!body)return;
  body.replaceChildren();
  function inline(parent,line){
    for(const part of line.split(/(\*\*[^*\n]+\*\*|`[^`\n]+`)/g)){
      if(part.startsWith('**')&&part.endsWith('**')&&part.length>4)parent.append(node('strong','',part.slice(2,-2)));
      else if(part.startsWith('`')&&part.endsWith('`')&&part.length>2)parent.append(node('code','',part.slice(1,-1)));
      else parent.append(part);
    }
    return parent;
  }
  let block=[],kind='',codeLanguage='';
  const flush=()=>{
    if(!block.length)return;
    const value=block.join('\n');
    if(kind==='code'){
      const box=node('div','chat-code');
      const header=node('div','chat-code-head',codeLanguage||'Код');
      const copy=node('button','chat-copy','Копировать');copy.type='button';
      copy.onclick=async()=>{try{await navigator.clipboard.writeText(value);copy.textContent='Скопировано'}catch{copy.textContent='Выделите код вручную'}};
      header.append(copy);box.append(header,node('pre','',value));body.append(box);
    }else if(kind==='list'){
      const list=node('ul');
      for(const line of block)list.append(inline(node('li'),line));
      body.append(list);
    }else if(kind==='table' && block.length>1 && /^\|(?:\s*:?-+:?\s*\|)+$/.test(block[1])){
      const box=node('div','chat-table'),table=node('table');
      block.forEach((line,i)=>{
        if(i===1)return;
        const row=node('tr');
        for(const cell of line.slice(1,-1).split('|'))row.append(inline(node(i?'td':'th'),cell.trim()));
        table.append(row);
      });
      box.append(table);body.append(box);
    }else body.append(inline(node('p'),value));
    block=[];
  };
  for(const line of String(text||'').split('\n')){
    const fence=/^\s*```([\w+-]*)\s*$/.exec(line);
    if(fence){flush();if(kind==='code')kind='';else{kind='code';codeLanguage=fence[1]}continue}
    if(kind==='code'){block.push(line);continue}
    if(!line.trim()){flush();kind='';continue}
    const heading=/^#{1,6}\s+(.+)/.exec(line);
    if(heading){flush();body.append(node('h3','',heading[1]));kind='';continue}
    const bullet=/^\s*[-*]\s+(.+)/.exec(line);
    const next=bullet?'list':/^\|.+\|$/.test(line.trim())?'table':'text';
    if(kind!==next)flush();
    kind=next;block.push(bullet?bullet[1]:next==='table'?line.trim():line);
  }
  flush();
}

window.chatWorkflow=(()=>{
  const base='/api/v1/automation';
  const controls=el('chat-workflow'),consent=el('chat-external');
  const terminal=new Set(['completed','cancelled','rejected']);
  const names={running:'В работе',waiting_plan:'План готов к согласованию',waiting_input:'Прораб просит уточнение',waiting_release:'Результат готов к приёмке',needs_revision:'Требуется доработка',paused:'Пауза',blocked:'Задача остановлена',completed:'Готово',rejected:'Отклонено',cancelled:'Отменено',ready:'В очереди',done:'Готово',failed:'Ошибка',interrupted:'Прервано',provider_auth:'Проверьте ключ или вход в аккаунт модели',model_missing:'Проверьте адрес и ID модели',context_window:'Входные данные не помещаются в контекст модели',provider_changed:'Изменился адрес модели',offline:'Нет связи с моделью',permission_denied:'Передача данных запрещена политикой проекта',invalid_output:'Ответ не прошёл проверку этапа',worker_busy:'Исполнитель занят',timeout:'Модель не ответила вовремя',retry_limit:'Лимит попыток',ram_unavailable:'Недостаточно RAM или нет данных о ней',vram_unavailable:'Недостаточно VRAM или нет данных о ней'};
  const modeNames={developer:'Разработчик',operator:'Оператор'};
  let supported=false,project='',workspace='',submitting=false,consentTeam='';
  const cards=new Map();
  const toolSets=new WeakMap(),toolConsent=el('mcp-consent');
  const selected=()=>state.current?toolSets.get(currentDialog())||{}:{};
  function takeTools(){
    if(!toolConsent.checked)return undefined;
    toolConsent.checked=false;
    return selected();
  }
  const extraRoles=new WeakMap(),sshConsent=el('ssh-consent');
  const extras=()=>state.current?extraRoles.get(currentDialog())||{}:{};
  const target=s=>s.User+'@'+s.Host+':'+s.Port;
  function takeAccess(){
    const a=extras(),SSH=sshConsent.checked?a.SSH:undefined;
    sshConsent.checked=false;
    if(SSH||a.image)return {SSH,Image:a.image?crypto.randomUUID():undefined};
  }
  function teamCard(strip){
    const a=extras();
    function tile(title,name,subtitle,open){
      const b=node('button','role-card mcp-card');
      b.type='button';b.title=name;
      b.append(node('strong','',title),node('span','',name),node('small','muted',subtitle));
      b.onclick=open;strip.insertBefore(b,strip.querySelector('.add'));
    }
    if(a.image)tile('Изображения','ChatGPT · Codex','1 PNG на задание',showImage);
    if(a.SSH)tile('SSH',target(a.SSH),'Доступ по разрешению',showSSH);
    const names=Object.keys(selected());
    if(!names.length)return;
    const card=node('button','role-card mcp-card');
    card.type='button';card.title=names.join('\n');
    card.append(node('strong','','MCP · '+names.length),node('span','',names.join(', ')),node('small','muted','Инструменты команды'));
    card.onclick=showMCP;strip.insertBefore(card,strip.querySelector('.add'));
  }
  const status=()=>el('status');
  const mode=()=>controls.querySelector('input:checked')?.value||'single';
  const activeTeam=()=>{
    const names=state.roles.filter(r=>r.name!==state.main&&r.model&&!r.readOnly).map(r=>r.name);
    return state.main?[state.main,...names]:[];
  };
  let targetStep=null;
  function setTarget(card,task){
    targetStep=card?{card,task,dialog:currentDialog()}:null;
    el('dev-target').hidden=!card;
    el('dev-target').firstChild.textContent=card?(task?'Уточнение этапа '+task:'В очередь после текущих шагов')+' · '+card.data.Spec.Goal.slice(0,52):'';
    if(card)el('prompt').focus();
  }
  el('dev-target').querySelector('button').onclick=()=>setTarget(null);
  const local=(Action,fields={},projectID=project)=>api(base+'/workspace',{method:'POST',headers:{'X-Agentum-Project':projectID},body:{Action,...fields}});
  const jobFields=j=>({ID:j.ID,Version:j.Version});
  const envText=e=>['Node','Npm','Python','Go','Git'].map(key=>key+'   '+(e[key]||'не найден')).join('\n');
  function envControls(box,projectID,card){
    const paths=node('pre','','Проверяю окружение…');
    const row=node('div','dev-row');box.append(paths,row);
    const refresh=async(Action='environment',Directory='')=>{
      paths.textContent=Action==='install-node'?'Загрузка и проверка Node.js 24…':'Проверка…';
      try{
        const env=await local(Action,{Directory},projectID);
        paths.textContent=envText(env);row.replaceChildren();
        button(row,'Проверить снова',()=>refresh());
        if(env.CanInstall){
          const folder=node('input');folder.type='text';folder.placeholder='Папка с node.exe и npm';row.append(folder);
          button(row,'Выбрать',async()=>{
            if(folder.value.trim()&&await confirmDialog('Доверять Node.js и npm из папки '+folder.value.trim()+' для всех локальных проверок Agentum?'))await refresh('select-node',folder.value.trim());
          });
          button(row,'Установить Node.js 24',async()=>{
            if(await confirmDialog('Загрузить Windows x64 ZIP с nodejs.org, проверить SHA-256 и установить для Agentum в профиле пользователя? Системный PATH останется прежним.','Установка Node.js и npm'))await refresh('install-node');
          });
        }
        if(card&&env.Node&&env.Npm&&Action!=='environment'){
          await post({Action:'resume',...jobFields(card.data)},projectID);await load(card);
        }
      }catch(e){paths.textContent=e.message}
    };
    refresh();
  }
  el('dev-info').onclick=async()=>{
    const box=el('dev-info-panel');box.hidden=!box.hidden;if(box.hidden)return;
    box.replaceChildren();
    try{
      const info=await api(base+'?catalog=1');
      const r=await local('route',{Choice:'inspect',Goal:el('prompt').value},info.Project);
      box.append(node('strong','',[workspace,...r.Stack||[],r.Git?'Git':'',r.Count+' файлов'].filter(Boolean).join(' · ')));
      box.append(node('pre','',[r.Scripts?.length?'npm · '+r.Scripts.join(', '):'',...r.Memory||[],...r.Paths||[]].filter(Boolean).join('\n')));
      envControls(box,info.Project);
    }catch(e){box.textContent=e.message}
  };
  function workspacePanel(card,j){
    const wrap=card.el,fields=jobFields(j),pid=card.item.project;
    if(j.Spec.Recall?.length)wrap.append(node('small','muted','Контекст библиотеки · '+j.Spec.Recall.map(r=>r.Title).join(' · ')));
    if(j.Spec.Desktop&&!terminal.has(j.State)&&!['paused','blocked','waiting_release'].includes(j.State)&&!card.screenStopped){
      const row=node('div','dev-row');
      button(row,'Остановить управление ПК',async()=>{await local('stop-screen',fields,pid);card.screenStopped=true;row.textContent='Доступ к ПК отозван'});
      row.firstChild.classList.add('dev-screen-stop');
      row.append(node('span','muted','Удерживайте Esc для остановки перед следующим шагом'));wrap.append(row);
    }
    if(j.Spec.Mode!=='developer')return;
    if(j.Development?.Sandbox){
      wrap.append(node('small','muted','Docker · '+(j.Development.SandboxNetwork?'с сетью':'без сети')));
      if(j.Reason==='environment'&&!j.Development.SandboxNetwork)button(wrap,'Разрешить сеть Docker и повторить',async()=>{
        if(!await confirmDialog('Код проекта и зависимости в контейнере получат доступ к сети на оставшиеся проверки этого задания.'))return;
        await post({Action:'resume',SandboxNetwork:true,...fields},pid);await load(card);
      });
    }
    if(j.Reason==='environment'&&!j.Development?.Sandbox){
      const env=node('section','dev-summary');
      env.append(node('strong','','Проверка окружения'),node('p','','После выбора или установки Node.js повторится только проверка. Для других ошибок исправьте причину из журнала и нажмите «Продолжить».'));
      envControls(env,pid,card);wrap.append(env);
    }
    if(j.ApplyError)wrap.append(node('p','',j.ApplyError));
    if(j.Applied)wrap.append(node('strong','',j.RolledBack?'Изменения отменены':'Применено в рабочей папке'));
    if(!j.Spec.RunOnly&&(j.ExportFiles?.length||j.Applied)){
      const details=node('details','dev-summary'),pre=node('pre');
      details.append(node('summary','','Изменения · сравнить файлы'),pre);
      details.ontoggle=async()=>{
        if(!details.open||pre.textContent)return;
        try{
          const diff=await local('diff',fields,pid);
          for(const line of (diff||'Нет изменений').split('\n'))pre.append(node('span',line.startsWith('+')?'dev-diff-add':line.startsWith('-')?'dev-diff-del':'',line+'\n'));
        }catch(e){pre.textContent=e.message}
      };
      wrap.append(details);
      if(j.Applied&&!j.RolledBack)button(wrap,'Откатить изменения',async()=>{
        if(await confirmDialog('Восстановить предыдущие версии и убрать созданные этим заданием файлы? При ручных изменениях откат остановится.')){
          await local('undo',fields,pid);await load(card);
        }
      });
    }
    const work=j.Tasks.filter(t=>t.Kind==='work');
    if(work.length&&!j.Spec.RunOnly&&!terminal.has(j.State)&&!j.Tasks.some(t=>t.Kind!=='work'&&t.State==='running')){
      const row=node('div','dev-row'),step=node('select');step.title='Этап для уточнения';
      for(const t of work)step.add(new Option(t.id+' · '+j.Team[t.agent].Name,t.id));
      step.value=work.some(t=>t.id===card.targetID)?card.targetID:work[0].id;
      const controls=node('div','dev-row');
      const actions=()=>{
        controls.replaceChildren();
        const t=work.find(t=>t.id===step.value);
        if(!t||!['waiting_plan','blocked','paused','running'].includes(j.State))return;
        const change=async(Action,Value='')=>{await post({Action,Value,Task:t.id,...fields},pid);await load(card)};
        if(['running','ready'].includes(t.State))button(controls,'Пауза этапа',()=>change('hold_step'));
        if(t.State==='held')button(controls,'Возобновить этап',()=>change('resume_step'));
        if(!t.Attempts?.length&&work.length>1&&!j.Tasks.some(v=>v.depends?.includes(t.id)))button(controls,'Убрать этап',async()=>{
          if(await confirmDialog('Убрать из плана ещё не запущенный этап '+t.id+'?'))await change('remove_step');
        });
        if(!['running','done'].includes(t.State)&&j.Spec.Team.length>1){
          const person=node('select');for(const id of j.Spec.Team)person.add(new Option(j.Team[id].Name,id));person.value=t.agent;controls.append(person);
          button(controls,'Переназначить',()=>change('assign',person.value));
        }
      };
      step.onchange=()=>{card.targetID=step.value;actions()};actions();
      row.append(step);
      button(row,'Уточнить этап',()=>setTarget(card,step.value));
      button(row,'+ В очередь',()=>setTarget(card,''));
      wrap.append(row,controls);
    }
  }
  function sync(){
    if(!state.current)return;
    const current=currentDialog().mode||'single';
    for(const input of controls.querySelectorAll('input[name=chat-mode]')){
      input.disabled=input.value!=='single'&&!supported;
      input.checked=input.value===current;
    }
    const team=activeTeam();
    const signature=JSON.stringify([workspace,state.current,current,selected(),extras(),team.map(n=>[n,state.roles.find(r=>r.name===n)?.model])]);
    el('dev-harness').hidden=current!=='developer'||!supported;
    el('dev-screen').parentElement.hidden=!/^Win/.test(navigator.platform);
    if(consentTeam!==signature){setTarget(null);el('dev-info-panel').hidden=true;el('dev-web').checked=false;el('dev-screen').checked=false;el('dev-route').value='auto';consent.checked=false;toolConsent.checked=false;sshConsent.checked=false;el('chat-facts').checked=false}
    consentTeam=signature;
    el('operator-link').hidden=current!=='operator'||!supported;
    el('chat-facts-row').hidden=current!=='developer'||!supported;
    el('chat-hybrid-row').hidden=current!=='developer'||!supported||team.length<2;
    el('chat-hybrid').checked=currentDialog().hybrid!==false;
    const ssh=extras().SSH;
    el('ssh-consent-row').hidden=!ssh;
    el('ssh-summary').textContent=ssh?'Разрешаю всей команде любые команды на '+target(ssh)+' до конца этого задания. Модели получат вывод.':'';
    el('mcp-consent-row').hidden=!Object.keys(selected()).length;
    el('chat-external-row').hidden=current==='single'||!supported;
    el('chat-mode-hint').textContent=current==='single'?'':supported?
      ((state.main||'Выберите главную роль')+(team.length>1?' · исполнителей '+(team.length-1):'')):
      'Для этого режима выберите рабочую папку';
  }
  el('chat-hybrid').onchange=event=>{
    currentDialog().hybrid=event.target.checked;
    saveDialogs();
  };
  controls.addEventListener('change',event=>{
    if(event.target.name!=='chat-mode')return;
    currentDialog().mode=mode();
    sync();saveDialogs();el('prompt').focus();
  });
  async function post(data,projectID=project){
    if(['resume','develop'].includes(data.Action)&&!data.Blender){
      const job=cards.get(data.ID)?.data;
      const previous=Object.keys(job?.Spec.MCP||[]);
      if(previous.length&&!job.Development?.Blender&&toolConsent.checked){
        const current=selected();
        if(!previous.every(name=>current[name]))throw Error('Для продолжения выберите все ранее разрешённые инструменты MCP.');
        data.Spec={MCP:Object.fromEntries(previous.map(name=>[name,current[name]]))};
        toolConsent.checked=false;
      }
    }
    return api(base,{method:'POST',headers:{'X-Agentum-Project':projectID,'Idempotency-Key':crypto.randomUUID()},body:data});
  }
  // Only update jobs in the dialog whose menu was used. Paused jobs pick
  // up the matching local roles atomically with the resume command.
  async function syncReasoning(role){
    const name=role.name,dialog=currentDialog(),effort=role.reasoning||'';
    const relevant=j=>j?.State==='running'&&j.Spec.ChatRoles?.includes(name)&&
      Object.values(j.Team).some(a=>a.Name===name&&a.Model===role.model&&(a.Reasoning||'')!==effort);
    for(const card of cards.values()){
      if(dialog!==currentDialog())return;
      if(!card.el.isConnected||!relevant(card.data))continue;
      for(let n=0;n<2;n++){
        const j=card.data;
        if(!relevant(j)||dialog!==currentDialog()||!card.el.isConnected)break;
        try{
          await post({Action:'sync_reasoning',Value:name,ID:j.ID,Version:j.Version},card.item.project);
          await load(card);
          break;
        }catch(e){
          if(n)throw new Error('Роль сохранена. Для применения к текущему заданию нажмите «Пауза», затем «Продолжить».');
          await load(card);
        }
      }
    }
  }
  function text(label){return names[label]||label||''}
  const modal=el('integrations'),panel=el('integration-body'),notice=el('integration-status');
  el('integration-close').onclick=()=>modal.close();
  modal.onclose=()=>panel.replaceChildren();
  function show(title){
    el('integration-title').textContent=title;notice.textContent='';panel.replaceChildren();
    if(!modal.open)modal.showModal();
  }
  function action(parent,label,run){
    const b=node('button','',label);b.type='button';parent.append(b);
    b.onclick=async()=>{b.disabled=true;notice.textContent='';try{await run()}catch(e){notice.textContent=e.message}finally{b.disabled=false}};
    return b;
  }
  el('dev-library').onclick=()=>openAgentLibrary({
    action,show,panel,notice,modal,base,post,selected,routesFor,
    bindTools(draft){
      toolConsent.checked=false;toolSets.set(currentDialog(),draft);sync();
      const strip=el('roles');strip.querySelectorAll('.mcp-card').forEach(b=>b.remove());teamCard(strip);
    }
  }).catch(e=>{notice.textContent=e.message});
  async function showMCP(){
    closeRolePicker();show('Роль MCP · Инструменты команды');
    if(!supported){notice.textContent='Сначала выберите рабочую папку.';return}
    const dialog=currentDialog(),draft={...selected()};
    function render(servers){
      panel.replaceChildren(node('p','muted','Подключайте только доверенные программы. Они запускаются на этом ПК с вашими правами. При отправке задачи разрешение распространяется на Прораба и всех исполнителей. Результаты могут попасть в выбранные модели.'));
      const active=new Set(servers.map(s=>s.ID).filter(Boolean));
      for(const name in draft)if(!active.has(draft[name]))delete draft[name];
      for(const s of servers){
        const box=node('section');panel.append(box);
        const head=node('div','integration-head');head.append(node('strong','',s.Name+' · '+s.Command));box.append(head);
        action(head,s.ID?'Отключить':'Запустить',async()=>render(await api('/api/mcp',{method:'POST',body:{Server:s.Name,Fingerprint:s.Fingerprint,Disconnect:!!s.ID}})));
        if(s.ID&&!s.Tools?.length)box.append(node('span','muted','Сервер не предоставил инструменты'));
        for(const t of s.Tools||[]){
          const label=node('label'),check=node('input'),name=t.function.name;
          check.type='checkbox';check.checked=draft[name]===s.ID;
          check.onchange=()=>{
            if(check.checked&&draft[name]&&draft[name]!==s.ID){check.checked=false;notice.textContent='Инструмент с таким именем уже выбран';return}
            if(check.checked)draft[name]=s.ID;else delete draft[name];
          };
          label.append(check,' '+name,node('div','muted',t.function.description));box.append(label);
        }
      }
      const editor=node('details');editor.open=!servers.length;
      editor.append(node('summary','','Настроить серверы stdio'));
      const input=node('textarea');input.rows=6;input.spellcheck=false;input.disabled=true;
      input.placeholder='{"demo":{"command":"python","args":["C:/Tools/demo.py"]}}';
      editor.append(node('p','muted','Объект mcpServers из settings.json. Пример для локального сервера'),node('code','',input.placeholder),input);
      let original;
      editor.ontoggle=async()=>{
        if(!editor.open||original!==undefined)return;
        try{
          const doc=JSON.parse((await api('/api/settings')).text);
          original=JSON.stringify(doc.mcpServers||{});input.value=JSON.stringify(doc.mcpServers||{},null,2);input.disabled=false;
        }catch(e){notice.textContent=e.message}
      };
      action(editor,'Сохранить список серверов',async()=>{
        if(input.disabled)return;
        const doc=JSON.parse((await api('/api/settings')).text);
        if(JSON.stringify(doc.mcpServers||{})!==original)throw new Error('Настройки обновлены. Откройте список заново.');
        const configs=JSON.parse(input.value);
        if(!configs||Array.isArray(configs)||typeof configs!=='object'||Object.values(configs).some(c=>!c?.command||typeof c.command!=='string'||(c.args&&!Array.isArray(c.args))))throw new Error('Каждому серверу нужен command и массив args.');
        doc.mcpServers=configs;
        await api('/api/settings',{method:'POST',body:{text:JSON.stringify(doc,null,2)}});
        render(await api('/api/mcp'));notice.textContent='Список сохранён. Запустите нужные серверы.';
      });
      panel.append(editor);
      action(panel,'Применить к команде',()=>{
        if(Object.keys(draft).length>32)throw new Error('Выберите до 32 инструментов');
        toolSets.set(dialog,draft);sync();
        const strip=el('roles');strip.querySelectorAll('.mcp-card').forEach(b=>b.remove());
        teamCard(strip);modal.close();
      }).className='primary';
    }
    try{render(await api('/api/mcp'))}catch(e){notice.textContent=e.message}
  }
  el('role-mcp').onclick=showMCP;
  function setExtra(dialog,change){
    if(dialog!==currentDialog())throw Error('Диалог изменился. Откройте настройки заново.');
    extraRoles.set(dialog,{...extras(),...change});
    sshConsent.checked=false;
    const strip=el('roles');
    strip.querySelectorAll('.mcp-card').forEach(b=>b.remove());
    teamCard(strip);sync();modal.close();
  }
  function showImage(){
    closeRolePicker();show('Генератор изображений');
    const dialog=currentDialog();
    panel.append(node('p','','Прораб и исполнители смогут вызвать generate_image. Результат появится в чате, где можно скачать PNG. Один рисунок на задание.'));
    panel.append(node('p','access-warning','Описания отправляются в Codex на этом ПК через аккаунт ChatGPT. Расходуется лимит подписки. Для подключения войдите в Codex через ChatGPT.'));
    if(extras().image)action(panel,'Отключить генератор',()=>setExtra(dialog,{image:false}));
    else action(panel,'Проверить вход и подключить',async()=>{
      await api('/api/role-image-status');
      setExtra(dialog,{image:true});
    }).className='primary';
  }
  function showSSH(){
    closeRolePicker();show('SSH · Сервер для команды');
    const dialog=currentDialog(),old=extras().SSH||{},grid=node('section','ssh-fields');
    function field(name,value,placeholder){
      const label=node('label','',name),input=node('input');
      input.value=value||'';input.placeholder=placeholder;input.autocomplete='off';
      label.append(input);grid.append(label);return input;
    }
    const host=field('Адрес сервера',old.Host,'server.example.org'),port=field('Порт',old.Port||22,'22'),
      user=field('Пользователь',old.User,'deploy'),key=field('Имя ключа в ~/.ssh',old.Key,'По умолчанию или агент');
    panel.append(grid,node('p','muted','Системный OpenSSH, Linux / sh. Сначала проверьте отпечаток сервера в терминале и настройте вход по ключу. Пароль и содержимое ключа сюда не вводите.'));
    panel.append(node('p','access-warning','После вашего разрешения все модели команды смогут выполнять любые команды с правами выбранного пользователя. Вывод может содержать секреты. Используйте отдельную учётную запись с минимальными правами.'));
    action(panel,'Выбрать сервер',()=>{
      const SSH={Host:host.value.trim(),User:user.value.trim(),Key:key.value.trim(),Port:Number(port.value)};
      if(!/^[a-z0-9][a-z0-9._:-]*$/i.test(SSH.Host)&&!/^:[a-f0-9:]+$/i.test(SSH.Host)||!Number.isInteger(SSH.Port)||SSH.Port<1||SSH.Port>65535||
         !/^[a-z0-9_][a-z0-9_.-]{0,63}$/i.test(SSH.User)||SSH.Key&&!/^[a-z0-9_][a-z0-9_.-]{0,63}$/i.test(SSH.Key))throw Error('Проверьте адрес, пользователя, порт и имя файла ключа.');
      setExtra(dialog,{SSH});
    }).className='primary';
    if(old.Host)action(panel,'Убрать сервер из команды',()=>setExtra(dialog,{SSH:undefined}));
  }
  el('role-image').onclick=showImage;
  el('role-ssh').onclick=showSSH;
  const fetching=new WeakSet();
  async function picture(item){
    const box=item.el;
    if(!box||!item.imageRun||fetching.has(box)||box.querySelector('.generated-picture'))return;
    fetching.add(box);
    try{
      const res=await fetch('/api/role-image/'+encodeURIComponent(item.imageRun),{headers:{'X-Agentum-Token':token}});
      if(!res.ok||res.headers.get('Content-Type')!=='image/png')return;
      const reader=new FileReader();
      reader.onload=()=>{
        if(!box.isConnected||box.querySelector('.generated-picture'))return;
        const follow=nearBottom(),panel=node('figure','generated-picture'),img=node('img'),link=node('a','','Скачать PNG');
        img.alt='Сгенерированное изображение';img.src=link.href=reader.result;
        link.download='Agentum-'+item.imageRun+'.png';
        panel.append(img,link);box.append(panel);
        if(follow)img.onload=()=>{el('messages').scrollTop=el('messages').scrollHeight};
      };
      reader.readAsDataURL(await res.blob());
    }catch(e){status().textContent='Не удалось загрузить изображение'}
    finally{fetching.delete(box)}
  }
  const link=body=>api('/api/operator-link',{method:'POST',body});
  el('operator-link').onclick=async()=>{
    show('Оператор · Локальный MCP-сервер');
    try{
      const info=await link({Action:'status'});
      const roster=activeTeam();
      if(info.enabled){
        panel.append(node('p','','Подключён · '+info.roles.join(' / ')));
        action(panel,'Отозвать ключ',async()=>{await link({Action:'off'});el('operator-link').click()});
        for(const id of (info.jobs||[]).slice(-12).reverse()){
          action(panel,'Показать в чате · '+id.slice(0,8),async()=>{
            const j=await api(base+'/'+id+'?chat=1');
            if(!thread().some(m=>m.job===id)){
              thread().push({kind:'note',who:'Бот',text:j.Spec.Goal},{kind:'answer',who:'Оператор · '+info.roles[0],job:id,project:info.project,text:''});
              renderThread(true);saveDialogs();
            }
            modal.close();cards.get(id)?.el.scrollIntoView({block:'center'});
          });
        }
        return;
      }
      panel.append(node('p','','Команда · '+roster.join(' / ')),node('p','muted','Ключ позволит приложению на этом ПК запускать задачи и получать ответы до перезапуска или отзыва. Вызовы могут расходовать токены. Инструменты роли MCP, вложения и файлы проекта боту не передаются.'));
      const view=await api(base+'?catalog=1'),routes=routesFor(view,roster);
      const remote=roster.filter(n=>routes.get(n).Class!=='local');
      const check=node('input');check.type='checkbox';
      if(remote.length){
        const label=node('label');label.append(check,' Разрешаю отправлять задачи бота моделям вне ПК · '+remote.join(', '));panel.append(label);
      }
      action(panel,'Создать ключ для бота',async()=>{
        if(!roster.length||!state.main)throw new Error('Выберите главную роль');
        if(remote.length&&!check.checked)throw new Error('Подтвердите передачу данных выбранным моделям');
        const result=await link({Action:'on',Project:view.Project,Roles:roster,External:remote.length>0,Targets:Object.fromEntries(roster.map(n=>[n,routes.get(n).Binding]))});
        const code=node('textarea');code.readOnly=true;code.rows=3;code.value=JSON.stringify(result);
        panel.replaceChildren(node('p','','Вставьте строку в окно запуска бота. Ключ показывается один раз. Не отправляйте его в Telegram.'),code);
        action(panel,'Копировать подключение',async()=>{await navigator.clipboard.writeText(code.value);notice.textContent='Скопировано'});
      }).className='primary';
    }catch(e){notice.textContent=e.message}
  };
  function routesFor(view,team){
    const routes=new Map();
    for(const name of team){
      const role=view.Catalog?.Roles?.find(r=>r.Name===name);
      const route=view.Catalog?.Models?.find(m=>m.Ref===role?.Model);
      if(!route)throw new Error('Модель роли «'+name+'» недоступна. Проверьте настройки провайдера или узла.');
      routes.set(name,route);
    }
    return routes;
  }
  function button(parent,label,action){
    const b=node('button','',label);b.type='button';parent.append(b);
    b.onclick=async()=>{b.disabled=true;try{await action()}catch(e){status().textContent=e.message}finally{b.disabled=false}};
  }
  Object.assign(names,{
    step_limit:'Достигнут лимит шагов агента',no_progress:'Остановлено повторяющееся действие без прогресса',
    blender_busy:'Другой этап работает с открытой сценой Blender',blender_error:'Не удалось загрузить сцену Blender',
    response_size:'Ответ модели превысил 128 КиБ за одно обращение',
    mcp_disconnected:'Подключение MCP изменилось. Подключите инструменты заново.',
    audit_skipped:'Локальный разбор недоступен. Приёмка продолжится по материалам проекта.',
    environment:'Не удалось запустить проверку на ПК. Исправьте причину в журнале и нажмите «Продолжить».',
    verifying:'Локальная проверка',check_failed:'Проверка не пройдена',review_failed:'Замечания приёмки',
    repair_unchanged:'Агент не изменил файлы. Нужна доработка.',repair_limit:'Лимит автоисправлений. Проверьте журнал.',
    repair_repeated:'Та же ошибка после нескольких исправлений. Автоматические повторы остановлены.',
    strategy_changed:'Прораб сменил стратегию',compact:'Краткое решение',by_file:'Реализация по частям',
    first_token_timeout:'Истекло ожидание первого токена',stream_idle:'Модель перестала передавать данные',
    run_timeout:'Истекло время выполнения попытки',provider_error:'Ошибка провайдера',
    thinking_rejected:'Сервер отклонил режим «Без рассуждений». Выберите «Авто» и нажмите «Продолжить».',
    parallel_limit:'Ожидание свободного места в команде',resource_limited:'Недостаточно ресурсов узла',
    waiting:'Ожидание первого токена',writing:'Генерация',tool:'Вызов инструмента',thinking:'Обработка запроса'
  });
  const stage=t=>({plan:'Планирование',peer:'Взаимопроверка',review:'Приёмка',verify:'Запуск и тесты',repair:'Исправление',audit:'Локальный разбор',route:'Смена стратегии'})[t.Kind]||t.id;
  const liveFor=(j,t)=>j.Live?.find(v=>v.Task===t.id);
  const spent=a=>(a?.Input||0)+(a?.Output||0);
  const doneCount=t=>(t.Attempts||[]).reduce((n,a)=>n+spent(a),0);
  function duration(t,total=false){
    const a=t.Attempts?.at(-1);
    if(!a)return '';
    const end=t.State==='running'?Date.now():Date.parse(a.End);
    const sec=Math.max(0,Math.floor((end-Date.parse(total?t.Attempts[0].Start:a.Start))/1000));
    return Math.floor(sec/60)+' мин '+sec%60+' с';
  }
  const speedLabel=v=>v?.Generated>0?'≈ '+(v.Speed||0).toLocaleString('ru-RU',{minimumFractionDigits:1,maximumFractionDigits:1})+' ток/с':'— ток/с';
  function supervisorInfo(j){
    const roleMinutes=j.Team[j.Spec.Lead]?.Limits?.checkMinutes??5;
    const minutes=roleMinutes&&(j.Optimization?.Mode==='custom'||roleMinutes===5)?j.Optimization?.Minutes??roleMinutes:roleMinutes;
    if(!minutes||!j.Tasks.some(t=>t.Kind==='work'&&t.State==='running'))return '';
    if(j.Live?.some(v=>v.Task==='@supervisor'))return 'Прораб проверяет работу команды…';
    const starts=j.Tasks.filter(t=>t.Kind==='work'&&t.State==='running').map(t=>Date.parse(t.Attempts[t.RetryFrom||0].Start));
    const since=Math.max(Math.min(...starts),Date.parse(j.Checks?.at(-1)?.At||'1970-01-01'));
    const sec=Math.max(0,Math.ceil((since+minutes*60000-Date.now())/1000));
    return 'Контроль · через '+Math.floor(sec/60)+' мин '+sec%60+' с';
  }
  function stageState(j,t){
    if(t.State==='held')return 'Этап на паузе';
    if(t.State==='done'&&t.Reason)return text(t.Reason);
    if(j.State==='waiting_input'&&t.Kind==='plan')return 'Ждёт ответа';
    if(t.State==='running'){
      const live=liveFor(j,t);
      if(t.Attempts?.at(-1)?.FormatOnly)return 'Исправляет формат ответа';
      if(t.Kind==='verify')return live?.Tools?.[0]||'Локальная проверка';
      if(live?.Phase==='thinking'&&live.Thinking?.Text)return live.Thinking.Loop?'Возможен цикл':'Рассуждает';
      return text(live?.Phase||'waiting');
    }
    if(t.State==='ready'&&t.Reason==='invalid_output'&&t.Attempts?.at(-1)?.CanFormat)return 'Ожидает исправления формата';
    if(t.State==='ready'&&t.Attempts?.length&&t.Reason)return 'Повтор · '+(t.Attempts.length+1);
    if(t.State==='ready'&&j.State==='waiting_plan')return 'Согласование';
    if(t.State==='ready'&&j.State==='paused')return 'Пауза';
    if(t.State==='ready'&&t.depends?.some(id=>j.Tasks.find(p=>p.id===id)?.State!=='done'))return 'Ждёт результат';
    return text(t.State);
  }
  function stageMeter(j,t,bar){
    // Confirmed milestones only. There is no model-supplied completion ratio.
    const active=liveFor(j,t);
    const value=t.State==='done'&&!(t.Kind==='plan'&&j.State==='waiting_input')?3:
      t.State==='running'?(active?.Phase&&active.Phase!=='waiting'?2:1):0;
    bar.max=3;bar.value=value;
    bar.title=['Нет выполненных шагов','Запрос отправлен','Модель начала ответ','Результат получен'][value];
    bar.setAttribute('aria-label',stage(t)+' · '+stageState(j,t));
    bar.setAttribute('aria-valuetext',bar.title);
  }
  const effortLabel=value=>value==='auto'?'Авто':REASONING_EFFORTS.find(e=>e.value===value)?.label||value;
  function inspectStage(box,j,t){
    const a=t.Attempts?.at(-1),v=liveFor(j,t),model=a?.Model||j.Team[t.agent]?.Model;
    const tokens=doneCount(t)+spent(v);
    const info=[model,a?.Worker,stageState(j,t),a?'Этап '+duration(t,true):'',a?'Попытка '+t.Attempts.length+' · '+duration(t):'',
      tokens?(v||t.Attempts?.some(x=>x.Estimated)?'≈ ':'')+tokenCount(tokens)+' ток.':''].filter(Boolean);
    if(t.Strategy)info.push(text(t.Strategy));
    if(a?.Reasoning)info.push((a.AutoEffort?'Автовыбор · ':'Режим попытки · ')+effortLabel(a.Reasoning));
    const actor=j.Team[t.agent];
    if(t.State==='running'&&a?.Reasoning&&(!a.AutoEffort||actor.Reasoning)&&a.Reasoning!==(actor.Reasoning||'auto')){
      info.push('Следующая попытка · '+effortLabel(actor.Reasoning||'auto')+'. Чтобы применить сейчас, нажмите «Пауза», затем «Продолжить».');
    }
    if(['paused','blocked'].includes(j.State)&&t.State!=='done'&&j.Spec.ChatRoles?.includes(actor.Name)){
      const role=state.roles.find(r=>r.localReasoning&&r.name===actor.Name&&r.model===actor.Model);
      if(role)info.push('После продолжения · '+effortLabel(role.reasoning||'auto'));
    }
    if(v&&t.Kind!=='verify')info.push(speedLabel(v),'Выход ≈ '+tokenCount(v.Generated)+' ток.');
    else if(a?.Speed)info.push('Средняя за попытку '+a.Speed.toFixed(1)+' ток/с');
    if(v?.Tools?.length)info.push('Выполняется · '+v.Tools.join(', '));
    if(v?.LastActivity&&v.Phase!=='waiting'){
      const idle=Math.floor((Date.now()-Date.parse(v.LastActivity))/1000);
      if(idle>3)info.push('Без новых данных '+idle+' с');
    }
    if(t.Reason)info.push(text(t.Reason));
    box.querySelector('.flow-stats').textContent=info.join(' · ');
    const preview=box.querySelector('.flow-preview');
    showThinking(box,v?.Thinking||{Ignored:a?.ThinkingIgnored},preview);
    if(!box.querySelector('.stage-history')&&t.Attempts?.length){
      const history=node('details','stage-history');
      history.append(node('summary','','История попыток · '+t.Attempts.length));
      for(const [i,attempt] of t.Attempts.entries()){
        const label=[(i+1)+'. '+clock(attempt.Start),attempt.Reasoning&&effortLabel(attempt.Reasoning),text(attempt.Strategy),text(attempt.Reason)||text(i===t.Attempts.length-1?t.State:'done'),attempt.Tools?.join(', ')].filter(Boolean);
        if(attempt.Model)label.push(attempt.Model);
        if(attempt.Rounds)label.push('Запросов к модели · '+attempt.Rounds);
        if(attempt.FormatOnly)label.push('Только формат');
        history.append(node('div','',label.join(' · ')));
        if(attempt.WorkerDir)history.append(node('div','dev-path','Рабочая копия · '+attempt.WorkerDir));
        rejectedReply(history,attempt);
      }
      box.insertBefore(history,preview);
    }
    let value=v?.Text||t.Result||'';
    if(v?.Text&&t.Kind!=='verify'){
      // Decode complete escapes only. The last JSON string is often partial.
      const fields=[...value.matchAll(/"(result|report|summary|prompt|content|path|question)"\s*:\s*"((?:[^"\\]|\\.)*)/g)];
      const field=fields.at(-1);
      if(field){
        try{value=JSON.parse('"'+field[2]+'"')}catch{value=field[2]}
        const path=fields.findLast(x=>x[1]==='path');
        if(path&&field[1]==='content')value=path[2]+'\n'+value;
      }else if(value.trimStart().startsWith('{'))value='';
    }
    if(!value&&v?.Phase==='thinking'&&!v.Thinking?.Text)value='Идёт обработка. Текст рассуждений недоступен.';
    if(preview.textContent!==value){
      const follow=preview.scrollHeight-preview.scrollTop-preview.clientHeight<30;
      preview.textContent=value;
      if(follow&&v)preview.scrollTop=preview.scrollHeight;
    }
    preview.hidden=!value;
  }
  function focusStage(card,id){
    const view=card.el.querySelector('.flow-scroll');
    if(!view){card.el.scrollIntoView({block:'center'});return}
    const box=[...view.querySelectorAll('.flow-node')].find(n=>n.dataset.task===id);
    if(!box)return;
    if(card.focusTask!==id)box.click();
    view.scrollLeft=box.offsetLeft-view.clientWidth/2+box.offsetWidth/2;
    view.scrollTop=box.offsetTop-view.clientHeight/2+box.offsetHeight/2;
    box.focus({preventScroll:true});
  }
  function totals(j){
    const all=j.Tasks||[],hasPlan=all.some(t=>t.Kind==='work');
    const total=all.length+(hasPlan&&!terminal.has(j.State)&&!all.some(t=>t.id==='review')?1:0);
    const complete=hasPlan?all.filter(t=>t.State==='done').length:0;
    return {all,hasPlan,total,complete,pct:total?Math.round(100*complete/total):0};
  }
  function paintDock(){
    const dock=el('run-dock');
    const jobs=[...cards.values()].filter(c=>c.el.isConnected&&c.data&&!c.done&&c.data.Spec.Mode!=='single').reverse();
    dock.hidden=!jobs.length;
    for(const b of [...dock.children])if(!jobs.some(c=>c.item.job===b.dataset.job))b.remove();
    for(const card of jobs){
      const j=card.data,{all,hasPlan,total,complete,pct}=totals(j);
      let b=[...dock.children].find(x=>x.dataset.job===j.ID);
      if(!b){
        b=node('button','dock-job');b.type='button';b.dataset.job=j.ID;
        b.append(node('b'),node('progress'),node('span'),node('small','','К графу ↗'));dock.append(b);
      }
      const active=all.filter(t=>t.State==='running'||t.State==='failed');
      const label=active.map(t=>j.Team[t.agent].Name+' · '+stage(t)+' · '+stageState(j,t)).join('  /  ');
      b.title=j.Spec.Goal;
      b.lastChild.textContent=j.Spec.Quick||j.Spec.RunOnly?'К задаче ↗':'К графу ↗';
      b.firstChild.textContent=hasPlan?pct+'% · '+complete+'/'+total:'План';
      b.querySelector('span').textContent=label||text(j.State);
      const bar=b.querySelector('progress');bar.max=total||1;bar.value=complete;
      bar.setAttribute('aria-label','Завершено этапов');
      b.onclick=()=>{
        const id=(active[0]||all.find(t=>t.State!=='done')||all.at(-1))?.id;
        if(id)focusStage(card,id);
        card.el.querySelector('.run-progress')?.scrollIntoView({block:'start'});
      };
    }
  }
  function overall(j,card){
    const wrap=node('div','run-progress');
    const counts=node('div','run-total');
    const {all,hasPlan,total,complete,pct}=totals(j);
    counts.append(node('b','',hasPlan?'Этапы · '+complete+' из '+total:'Подготовка плана'),
      node('span','muted',hasPlan?pct+'%':'Объём пока неизвестен'));
    wrap.append(counts);
    const track=node('div','run-track');
    track.setAttribute('role','group');track.setAttribute('aria-label','Перейти к этапу');
    for(const t of all){
      const b=node('button','');b.type='button';b.dataset.state=t.State;
      b.title=stage(t)+' · '+j.Team[t.agent].Name+' · '+stageState(j,t);
      b.setAttribute('aria-label',b.title);b.onclick=()=>focusStage(card,t.id);track.append(b);
    }
    if(total>all.length){
      const next=node('button');next.disabled=true;next.title='Приёмка после завершения всех поручений';track.append(next);
    }
    wrap.append(track);
    const links=node('div','run-workers');
    for(const t of all.filter(t=>t.State==='running'||t.State==='failed'||t.State==='ready'&&t.Reason)){
      const b=node('button');b.type='button';b.dataset.task=t.id;
      b.onclick=()=>focusStage(card,t.id);links.append(b);
    }
    wrap.append(links,node('div','supervisor-next muted'));
    if(j.Checks?.length){
      const log=node('details','supervisor-log');
      log.append(node('summary','',clock(j.Checks.at(-1).At)+' · '+j.Checks.at(-1).Summary));
      for(const check of j.Checks.slice().reverse())log.append(node('div','',clock(check.At)+' · '+check.Summary+' · '+tokenCount(spent(check))+' ток.'));
      wrap.append(log);
    }
    return wrap;
  }
  function updateLive(card){
    const j=card.data;
    if(j.Spec.Mode==='single'&&j.State==='running'){
      const box=card.el.querySelector('.msg-body'),now=j.Live?.[0];
      if(box&&now)box.textContent=now.Text||now.Tools?.at(-1)||'Готовлю ответ…';
    }
    const live=j.Live?.find(v=>v.Phase==='verifying'),consoleBox=card.el.querySelector('.dev-console');
    if(consoleBox){
      consoleBox.hidden=!live;
      if(live){
        const tail=[live.Tools?.[0],live.Text].filter(Boolean).join('\n');
        if(tail!==consoleBox.textContent){consoleBox.textContent=tail;consoleBox.scrollTop=consoleBox.scrollHeight}
      }
    }
    const next=card.el.querySelector('.supervisor-next');
    if(next)next.textContent=supervisorInfo(j);
    for(const row of card.el.querySelectorAll('.team-owner')){
      const task=j.Tasks.find(t=>t.id===row.dataset.task);
      row.querySelector('span').textContent=stageState(j,task);
    }
    for(const box of card.el.querySelectorAll('.flow-node')){
      const t=j.Tasks.find(t=>t.id===box.dataset.task);
      box.querySelector('small').textContent=t.State==='running'&&liveFor(j,t)?.Generated?speedLabel(liveFor(j,t)):stageState(j,t);
      stageMeter(j,t,box.querySelector('progress'));
      if(t.id===card.focusTask)inspectStage(card.el.querySelector('.flow-inspect'),j,t);
    }
    for(const b of card.el.querySelectorAll('.run-workers button')){
      const t=j.Tasks.find(t=>t.id===b.dataset.task);
      b.textContent=[j.Team[t.agent].Name+' · '+stage(t),stageState(j,t),duration(t,true),t.State==='running'?speedLabel(liveFor(j,t)):'',text(t.Reason)].filter(Boolean).join(' · ');
    }
  }
  function paintRoles(){
    paintDock();
    const byName=new Map(),panel=el('drawer-workflow');
    for(const card of cards.values()){
      const j=card.data;
      if(!j||!card.el.isConnected)continue;
      for(const t of j.Tasks){
        const agent=j.Team[t.agent];
        if(!agent)continue;
        if(!byName.has(agent.Name))byName.set(agent.Name,[]);
        byName.get(agent.Name).push({j,t,card,agent,v:liveFor(j,t)});
      }
    }
    panel.hidden=true;
    for(const box of el('roles').querySelectorAll('[data-role]')){
      const r=state.roles.find(role=>role.name===box.dataset.role);
      if(!r)continue;
      const rows=byName.get(r.name)||[];
      const rank=({t,j})=>t.State==='running'?0:terminal.has(j.State)?5:t.State==='failed'?1:
        t.State==='ready'&&t.Reason?2:t.State==='ready'?3:4;
      rows.sort((a,b)=>rank(a)-rank(b)||Date.parse(b.j.Created)-Date.parse(a.j.Created)||
        Date.parse(b.t.Attempts?.at(-1)?.Start||0)-Date.parse(a.t.Attempts?.at(-1)?.Start||0));
      const first=rows[0],watching=state.drawerRole===r.name;
      if(!first&&!box.dataset.flow)continue;
      const display={...r},busy=rows.filter(x=>x.t.State==='running');
      if(first){
        box.dataset.flow='1';
        const {j,t,v,agent}=first;
        const roleTotal=[...cards.values()].reduce((sum,entry)=>{
          const job=entry.data;
          if(!job||!entry.el.isConnected)return sum;
          const own=id=>job.Team?.[id]?.Name===r.name;
          const attempts=[...(job.PriorReview||[]),...job.Tasks.flatMap(t=>t.Attempts||[])];
          return sum+attempts.reduce((n,a)=>n+(own(a.Agent)?spent(a):0),0)+(own(job.Spec.Lead)?(job.Checks||[]).reduce((n,c)=>n+spent(c),0):0);
        },0);
        display.spent=(r.spent||0)+roleTotal+rows.reduce((n,x)=>n+spent(x.v),0);
        display.estimated=rows.some(x=>x.v||x.t.Attempts?.some(a=>a.Estimated));
        if(!r.busy&&(!terminal.has(j.State)||mode()!=='single'&&j.Spec.Mode===mode())){
          display.busy=busy.length>0;
          display.stageStatus=stageState(j,t)+' · '+stage(t)+(busy.length>1?' +'+(busy.length-1):'');
          display.taskSpent=doneCount(t)+spent(v);
          display.contextUsed=spent(v||t.Attempts?.at(-1));
          display.contextModel=agent.Model;
          if(display.busy){
            display.statusNote='';
            display.speed=speedLabel(v);
          }
        }
      }else delete box.dataset.flow;
      const badge=box.querySelector('.role-card-status');
      if(badge){
        badge.textContent=busy.length?'В работе':r.status==='online'?'Online':r.status==='steady'?'Проверить':'Offline';
        badge.className='role-card-status '+(busy.length?'online':r.status);
        badge.title=busy.length?'Оркестрация · '+first.agent.Model:r.statusNote||'';
      }
      const signature=JSON.stringify([display.stageStatus,display.spent,display.contextUsed,display.taskSpent,display.estimated,display.speed]);
      if(box.dataset.metrics!==signature){
        box.querySelector('.role-counters')?.replaceWith(roleCounters(display,false));
        box.dataset.metrics=signature;
      }
      let line=box.querySelector('.role-stage');
      if(first&&display.stageStatus&&!terminal.has(first.j.State)&&first.t.State!=='done'){
        if(!line){line=node('span','role-stage');box.append(line)}
        line.textContent=first.t.prompt;line.title=first.t.prompt;
      }else line?.remove();
      if(!watching)continue;
      el('drawer-counters').replaceChildren(roleCounters(display,true));
      if(!first)continue;
      panel.hidden=false;
      const key=r.name+JSON.stringify(rows.map(x=>[x.j.ID,x.j.Version,x.t.id]));
      if(panel.dataset.key!==key){
        panel.dataset.key=key;
        panel.replaceChildren(node('strong','','Оркестрация · этапов '+rows.length));
        for(const {j,t,card} of rows){
          const detail=node('details','role-stage-info');
          detail.open=t.State==='running'||rows[0].t===t;
          detail.append(node('summary','',stage(t)+' · '+stageState(j,t)),node('div','',t.prompt),node('div','flow-stats'),node('pre','flow-preview'));
          const b=node('button','','К этапу на графе');b.type='button';
          b.onclick=()=>{closeRoleDrawer();focusStage(card,t.id);card.el.querySelector('.run-progress')?.scrollIntoView({block:'start'})};
          detail.append(b);panel.append(detail);
        }
      }
      panel.querySelectorAll('.role-stage-info').forEach((detail,i)=>{
        const {j,t}=rows[i];
        detail.querySelector('summary').textContent=stage(t)+' · '+stageState(j,t);
        inspectStage(detail,j,t);
      });
    }
    if(panel.hidden && panel.childElementCount){
      panel.replaceChildren();
      delete panel.dataset.key;
    }
  }
  function graph(j,card){
    const tasks=j.Tasks||[],byID=new Map(tasks.map(t=>[t.id,t]));
    const parents=t=>t.depends?.length?t.depends:t.Kind==='work'?['plan']:[];
    const levels=new Map();
    function depth(t){
      if(!levels.has(t.id))levels.set(t.id,Math.max(-1,...parents(t).map(id=>depth(byID.get(id))))+1);
      return levels.get(t.id);
    }
    const columns=[];
    for(const t of tasks)(columns[depth(t)]??=[]).push(t);
    const height=Math.max(...columns.map(c=>c.length))*98;
    const view=node('div','flow-scroll'),canvas=node('div','flow-canvas');
    view.tabIndex=0;view.setAttribute('aria-label','Передача задач между агентами');
    canvas.style.width=columns.length*200-42+'px';canvas.style.height=height+'px';view.append(canvas);
    const svg=document.createElementNS('http://www.w3.org/2000/svg','svg');
    svg.setAttribute('aria-hidden','true');canvas.append(svg);
    const positions=new Map(),inspect=node('div','flow-inspect');
    inspect.hidden=true;card.inspect=inspect;
    columns.forEach((column,x)=>column.forEach((t,y)=>{
      const left=x*200,top=height*(y+.5)/column.length-39;
      positions.set(t.id,{left,top});
      const box=node('button','flow-node');box.type='button';
      box.style.left=left+'px';box.style.top=top+'px';box.dataset.state=t.State;box.dataset.task=t.id;
      const actor=j.Team[t.agent]?.Name||t.agent;
      const title=t.Kind==='work'?t.id+' · '+t.prompt:stage(t);
      if(t.Reason&&t.State==='done')box.dataset.state='failed';
      const from=parents(t).map(id=>j.Team[byID.get(id).agent]?.Name).join(', ');
      box.title=(from?from+' → ':'')+actor+'\n'+title+'\n'+text(t.State);
      box.setAttribute('aria-pressed','false');
      box.onclick=()=>{
        for(const other of canvas.querySelectorAll('button'))other.setAttribute('aria-pressed','false');
        const active=card.focusTask!==t.id;
        card.focusTask=active?t.id:'';
        box.setAttribute('aria-pressed',String(active));inspect.hidden=!active;
        inspect.replaceChildren(node('strong','',(from?from+' → ':'')+actor+' · '+text(t.State)),
          node('div','',t.prompt),node('div','muted','Критерии · '+t.criteria));
        inspect.append(node('div','flow-stats'),node('pre','flow-preview'));
        inspectStage(inspect,card.data,t);
        const roleButton=node('button','','Открыть роль · '+actor);roleButton.type='button';
        roleButton.onclick=()=>openRoleDrawer(actor);
        if(state.roles.some(r=>r.name===actor))inspect.append(roleButton);
      };
      box.append(node('b','',actor),node('span','',title),node('small','',text(t.State)));
      box.append(node('progress','stage-progress'));
      canvas.append(box);
      if(card.focusTask===t.id){card.focusTask='';box.click()}
    }));
    for(const t of tasks)for(const id of parents(t)){
      const a=positions.get(id),b=positions.get(t.id);
      const x=a.left+158,y=a.top+39,u=b.left-2,v=b.top+39;
      const path=document.createElementNS(svg.namespaceURI,'path');
      const track=3+tasks.indexOf(t)%3*3;
      const route=u-x>50?'L'+(x+16)+' '+y+' V'+track+' H'+(u-16)+' V'+v+' H'+u:
        'C'+(x+24)+' '+y+' '+(u-24)+' '+v+' '+u+' '+v;
      path.setAttribute('d','M'+x+' '+y+' '+route+' m-5 -4 l5 4 -5 4');
      path.setAttribute('stroke',byID.get(id).State==='done'?'var(--accent)':'var(--muted)');
      svg.append(path);
    }
    return view;
  }
  const profiles={balanced:'Сбалансированный',quality:'Максимальное качество',economy:'Экономичный',custom:'Пользовательский'};
  let economySave=()=>{},economyPending=Promise.resolve(),loadID=0;
  function saveEconomy(){return economySave()}
  async function openEconomy(){
    const pane=el('pane-economy'),id=++loadID;
    economySave=()=>{};
    pane.replaceChildren(node('p','muted','Загрузка настроек проекта…'));
    if(!supported){pane.textContent='Выберите рабочую папку для настройки оркестрации.';return}
    try{
      await economyPending;
      const view=await api(base+'?catalog=1');
      if(id!==loadID)return;
      const values={...view.Optimization},fields={},states={};
      let version=values.Version,edit=0;
      const modeRow=node('div','eco-modes'),notice=node('p','muted eco-save','Автосохранение включено');
      const caption=node('p','muted');
      pane.replaceChildren(node('p','muted','Для выбранной рабочей папки. Применяется при запуске, согласовании плана и возобновлении задания. Общий объём работы не ограничен.'),modeRow,caption);
      function save(){
        const seq=++edit,settings={...values};
        notice.textContent='Сохранение…';
        economyPending=economyPending.then(async()=>{
          await post({Action:'optimize',Version:version,Optimization:settings},view.Project);
          version++;
          if(seq===edit)notice.textContent='Сохранено в проекте';
        }).catch(e=>{notice.textContent=e.message+' · откройте раздел повторно, чтобы обновить данные'});
        return economyPending;
      }
      economySave=save;
      function paint(){
        for(const [name,b] of Object.entries(states))b.setAttribute('aria-pressed',String(name===values.Mode));
        for(const [k,input] of Object.entries(fields)){
          if(input.type==='checkbox')input.checked=values[k];else input.value=values[k];
        }
        caption.textContent=({quality:'Проверяющий получает полные материалы. Расход может значительно вырасти.',balanced:'Краткая приёмка, выборочное чтение и локальный анализ при наличии подходящей роли.',economy:'Уменьшенная сводка и более редкий контроль работы.',custom:'Настройки заданы вручную.'})[values.Mode];
      }
      for(const [key,title] of Object.entries(profiles)){
        const b=node('button','ghost',title);b.type='button';b.dataset.mode=key;
        b.onclick=()=>{const model=values.LocalModel;Object.assign(values,view.Presets[key]||{Mode:key},{LocalModel:model});paint();save()};
        states[key]=b;modeRow.append(b);
      }
      function section(title){
        const group=node('section','eco-group');group.append(node('strong','',title));pane.append(group);return group;
      }
      function field(group,k,title,min,max){
        const input=node('input'),label=node('label','eco-option');
        input.type=min?'number':'checkbox';input.id='eco-'+k;
        if(min){input.min=min;input.max=max;input.required=true}
        input.onchange=()=>{
          if(!input.reportValidity()){input.value=values[k];return}
          values[k]=min?input.valueAsNumber:input.checked;values.Mode='custom';paint();save()
        };
        fields[k]=input;label.append(node('span','',title),input);group.append(label);
      }
      const context=section('Контекст приёмки');
      field(context,'Context','Ориентир для сводки, токенов',1024,128000);
      for(const [k,title] of Object.entries({OnDemand:'Читать файлы по запросу',Brief:'Краткие отчёты вместо полного проекта',Incremental:'Выделять изменения и зависимые файлы',Memory:'Использовать память проекта',Cache:'Повторно использовать неизменённый анализ'}))field(context,k,title);
      const local=section('Локальный помощник'),picker=node('select');
      picker.id='eco-LocalModel';picker.setAttribute('aria-label','Локальная модель');
      const choices=(view.Catalog.Models||[]).filter(m=>m.Class==='local').map(m=>m.Ref);
      picker.add(new Option('Автоматически из команды',''));
      for(const ref of new Set(choices))picker.add(new Option(ref,ref));
      if(values.LocalModel&&!choices.includes(values.LocalModel))picker.add(new Option(values.LocalModel+' · недоступна',values.LocalModel));
      picker.value=values.LocalModel;picker.onchange=()=>{values.LocalModel=picker.value;save()};
      local.append(picker,node('small','muted','Добавьте выбранную локальную модель в команду исполнителей. Если её нет, проверку проведёт назначенный проверяющий.'));
      for(const [k,title] of Object.entries({LocalReview:'Проверять код и совместимость модулей',Logs:'Разбирать ошибки и журналы',Summaries:'Готовить технические сводки'}))field(local,k,title);
      const control=section('Контроль работы');
      field(control,'Monitor','Вызывать Прораба только при отклонениях');
      field(control,'Minutes','Интервал контроля, мин',1,120);
      field(control,'Escalate','Неудачных исправлений до смены стратегии',1,3);
      control.append(node('small','muted','Отключённый в роли мониторинг остаётся выключенным. В готовых режимах индивидуальный интервал роли имеет приоритет.'));
      pane.append(notice);paint();
    }catch(e){if(id===loadID)pane.textContent=e.message}
  }
  function usagePanel(card,j){
    const rows=Object.entries(j.Usage||{});
    if(!rows.length&&!j.Optimization)return;
    const panel=node('details','eco-usage');
    panel.open=!!card.showUsage;panel.ontoggle=()=>{if(panel.isConnected)card.showUsage=panel.open};
    const sum=k=>rows.reduce((n,[,v])=>n+v[k],0);
    const total=sum('Input')+sum('Output');
    const approx=rows.some(([,v])=>v.Estimated)?'≈ ':'';
    panel.append(node('summary','',[profiles[j.Optimization?.Mode], 'Прораб '+approx+tokenCount(sum('Lead')), 'Команда '+approx+tokenCount(total)+' ток.'].filter(Boolean).join(' · ')));
    const table=node('table'),unknown=sum('Unknown')>0;
    const add=(tag,values)=>{const tr=node('tr');for(const v of values)tr.append(node(tag,'',String(v)));table.append(tr)};
    add('th',['Этап','Запросы','Ввод','Вывод','Локально','Облако','Сеть',...(unknown?['Прочее']:[]),'Прораб']);
    const labels={plan:'План',work:'Разработка',peer:'Взаимопроверка',repair:'Исправления',monitor:'Контроль',review:'Приёмка',audit:'Разбор',route:'Стратегия',format:'Формат'};
    const columns=['Calls','Input','Output','Local','Cloud','Network',...(unknown?['Unknown']:[]),'Lead'];
    for(const [kind,v] of rows)add('td',[labels[kind]||kind,...columns.map(k=>tokenCount(v[k]))]);
    add('th',['Итого',...columns.map(k=>tokenCount(sum(k)))]);
    panel.append(table,node('small','muted','Завершённые вызовы моделей. Расход Прораба входит в общий итог. Сеть включает LAN и узлы Agentum.'));
    if(j.Optimization)panel.append(node('p','muted','Локальный помощник · '+(j.Team[j.LocalAudit]?.Model||'не выбран')+(j.Memory?.Reused?' · анализ взят из кэша':'')));
    if(j.Memory?.Files&&j.Optimization?.Memory){
      const map=node('details','eco-files');map.append(node('summary','','Память проекта · карта файлов'));
      for(const [path,f] of Object.entries(j.Memory.Files)){
        map.append(node('div','',path+' · v'+f.Version+' · '+({new:'новый',changed:'изменён',affected:'зависит от изменений',same:'без изменений'})[f.Status]+' · '+(j.Team[f.Owner]?.Name||'исходник')));
        if(f.API)map.append(node('pre','',f.API));if(f.Imports?.length)map.append(node('small','muted','Зависимости · '+f.Imports.join(', ')));
      }
      if(j.Memory.Analysis)map.append(node('p','',j.Memory.Analysis));
      panel.append(map);
    }
    card.el.append(panel);
  }
  function rejectedReply(parent,attempt){
    if(!attempt.Diagnostic)return;
    parent.append(node('div','muted',attempt.Diagnostic));
    if(!attempt.Rejected)return;
    const raw=node('details','review-raw');
    raw.append(node('summary','','Показать отклонённый ответ'),node('pre','',attempt.Rejected));
    parent.append(raw);
  }
  function retryReviewPanel(card,j,review){
    const panel=node('section','dev-panel retry-review');
    const last=review.Attempts?.at(-1);
    panel.append(node('strong','','Продолжить с приёмки'),
      node('p','','План и результаты исполнителей сохранены. Файлов в черновике — '+(j.ExportFiles?.length||0)+'. Повторно создавать их не нужно.'));
    if(last?.Reason==='invalid_output'&&!last.Diagnostic)panel.append(node('p','','Старая версия не сохранила текст ответа. Проверяющий заново получит готовые материалы.'));
    if(last)rejectedReply(panel,last);
    const label=node('label','','Проверяющий'),select=node('select','review-agent');
    for(const id of j.Spec.Team){
      const a=j.Team[id];
      if(!a||a.Disabled)continue;
      const opt=node('option','',a.Name+' · '+a.Model);
      opt.value=id;opt.selected=id===review.agent;select.append(opt);
    }
    label.append(select);panel.append(label);
    const controls=node('div','chat-run-actions');
    const submit=async Action=>{
      if(!select.value)throw Error('Выберите проверяющего');
      try{
        await post({Action,Value:Action==='develop'?'allow-local-execution':'',Reviewer:select.value,ID:j.ID,Version:j.Version},card.item.project);
        await load(card);
      }catch(e){message.textContent=e.message;throw e}
    };
    const message=node('div','muted');
    button(controls,'Повторить только приёмку',()=>submit('resume'));
    panel.append(controls);
    if(j.ExportFiles?.length&&j.Spec.Pipeline!=='onboarding'){
      const tests=node('div','review-tests');
      tests.append(node('p','','Для этого задания разрешаю создать новую подпапку, установить зависимости, запустить код и тесты с моими правами и автоматически исправлять ошибки. Журнал получат выбранные модели.'),node('div','dev-path',workspace));
      button(tests,'Запустить тесты и исправления',()=>submit('develop'));
      panel.append(tests);
    }
    panel.append(message);card.el.append(panel);
  }
  function webPreview(panel,card,j){
    const box=node('section','web-preview'),controls=node('div','run-file-controls');
    const state=node('div','muted');
    box.append(node('strong','','Готовая веб-сборка'),node('div','dev-path',j.WebBuild),controls,state);
    panel.append(box);
    function render(url,opened=true){
      controls.replaceChildren();
      state.textContent=url?(opened?'Запущено на этом ПК · ':'Откройте в браузере · ')+url:
        'Проверка завершена. Открыть проект можно без повторной сборки. Сервер работает до остановки или закрытия Agentum.';
      async function change(stop){
        try{
          const result=await api(base+'/'+j.ID+'/preview',{method:'POST',headers:{'X-Agentum-Project':card.item.project},body:{Version:j.Version,Stop:stop}});
          render(result.url,result.opened);
        }catch(e){state.textContent=e.message}
      }
      button(controls,url?'Открыть ещё раз':'Открыть сборку в браузере',()=>change(false));
      if(url){
        button(controls,'Скопировать адрес',()=>navigator.clipboard.writeText(url));
        button(controls,'Остановить сервер',()=>change(true));
      }
    }
    render(j.PreviewURL);
  }
  function blenderPanel(card,j){
    if(!j.BlenderPath)return;
    const active=j.Development?.Blender;
    const resume=['paused','blocked'].includes(j.State)&&j.Development;
    if(!active&&!resume&&j.State!=='waiting_plan')return;
    const panel=node('section','dev-panel blender-panel');
    panel.append(node('strong','',active?'Фоновый Blender · контрольные точки':'Blender · отдельная копия для каждого этапа'),
      node('div','dev-path',j.BlenderPath));
    if(active)panel.append(node('p','','После каждого успешного вызова сохраняется версия сцены. Готовые файлы находятся в work, история этапов — в соседней папке checkpoints.'));
    else {
      const ready=(j.Tasks||[]).filter(t=>t.Kind==='work'&&t.State==='done').map(t=>t.id);
      if(ready.length)panel.append(node('p','','Готовые этапы сохранятся · '+ready.join(', ')));
      panel.append(node('p','','Разрешаю для этого задания запуск локального Blender и Python-кода агентов с моими правами. Вместо управления открытым окном каждый этап работает в фоновом процессе. Файлы и список объектов могут передаваться выбранным моделям.'));
      const msg=node('div','muted');
      button(panel,resume?'Продолжить в фоновом Blender':'Утвердить план и запустить в фоновом Blender',async()=>{
        try {
          await post({Action:resume?'resume':'develop',Value:resume?'':'allow-local-execution',ID:j.ID,Version:j.Version,Blender:true},card.item.project);
          await load(card);
        }catch(e){msg.textContent=e.message;throw e}
      });
      panel.append(msg);
    }
    card.el.append(panel);
  }
  function developmentPanel(card,j){
    if(j.Spec.Mode!=='developer'||!j.Spec.ChatRoles?.length||j.Spec.Pipeline==='onboarding')return;
    const dev=j.Development;
    if(dev){
      const panel=node('section','dev-panel'),runs=dev.Runs||[];
      const last=runs.at(-1),count=runs.length;
      const done=last?.Passed&&j.Stage!=='repair';
      panel.append(node('strong','',done?'Локальные проверки пройдены':'Локальная разработка'),
        node('span','muted',' · запусков '+count+' · исправлений '+dev.Repairs));
      if(last){
        if(j.WebBuild)webPreview(panel,card,j);
        const folder=node('div','dev-path',last.Directory);
        const copy=node('button','','Копировать путь к проекту');copy.type='button';
        copy.onclick=async()=>{try{await navigator.clipboard.writeText(last.Directory);copy.textContent='Скопировано'}catch{status().textContent=last.Directory}};
        panel.append(folder,copy);
      }
      const consoleBox=node('pre','dev-console');consoleBox.hidden=true;panel.append(consoleBox);
      for(const [i,run] of runs.entries()){
        if(!run.Steps?.length)continue;
        const details=node('details','dev-log');
        details.open=i===count-1;
        details.append(node('summary','','Запуск '+(i+1)+' · '+(run.Passed?'проверки пройдены':'есть ошибки')));
        if(i!==count-1)details.append(node('div','dev-path',run.Directory));
        for(const step of run.Steps){
          const item=node('details','dev-step');
          const ok=step.Status==='passed';item.dataset.state=step.Status;item.open=!ok;
          item.append(node('summary','',(ok?'✓ ':'× ')+step.Name+' · '+(step.Code>=0?'код '+step.Code:'ошибка')+(step.DurationMS?' · '+(step.DurationMS/1000).toFixed(1)+' с':'')));
          if(step.Output)item.append(node('pre','',step.Output));
          details.append(item);
        }
        panel.append(details);
      }
      card.el.append(panel);
    }
    if(j.State!=='waiting_plan'&&!(j.ExportFiles?.length&&(j.State==='needs_revision'||j.State==='waiting_release'&&!dev)))return;
    const consent=node('section','dev-panel dev-allow');
    consent.append(node('strong','','Полный цикл разработки на этом ПК'),
      node('p','','Для этого задания разрешаю запись в новые подпапки, загрузку зависимостей, запуск кода и тестов с моими правами. Проверенные сборки остаются на диске. Журнал ошибок доступен выбранным моделям.'),
      node('div','dev-path',workspace));
    if(j.Spec.MCP&&Object.keys(j.Spec.MCP).length)consent.append(node('p','','При повторной приёмке могут снова вызываться инструменты MCP.'));
    const clientTools=node('input');clientTools.type='checkbox';
    if(!j.Spec.RunOnly&&j.State==='waiting_plan'&&(j.ClientToolsAvailable||Object.values(j.Team).some(a=>/^Network\/[^/]+\/ClaudeCode\//.test(a.Model)))){
      const label=node('label','');
      clientTools.checked=!!card.allowClientTools;
      clientTools.onchange=()=>{card.allowClientTools=clientTools.checked};
      label.append(clientTools,' Разрешаю ChatGPT и Claude Code в этом задании читать и создавать файлы в отдельной копии на этом ПК, запускать сборку и тесты с моими правами и получать вывод команд.');
      consent.append(label,node('p','muted','На узле включите «Вызовы функций». Для MCP нужно отдельное разрешение при отправке задачи.'));
    }
    if(j.Spec.Pipeline==='maintenance')consent.append(node('p','muted','Для проверки Agentum дополнит копию доступными текстовыми исходниками проекта. Исключённые файлы и двоичные ресурсы могут потребоваться отдельно.'));
    const backend=node('select'),net=node('input'),netLabel=node('label');
    backend.setAttribute('aria-label','Среда проверки');
    backend.add(new Option('На этом ПК','local'));backend.add(new Option('Docker · изолированная проверка','docker'));
    const restricted=!!(j.Spec.RoleGrant||j.Spec.Desktop||Object.keys(j.Spec.MCP||{}).length);
    backend.options[1].disabled=restricted;
    backend.value=j.Development?.Sandbox?'docker':'local';
    backend.disabled=!!j.Development;
    net.type='checkbox';net.checked=!!j.Development?.SandboxNetwork;netLabel.append(net,' Разрешить сеть внутри контейнера, в том числе для загрузки зависимостей');
    const desc=consent.querySelector('p'),localNote=desc.textContent;
    backend.onchange=()=>{
      const docker=backend.value==='docker';
      clientTools.disabled=docker;if(docker)clientTools.checked=false;
      netLabel.hidden=!docker;
      desc.textContent=docker?'Временный контейнер с лимитами и без доступа к папкам ПК. Образ нужен локально. Поддерживаются проверки npm, Go и Python без браузерного запуска. Журнал ошибок доступен выбранным моделям.':localNote;
    };
    consent.append(backend,netLabel);backend.onchange();
    if(restricted)consent.append(node('p','muted','Для Docker создайте задание без MCP, интернета, SSH, генерации изображений и управления ПК.'));
    const auto=node('input');auto.type='checkbox';
    if(j.Spec.Pipeline==='maintenance'&&!j.Spec.RunOnly){
      const label=node('label');auto.checked=card.applyChoice!==false;
      auto.onchange=()=>{card.applyChoice=auto.checked};
      label.append(auto,' Применять правки в рабочей папке после успешных проверок. Доступен откат.');consent.append(label);
    }
    button(consent,j.Spec.RunOnly?'Проверить текущий проект':j.Spec.Quick?'Выполнить правку и проверить':j.State==='waiting_plan'?'Утвердить план и запустить полный цикл':'Запустить проверку и исправления',async()=>{
      await post({Action:'develop',Value:'allow-local-execution',Sandbox:backend.value==='docker',SandboxNetwork:backend.value==='docker'&&net.checked,ClientTools:clientTools.checked,AutoApply:auto.checked,ID:j.ID,Version:j.Version},card.item.project);
      await load(card);
    });
    card.el.append(consent);
  }
  function showFiles(card,j){
    const files=j.ExportFiles||[],draft=j.State!=='completed';
    if(!files.length&&!(j.Spec.Mode==='developer'&&!draft))return;
    const panel=node('section','run-files');
    const label=draft?'Черновик':'Принятые исходники';
    const info=node('div','run-file-status');
    const controls=node('div','run-file-controls');
    if(files.length){
      const list=node('details');
      list.append(node('summary','',label+' · файлов '+files.length),node('pre','',files.join('\n')));
      panel.append(list);
      info.textContent=j.Development?.Blender?'В копии и ZIP только текстовые файлы. Сцены и рендеры остаются в work.':j.Development?'В копии и ZIP только исходники. Результаты сборки остаются в папке проекта.':'Файлы хранятся в Agentum. Сохранение создаст отдельную подпапку в рабочей папке.';
      if(draft)info.textContent+=' Приёмка не завершена.';
      button(controls,draft?'Сохранить черновик в папку':'Сохранить исходники в папку',async()=>{
        const saved=await api(base+'/'+j.ID+'/save-copy',{method:'POST',headers:{'X-Agentum-Project':card.item.project},body:{Version:j.Version}});
        info.textContent='Исходники сохранены в '+saved.path;
        info.classList.add('saved');
        controls.firstElementChild.remove();
        button(controls,'Копировать путь к исходникам',()=>navigator.clipboard.writeText(saved.path));
      });
    }
    button(controls,draft?'Скачать черновик ZIP':'Скачать исходники ZIP',async()=>{
      const path=draft?'/draft?version='+j.Version:'/archive';
      const res=await fetch(base+'/'+j.ID+path,{headers:{'X-Agentum-Token':token}});
      if(!res.ok)throw new Error('Не удалось скачать файлы. Обновите задание и повторите.');
      const link=node('a');link.href=URL.createObjectURL(await res.blob());
      link.download='Agentum-'+(draft?'draft-':'')+j.ID+'.zip';
      link.click();setTimeout(()=>URL.revokeObjectURL(link.href),30000);
    });
    panel.append(info,controls);
    card.el.append(panel);
  }
  function teamBoard(card,j,previous){
    if(!j.Spec.Hybrid)return;
    const tasks=j.Tasks.filter(t=>t.Kind==='work'),notes=j.Messages||[];
    if(!tasks.length)return;
    const board=node('details','team-board');
    board.open=previous?.open??true;
    board.append(node('summary','','Доска команды · поручений '+tasks.length+' · сообщений '+notes.length));
    const rows=node('div','team-owners');
    for(const t of tasks){
      const row=node('button','team-owner');row.type='button';
      row.dataset.state=t.State;row.dataset.task=t.id;
      const names=[...new Set([...(t.files||[]),...(t.Changes||[]).map(f=>f.path)])];
      row.append(node('b','',t.id+' · '+j.Team[t.agent].Name),node('span','',stageState(j,t)),
        node('small','',names.join(', ')||'Пути пока не выбраны'));
      row.title=t.prompt+'\n'+names.join('\n');
      row.onclick=()=>card.el.querySelector('.flow-node[data-task="'+CSS.escape(t.id)+'"]')?.click();
      rows.append(row);
    }
    board.append(rows);
    if(notes.length){
      const feed=node('div','team-feed');
      for(const m of [...notes].reverse()){
        const label=m.From==='scheduler'?'Передача поручения':(j.Team[m.Agent]?.Name||m.From)+' · '+m.From+' → '+(m.To||'всем');
        const item=node('div');
        item.append(node('small','',clock(m.At)+'  '+label),node('div','',m.Text));
        feed.append(item);
      }
      board.append(feed);
    }
    card.el.append(board);
    const feed=board.querySelector('.team-feed');
    if(feed)feed.scrollTop=previous?.querySelector('.team-feed')?.scrollTop||0;
  }
  function draw(card,j){
    card.version=j.Version;
    const preserve=card.el.querySelector('.chat-run-details')?.open;
    const previous=card.el.querySelector('.flow-scroll');
    const previousBoard=card.el.querySelector('.team-board');
    const draft=card.el.querySelector('textarea')?.value||'';
    const wrap=card.el;wrap.replaceChildren();
    if(j.Spec.Mode==='single'){
      wrap.classList.add('dev-single');card.done=terminal.has(j.State);
      const body=node('div','msg-body');wrap.append(body);
      if(j.Report)renderChatText(body,j.Report);else body.textContent=text(j.Reason||j.State);
      workspacePanel(card,j);
      if(j.State==='running'||['paused','blocked'].includes(j.State)){
        const act=async Action=>{await post({Action,...jobFields(j)},card.item.project);await load(card)};
        if(j.State!=='running')button(wrap,'Продолжить',()=>act('resume'));
        button(wrap,'Остановить',()=>act('cancel'));
      }
      return;
    }
    wrap.append(node('strong','chat-run-state',j.State==='running'&&j.Stage==='planning'?'Ответ принят · Прораб составляет план':text(j.State)));
    if(j.Reason)wrap.append(node('div','muted',text(j.Reason)));
    usagePanel(card,j);
    teamBoard(card,j,previousBoard);
    blenderPanel(card,j);
    workspacePanel(card,j);
    developmentPanel(card,j);
    showFiles(card,j);
    if(j.SkillPending)button(wrap,'Проверить предложенный навык',()=>el('dev-library').click());
    const taskList=(j.Tasks||[]).filter(t=>t.id!=='plan');
    if(j.Tasks?.length&&!j.Spec.Quick&&!j.Spec.RunOnly){
      const flow=graph(j,card);
      wrap.append(overall(j,card),flow,card.inspect);
      if(previous){flow.scrollTop=previous.scrollTop;flow.scrollLeft=previous.scrollLeft}
      const current=flow.querySelector('[data-state=running]');
      if(current&&!card.focusTask)flow.scrollLeft=Math.max(0,current.offsetLeft-flow.clientWidth/2+79);
    }
    if(taskList.length||j.Summary&&!j.Question){
      const detail=node('details','chat-run-details');
      detail.open=!!preserve||j.State==='waiting_plan';
      const work=taskList.filter(t=>t.Kind==='work');
      detail.append(node('summary','',work.length?'План · выполнено поручений '+work.filter(t=>t.State==='done').length+'/'+work.length:'План'));
      if(j.Summary){const summary=node('div','msg-body');renderChatText(summary,j.Summary);detail.append(summary)}
      for(const t of taskList){
        const agent=j.Team?.[t.agent];
        const description=[agent?.Name,t.prompt||t.id,text(t.State),text(t.Reason)].filter(Boolean);
        detail.append(node('div','chat-run-step',description.join(' · ')));
      }
      wrap.append(detail);
    }
    for (const turn of j.Clarifications || card.item.clarifications || []) {
      wrap.append(node('p','chat-run-question',turn.question),node('p','chat-run-reply-sent','Вы · '+turn.answer));
    }
    if(j.Question)wrap.append(node('p','chat-run-question',j.Question));
    if(j.State==='running'&&!taskList.length&&j.Tasks?.[0]?.Reason)wrap.append(node('div','muted',text(j.Tasks[0].Reason)));
    if(j.Report){const report=node('div','msg-body');renderChatText(report,j.Report);wrap.append(report)}
    const review=j.Spec.Mode==='developer'&&j.Spec.ChatRoles?.length&&['blocked','paused'].includes(j.State)
      &&j.Tasks?.find(t=>t.id==='review'&&t.Kind==='review'&&['failed','interrupted','ready'].includes(t.State));
    if(review)retryReviewPanel(card,j,review);
    const actions=node('div','chat-run-actions');wrap.append(actions);
    const act=(Action,Value='')=>post({Action,Value,ID:j.ID,Version:j.Version},card.item.project).then(()=>load(card));
    const revisionLimit=j.State==='needs_revision'&&j.Revisions>=2;
    if(revisionLimit)wrap.insertBefore(node('p','muted','Обе доработки выполнены. Сохраните файлы и продолжите в новом задании.'),actions);
    if(j.State==='waiting_input'||j.State==='needs_revision'&&!revisionLimit){
      const reply=node('textarea','chat-run-reply');
      reply.rows=2;reply.maxLength=j.State==='waiting_input'?8192:4096;
      reply.placeholder=j.State==='waiting_input'?'Свой ответ или уточнение выбранного варианта':'Что нужно доработать';reply.value=draft;
      if(j.State==='waiting_input'){
        const options=node('div','chat-options');
        const choices=j.Options?.length?j.Options:['На усмотрение Прораба','Использовать стандартные настройки'];
        for(const choice of choices){
          const b=node('button','',choice);b.type='button';
          b.onclick=()=>{reply.value=choice;reply.focus()};
          options.append(b);
        }
        wrap.insertBefore(options,actions);
      }
      reply.setAttribute('aria-label',reply.placeholder);
      wrap.insertBefore(reply,actions);
      button(actions,j.State==='waiting_input'?'Ответить':'На доработку',async()=>{
        if(j.State==='waiting_input'&&!reply.value.trim()){reply.focus();return}
        const answer=reply.value.trim();
        if(j.State==='waiting_input'){
          reply.disabled=true;
          try{
            await post({Action:'answer',Value:answer,ID:j.ID,Version:j.Version},card.item.project);
            await load(card);
          }finally{reply.disabled=false}
        }else await act('revise',answer);
      });
      reply.onkeydown=e=>{
        if(e.key==='Enter'&&!e.shiftKey&&!e.isComposing){e.preventDefault();actions.firstChild.click()}
      };
    }
    if(!j.Spec.RunOnly&&(j.State==='waiting_plan'||j.State==='waiting_release'))button(actions,j.State==='waiting_plan'?(j.Spec.Mode==='developer'?'Утвердить без запуска кода':'Утвердить план'):'Принять результат',()=>act('approve'));
    if(j.State==='running')button(actions,'Пауза',()=>act('pause'));
    if(!review&&(j.State==='paused'||j.State==='blocked'))button(actions,'Продолжить',()=>act('resume'));
    if(!terminal.has(j.State))button(actions,'Отменить задачу',()=>act('cancel'));
    card.done=terminal.has(j.State);
  }
  async function load(card){
    if(!card.el.isConnected)return;
    if(card.loading){card.pending=true;return}
    card.loading=true;
    try{
      const data=await api(base+'/'+card.item.job+'?chat=1');
      if(!card.el.isConnected)return;
      card.el.querySelector('.poll-warning')?.remove();
      card.data=data;
      if(data.Version!==card.version){
        const follow=nearBottom();draw(card,data);
        if(data.Spec?.ImageRun){card.item.imageRun=data.Spec.ImageRun;picture(card.item)}
        updateLive(card);
        if(follow)el('messages').scrollTop=el('messages').scrollHeight;
      }else updateLive(card);
      paintRoles();
    }catch(e){
      if(!card.version)card.el.textContent=e.message;
      else if(!card.el.querySelector('.poll-warning'))card.el.append(node('div','poll-warning','Не удалось обновить ход задачи. Повторяю попытку…'));
    }
    finally{card.loading=false;if(card.pending){card.pending=false;load(card)}}
  }
  setInterval(()=>{
    for(const [id,card] of cards){
      if(!card.el.isConnected)cards.delete(id);
      else if(!card.done)load(card);
    }
  },1100);
  function mount(item,box){
    const content=node('div','chat-run','Загружаю ход задачи…');box.append(content);
    const card={item,el:content};
    cards.set(item.job,card);queueMicrotask(()=>load(card));
  }
  const jobStatus=j=>text(j.State);
  async function launch(text,attachments){
    submitting=true;
    const selectedMode=mode(),dialog=currentDialog(),team=activeTeam();
    try{
      if(!supported||!team.length)throw new Error('Выберите рабочую папку и главную роль.');
      const snapshot=consentTeam;
      const view=await api(base+'?catalog=1');
      if(dialog!==currentDialog()||snapshot!==consentTeam)throw new Error('Команда изменилась. Проверьте её и отправьте задачу снова.');
      project=view.Project;
      let spec={},goal=text,simple=false,Access;
      const dev=selectedMode==='developer',choice=el('dev-route').value;
      const jobs=[...cards.values()].filter(c=>c.el.isConnected&&c.data&&c.item.project===project).reverse();
      const running=jobs.find(c=>c.data.Spec.Mode==='developer'&&!c.done);
      const screen=dev&&el('dev-screen').checked,web=dev&&el('dev-web').checked;
      if(dev){
        const route=await local('route',{Goal:text,Choice:choice});
        const intent=route.Intent;
        let chosen=targetStep?.dialog===dialog?targetStep:null;
        const amendable=running?.data?.Tasks?.filter(t=>t.Kind==='work');
        if(!chosen&&choice==='auto'&&['quick','team'].includes(intent)&&amendable?.length&&!running.data.Spec.RunOnly&&!attachments.length&&!running.data.Tasks.some(t=>t.Kind!=='work'&&t.State==='running')){
          const task=amendable.find(t=>t.id===running.focusTask)||amendable.find(t=>t.State==='running')||amendable[0];
          if(await confirmDialog('Добавить уточнение к этапу «'+task.id+'»? Повторятся он и зависимые шаги. При отказе будет создано отдельное задание.','Продолжить текущую задачу?'))chosen={card:running,task:task.id};
        }
        const control=['status','pause','resume','cancel','undo'].includes(intent);
        const subject=chosen?.card||(intent==='undo'?jobs.find(c=>c.data.Applied&&!c.data.RolledBack):running);
        const job=subject?.data;
        const answer=job?.State==='waiting_input'&&choice==='auto'&&!control&&!chosen&&!text.trim().endsWith('?');
        if(chosen||control||answer){
          if(!job)throw Error('В текущем диалоге нет подходящего задания.');
          if(attachments.length)throw Error('Добавьте вложения к отдельному запросу.');
          if(dialog!==currentDialog()||snapshot!==consentTeam)throw Error('Диалог изменился');
          const fields=jobFields(job);
          const action=chosen?'amend':answer?'answer':intent;
          if(action==='undo'){
            if(!await confirmDialog('Откатить правки задания «'+job.Spec.Goal.slice(0,100)+'»?'))return;
            await local('undo',fields,subject.item.project);
          }else if(action!=='status'){
            if(action==='amend'&&job.Spec.External&&!consent.checked)throw Error('Подтвердите передачу уточнения команде вне этого ПК.');
            await post({Action:action,...fields,Value:text,Task:chosen?.task||''},subject.item.project);
          }
          const msg=action==='status'?[job.Spec.Goal,jobStatus(job),...job.Tasks.map(t=>t.id+' · '+job.Team[t.agent].Name+' · '+jobStatus(t))].join('\n'):({amend:'Изменение добавлено к заданию',answer:'Ответ передан Прорабу',pause:'Задание приостановлено',resume:'Задание продолжено',undo:'Изменения отменены',cancel:'Задание отменено'})[action];
          dialog.messages.push({kind:'user',who:'Вы',text},{kind:'answer',who:'Agentum',text:msg});
          setTarget(null);el('prompt').value='';consent.checked=false;saveDialogs();renderThread(true);status().textContent='';return;
        }
        simple=['consult','inspect','plan','deploy'].includes(intent);
        if(['quick','run'].includes(intent)&&!route.Paths?.length)throw Error('Нет подходящих исходников в папке. Проверьте проект или выберите «Новый проект».');
        if(simple||['quick','run'].includes(intent))team.splice(1);
        if(!simple&&!['quick','run'].includes(intent)&&Object.keys(selected()).length&&!toolConsent.checked)throw Error('Подтвердите выбранные инструменты MCP или уберите их в карточке.');
        spec={Mode:simple?'single':'developer',Pipeline:route.Pipeline,Paths:route.Paths||[],Quick:intent==='quick',RunOnly:intent==='run'};
        if(intent==='plan')goal='Составь только план. Не выполняй действия. '+text;
        if(intent==='deploy')goal='Опиши план развёртывания. Без выполнения команд. '+text;
        if(screen&&['plan','deploy','run'].includes(intent))throw Error('Для управления ПК выберите «Вопрос без файлов», «Быстрая правка» или «Команда».');
        const notes=[...route.Stack||[],...route.Scripts||[],route.Partial?'Выборочный снимок исходников':''].filter(Boolean).join(' · ');
        const active=running?.data;
        const context=[notes,...(el('dev-recall').checked?route.Memory||[]:[]),simple&&active&&intent!=='consult'?active.Spec.Goal+' · '+active.Tasks.map(t=>t.id+' '+t.State).join(', '):''].filter(Boolean).join('\n');
        spec.ContextNote=context.slice(0,950);
        if(el('dev-recall').checked&&!spec.RunOnly)spec.Recall=route.Recall||[];
        const prev=jobs[0]?.data;
        if(simple&&prev?.Spec.Mode==='single'&&prev.State==='completed'&&prev.Team[prev.Spec.Lead].Name===team[0]&&prev.Team[prev.Spec.Lead].Model===view.Catalog.Roles.find(r=>r.Name===team[0])?.Model)spec.Parent=prev.ID;
      }
      const routes=routesFor(view,team);
      const remote=team.filter(n=>routes.get(n).Class!=='local');
      if(remote.length&&!consent.checked)throw new Error('Для отправки вне этого ПК отметьте разрешение над полем ввода. Роли · '+remote.join(', '));
      if(remote.length&&(spec.Paths?.length||spec.ContextNote||spec.Recall?.length)){
        if(!await confirmDialog('Получатели · '+remote.join(', ')+'\nФайлы для анализа · '+(spec.Paths||[]).join(', ')+'\n'+(spec.ContextNote||'')+(spec.Recall?.length?'\nПамять и навыки · '+spec.Recall.map(r=>r.Title).join(', '):'')+'\nСодержимое выбранных исходников и сведения о проекте будут переданы моделям.','Передать контекст проекта?'))return;
      }
      if(screen&&(!routes.get(team[0]).Vision||!routes.get(team[0]).Tools))throw Error('Выберите ChatGPT или сетевую модель с включённым зрением и вызовами функций.');
      if(screen&&!await confirmDialog('Роль «'+team[0]+'» получит снимки всех мониторов и сможет нажимать кнопки и вводить текст в любых программах с вашими правами. Закройте личные окна. Для остановки удерживайте Esc или нажмите «Остановить управление ПК». Доступ на одно задание до 60 минут.','Разрешить управление ПК?'))return;
      if(dialog!==currentDialog()||snapshot!==consentTeam)throw Error('Команда изменилась. Отправьте ещё раз.');
      Access=simple?{}:(takeAccess()||{});
      if(dev){Access.Web=web;Access.Desktop=screen;el('dev-web').checked=false;el('dev-screen').checked=false}
      if(simple){sshConsent.checked=false;toolConsent.checked=false}
      const data=await post({Action:'start',Access,Attachments:attachments,Targets:Object.fromEntries(team.map(n=>[n,routes.get(n).Binding])),
        Spec:{Mode:selectedMode,...spec,Goal:goal,ChatRoles:team,MCP:simple?undefined:takeTools(),UseBoard:selectedMode==='developer'&&el('chat-facts').checked,Strategy:selectedMode==='operator'?'automatic':'assisted',
          Hybrid:selectedMode==='developer'&&team.length>1&&el('chat-hybrid').checked,
          Parallel:Math.min(4,Math.max(1,team.length-(selectedMode==='developer'&&el('chat-hybrid').checked?0:1))),External:remote.length>0,Trigger:'once'}});
      const give={kind:'user',who:'Вы',text,attachments:attachments.map(({name,mime,size})=>({name,mime,size}))};
      const response={kind:'answer',who:simple?team[0]:modeNames[selectedMode]+' · '+team[0],text:'',job:data.id,project};
      if(dialog.messages.length===0&&text)dialog.title=text.replace(/\s+/g,' ').slice(0,40);
      dialog.messages.push(give,response);
      if(dialog===currentDialog()){
        if(el('prompt').value.trim()===text&&JSON.stringify(readTray())===JSON.stringify(attachments)){el('prompt').value='';clearTray()}
        consent.checked=false;
        renderDialogs();renderThread(true);status().textContent='';
      }
      saveDialogs();
    }catch(e){status().textContent=e.message}
    finally{submitting=false;updateSendButton()}
  }
  return {
    sync,mount,teamCard,takeTools,takeAccess,picture,paintRoles,syncReasoning,openEconomy,saveEconomy,
    availability(value,folder){supported=!!value;workspace=folder||'';sync()},
    submit(text,files){
      if(mode()!=='developer'&&Object.keys(selected()).length&&!toolConsent.checked){status().textContent='Разрешите вызовы выбранных инструментов или уберите их в карточке MCP.';return true}
      if(mode()==='single')return false;if(!submitting)launch(text,files);return true
    }
  };
})();
