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
  const consent=el('chat-external');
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
    if(a.Screen)tile('Управление ПК',a.Screen.Role,screenModes[a.Screen.Mode],showScreen);
    const names=Object.keys(selected());
    if(!names.length)return;
    const card=node('button','role-card mcp-card');
    card.type='button';card.title=names.join('\n');
    card.append(node('strong','','MCP · '+names.length),node('span','',names.join(', ')),node('small','muted','Инструменты команды'));
    card.onclick=showMCP;strip.insertBefore(card,strip.querySelector('.add'));
  }
  const status=()=>el('status');
  const mode=()=>supported?'developer':'single';
  const optionsMenu=el('work-settings');
  document.addEventListener('pointerdown',e=>{if(!optionsMenu.contains(e.target))optionsMenu.open=false});
  document.addEventListener('keydown',e=>{if(e.key==='Escape')optionsMenu.open=false});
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
      screenPanel(card,j,pid);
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
    const current=currentDialog().mode=mode();
    optionsMenu.hidden=el('dev-library').hidden=el('dev-info').hidden=!supported;
    cleanPanels();
    const team=activeTeam();
    const signature=JSON.stringify([workspace,state.current,current,selected(),extras(),team.map(n=>[n,state.roles.find(r=>r.name===n)?.model])]);
    el('dev-harness').hidden=current!=='developer'||!supported;
    el('dev-screen').parentElement.hidden=!/^Win/.test(navigator.platform);
    el('role-desktop').hidden=el('screen-settings').hidden=el('dev-screen').parentElement.hidden;
    if(consentTeam!==signature){setTarget(null);el('dev-info-panel').hidden=true;el('dev-screen').checked=false;el('dev-route').value='auto';toolConsent.checked=false;sshConsent.checked=false}
    consentTeam=signature;
    paintChoice();
    el('operator-link').hidden=!supported;
    el('chat-facts-row').hidden=current!=='developer'||!supported;
    el('chat-hybrid-row').hidden=current!=='developer'||!supported||team.length<2;
    el('chat-hybrid').checked=currentDialog().hybrid!==false;
    const ssh=extras().SSH;
    el('ssh-consent-row').hidden=!ssh;
    el('ssh-summary').textContent=ssh?'Разрешаю всей команде любые команды на '+target(ssh)+' до конца этого задания. Модели получат вывод.':'';
    el('mcp-consent-row').hidden=!Object.keys(selected()).length;
    el('chat-external-row').hidden=current==='single'||!supported;
    el('chat-mode-hint').textContent=current==='single'?'':supported?
      ((state.main||'Выберите главную роль')+(team.length>1?' · исполнителей '+(team.length-1):'')+(consent.checked?' · внешние модели разрешены':' · только этот ПК')):
      'Для этого режима выберите рабочую папку';
  }
  el('chat-hybrid').onchange=event=>{
    currentDialog().hybrid=event.target.checked;
    saveDialogs();
  };
  consent.onchange=sync;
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
    teamCard(strip);sync();modal.close();el('prompt').focus();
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
  const screenModes={auto:'Авто · проверка зрения',vision:'Зрение модели',helper:'Локальный помощник зрения',uia:'Элементы Windows · без снимков'};
  el('screen-settings').onclick=el('role-desktop').onclick=showScreen;
  async function showScreen(options){
    const inline=typeof options?.save==='function';
    closeRolePicker();show('Управление ПК · Windows');
    if(!supported){notice.textContent='Выберите рабочую папку.';return}
    const dialog=currentDialog(),old=inline?options.screen:extras().Screen||{},grid=node('section','ssh-fields');
    panel.append(grid);
    let view;
    try{view=await api(base+'?catalog=1')}catch(e){notice.textContent=e.message;return}
    if(!panel.contains(grid)||dialog!==currentDialog())return;
    const team=inline?[old.Role]:activeTeam(),models=(view.Catalog?.Models||[]).filter(m=>m.Class==='local');
    if(inline&&view.Project!==options.project){notice.textContent='Откройте исходную рабочую папку.';return}
    function select(name,options,value){
      const label=node('label','',name),input=node('select');
      for(const [id,title] of options)input.add(new Option(title,id,false,id===value));
      label.append(input);grid.append(label);return input;
    }
    const role=select('Кто управляет',team.map(n=>[n,n+' · '+(view.Catalog.Roles||[]).find(r=>r.Name===n)?.Model]),old.Role);
    role.disabled=inline;
    const mode=select('Как читать экран',Object.entries(screenModes),old.Mode||'auto');
    const helper=select('Модель со зрением на этом ПК',models.map(m=>[m.Ref,m.Ref]),old.Helper);
    const protocol=node('label'),json=node('input');json.type='checkbox';json.checked=!!old.JSON;
    protocol.append(json,' JSON для локальных моделей без вызова функций. У этой роли останется только инструмент управления ПК.');
    const hint=node('p','muted');
    function explain(){
      helper.parentElement.hidden=mode.value!=='helper';
      hint.textContent={auto:'Локальная модель получит тест с цветными полосами. Если она не прочитает их, Agentum выберет элементы Windows.',vision:'Исполнитель получает снимки напрямую. Нужна поддержка изображений у модели и сервера.',helper:'Помощник получит снимок и вернёт описание с координатами. Команды выбирает исполнитель.',uia:'Исполнитель получает доступные названия кнопок и полей активного окна. Игры и холсты часто не предоставляют такие элементы.'}[mode.value];
    }
    mode.onchange=explain;explain();
    panel.append(hint,protocol,node('p','access-warning',inline?'Настройки относятся к этому запросу. Сохранение не даёт доступ. Для запуска нажмите «Разрешить управление ПК и продолжить» в чате.':'Разрешение действует на одно задание. Перед отправкой отметьте «Управление ПК». Переключитесь на нужное окно и используйте панель поверх него для подтверждений.'));
    action(panel,inline?'Сохранить настройки':'Выбрать роль',()=>{
      if(!role.value)throw Error('Добавьте модель в команду.');
      const Screen={Role:role.value,Mode:mode.value,JSON:json.checked};
      if(mode.value==='helper'){
        const model=models.find(m=>m.Ref===helper.value);
        if(!model)throw Error('Добавьте локальную модель со зрением в настройки провайдера.');
        Screen.Helper=model.Ref;Screen.Binding=model.Binding;
      }
      if(inline){
        if(dialog!==currentDialog())throw Error('Диалог изменился.');
        options.save(Screen);modal.close();return;
      }
      setExtra(dialog,{Screen});
      if(currentDialog().mode==='developer')el('dev-screen').checked=true;
    }).className='primary';
    if(!inline&&old.Role)action(panel,'Убрать управление ПК',()=>setExtra(dialog,{Screen:undefined}));
  }
  function screenPanel(card,j,pid){
    if(card.screenBox?.active){card.el.append(card.screenBox);return}
    const box=node('section','screen-panel'),row=node('div','dev-row'),title=node('strong'),message=node('div'),detail=node('details'),log=node('pre'),img=node('img');
    card.screenBox=box;box.active=true;
    const controls=node('div','dev-row');
    detail.append(node('summary','','Последний кадр и действия'),img,log);img.hidden=true;img.alt='Последний кадр рабочего стола';
    box.append(title,message,row,controls,detail);card.el.append(box);
    let serial=0,paused=false,rev=0;
    async function update(Choice=''){
      const id=++rev;
      const s=await local('screen',{ID:j.ID,Choice,Version:serial,Preview:detail.open},pid);
      if(id!==rev||!box.active)return;
      if(s.Stopped){finish();return}
      serial=s.Serial;paused=s.Paused;
      title.textContent=['Управление ПК',s.Role||j.Team[j.Spec.DesktopRole||j.Spec.Lead]?.Name,screenModes[s.Mode],s.Steps+' шаг.'].filter(Boolean).join(' · ');
      message.textContent=s.Detail||s.Message;message.className=s.Pending?'access-warning':'muted';
      pause.hidden=!s.Steps;pause.textContent=paused?'Продолжить':'Пауза';
      approve.hidden=!s.Pending;
      log.textContent=(s.Events||[]).slice(-10).join('\n');
      img.hidden=!s.Preview||!detail.open;
      if(img.hidden)img.removeAttribute('src');else if(img.src!==s.Preview)img.src=s.Preview;
    }
    function finish(){card.screenStopped=true;box.active=false;img.removeAttribute('src');box.textContent='Управление ПК завершено'}
    button(row,'Пауза',()=>update(paused?'resume':'pause'));const pause=row.lastChild;pause.hidden=true;
    button(row,'Разрешить действие',()=>update('approve'));const approve=row.lastChild;approve.hidden=true;
    button(row,'Остановить управление ПК',async()=>{await local('stop-screen',{ID:j.ID},pid);finish()});
    row.lastChild.classList.add('dev-screen-stop');
    row.append(node('span','muted','Esc · остановить'));
    detail.ontoggle=()=>{if(!detail.open)img.removeAttribute('src')};
    async function poll(){
      if(!box.active||!box.isConnected){box.active=false;img.removeAttribute('src');return}
      try{await update()}catch(e){message.textContent=e.message}
      if(box.active)setTimeout(poll,900);
    }
    setTimeout(poll,0);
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
    revision_changed:'Файлы изменились во время проверки. Повторите проверку.',step_limit:'Достигнут лимит шагов агента',no_progress:'Остановлено повторяющееся действие без прогресса',
    blender_busy:'Другой этап работает с открытой сценой Blender',blender_error:'Не удалось загрузить сцену Blender',
    response_size:'Слишком большой ответ модели за один запрос. Разделите изменения по файлам.',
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
  const stage=t=>({direct:'Выбор сценария',coordinate:'Уточнение плана',plan:'Планирование',peer:'Взаимопроверка',review:'Приёмка',verify:'Запуск и тесты',repair:'Исправление',audit:'Локальный разбор',route:'Смена стратегии'})[t.Kind]||t.id;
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
    if(t.Help)return 'Ждёт решения Прораба';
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
  const pane=el('work-panel'),workBody=el('work-body');
  let chosenJob='',dismissed='',activePage='task',ownerDialog;
  function cleanPanels(){
    for(const [id,c] of cards)if(!c.host.isConnected){
      c.el.remove();cards.delete(id);
    }
    if(ownerDialog!==currentDialog()){
      ownerDialog=currentDialog();chosenJob=dismissed='';activePage='task';
    }
    if(!cards.has(chosenJob)||!workBody.children.length)pane.hidden=true;
    el('work-open').hidden=!workBody.children.length||!pane.hidden;
  }
  function showWork(card,page='task'){
    if(!card?.host.isConnected||!card.data||card.el.parentNode!==workBody)return;
    chosenJob=card.item.job;dismissed='';
    for(const content of workBody.children)content.hidden=content!==card.el;
    const available=!!card.el.querySelector('.flow-scroll');
    activePage=available?page:'task';
    pane.dataset.page=activePage;
    el('work-graph').disabled=!available;
    for(const key of ['task','graph'])el('work-'+key).setAttribute('aria-pressed',String(key===activePage));
    el('work-title').textContent=card.data.Spec.Goal;
    el('work-title').title=card.data.Spec.Goal;
    pane.hidden=false;el('work-open').hidden=true;
  }
  el('work-close').onclick=()=>{pane.hidden=true;dismissed=chosenJob;el('work-open').hidden=false};
  el('work-open').onclick=()=>showWork(cards.get(chosenJob)||[...cards.values()].reverse().find(c=>c.el.parentNode===workBody),activePage);
  for(const key of ['task','graph'])el('work-'+key).onclick=()=>showWork(cards.get(chosenJob),key);
  function dockTask(card,j){
    const first=card.el.parentNode!==workBody;
    if(first)workBody.append(card.el);
    const line=node('button','work-link',text(j.State)+' · Открыть задачу  ↗');
    line.type='button';line.onclick=()=>showWork(card);
    card.host.replaceChildren(line);
    if(j.Report&&j.State!=='running'){
      const body=node('div','msg-body');renderChatText(body,j.Report);card.host.append(body);
    }
    for(const turn of j.Clarifications||[])card.host.append(node('p','chat-run-question',turn.question),node('p','chat-run-reply-sent','Вы · '+turn.answer));
    if(j.State==='waiting_input'){
      const question=node('div','work-question');
      question.append(...card.el.querySelectorAll(':scope > .chat-run-question:last-of-type, :scope > .chat-options, :scope > .chat-run-reply, :scope > .chat-run-actions'));
      card.host.append(question);
    }
    const current=cards.get(chosenJob);
    const newer=!current||!current.data||current.host.compareDocumentPosition(card.host)&Node.DOCUMENT_POSITION_FOLLOWING;
    if(chosenJob===j.ID&&!dismissed)showWork(card,activePage);
    else if(first&&newer&&!dismissed&&(!card.done||!current||current.done)){
      chosenJob=j.ID;
      if(!card.done&&innerWidth>960)showWork(card);
      else {card.el.hidden=true;el('work-open').hidden=pane.hidden?false:true;if(!pane.hidden)showWork(card)}
    }else if(first){card.el.hidden=true;if(pane.hidden)el('work-open').hidden=false}
  }
  function interventionLog(card,j){
    const stats=new Map();
    for(const t of j.Tasks||[])for(const a of t.Attempts||[]){
      const model=a.Model||'Локально';
      const s=stats.get(model)||{turns:0,attempts:0,failed:0,bytes:0};
      s.turns+=a.Rounds||0;s.attempts++;s.failed+=a.Reason?1:0;s.bytes+=a.Offloaded||0;
      stats.set(model,s);
    }
    const log=node('details','rule-log');
    const events=j.Interventions||[];
    log.append(node('summary','','Контроль качества · '+events.length+' событий'));
    log.open=!!card.logOpen;
    log.ontoggle=()=>{if(log.isConnected)card.logOpen=log.open};
    if(j.Stacks?.length)log.append(node('div','muted',j.Stacks.join(' · ')));
    for(const [name,s] of stats){
      log.append(node('b','',name),node('div','muted','Запросов '+s.turns+' · попыток '+s.attempts+' · с ошибкой или прервано '+s.failed+' · сокращено '+Math.round(s.bytes/1024)+' КиБ'));
    }
    for(const e of [...events].reverse()){
      const b=node('button','ghost',new Date(e.At).toLocaleTimeString()+' · '+e.Task+' · '+e.Message);
      b.type='button';b.title=e.Model||'';b.onclick=()=>focusStage(card,e.Task);log.append(b);
    }
    card.el.append(log);
  }
  function focusStage(card,id){
    showWork(card,'graph');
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
    const parents=t=>t.depends?.length?t.depends.filter(id=>byID.has(id)):['work','coordinate'].includes(t.Kind)&&byID.has('plan')?['plan']:[];
    const levels=new Map();
    function depth(t){
      if(!levels.has(t.id))levels.set(t.id,Math.max(-1,...parents(t).map(id=>depth(byID.get(id))))+1);
      return levels.get(t.id);
    }
    const columns=[];
    for(const t of tasks)(columns[depth(t)]??=[]).push(t);
    const width=Math.max(...columns.map(c=>c.length))*174+12;
    const view=node('div','flow-scroll'),canvas=node('div','flow-canvas');
    view.tabIndex=0;view.setAttribute('aria-label','Передача задач между агентами');
    canvas.style.width=width+'px';canvas.style.height=columns.length*118-32+'px';view.append(canvas);
    const svg=document.createElementNS('http://www.w3.org/2000/svg','svg');
    svg.setAttribute('aria-hidden','true');canvas.append(svg);
    const positions=new Map(),inspect=node('div','flow-inspect');
    inspect.hidden=true;card.inspect=inspect;
    columns.forEach((column,x)=>column.forEach((t,y)=>{
      const left=width*(y+.5)/column.length-79,top=x*118+4;
      positions.set(t.id,{left,top});
      const box=node('button','flow-node');box.type='button';
      box.style.left=left+'px';box.style.top=top+'px';box.dataset.state=t.State;box.dataset.task=t.id;
      const actor=j.Team[t.agent]?.Name||t.agent;
      const title=t.Kind==='work'?t.id+' · '+t.prompt:stage(t);
      if(t.Reason&&t.State==='done')box.dataset.state='failed';
      const from=parents(t).map(id=>j.Team[byID.get(id).agent]?.Name).join(', ');
      const notices=(j.Interventions||[]).filter(e=>e.Task===t.id);
      if(notices.length)box.dataset.notices=notices.length;
      box.title=(from?from+' → ':'')+actor+'\n'+title+'\n'+text(t.State)+(notices.length?'\n'+notices.at(-1).Message:'');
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
        if(notices.length){
          const history=node('details','rule-log');
          history.append(node('summary','','Контроль этапа · '+notices.length));
          for(const e of notices)history.append(node('p','',new Date(e.At).toLocaleTimeString()+' · '+e.Message));
          inspect.append(history);
        }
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
      const x=a.left+79,y=a.top+78,u=b.left+79,v=b.top-2;
      const path=document.createElementNS(svg.namespaceURI,'path');
      const track=3+tasks.indexOf(t)%3*3;
      const route=v-y>50?'V'+(y+14)+' H'+track+' V'+(v-14)+' H'+u+' V'+v:
        'C'+x+' '+(y+24)+' '+u+' '+(v-24)+' '+u+' '+v;
      path.setAttribute('d','M'+x+' '+y+' '+route+' m-4 -5 l4 5 4 -5');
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
        const seq=++edit,settings={...values,Profiles:{...values.Profiles}};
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
      const rules=section('Правила моделей');
      for(const ref of new Set((view.Catalog.Models||[]).map(m=>m.Ref))){
        const row=node('label','dev-row',ref),pick=node('select');
        for(const [k,v] of Object.entries({'':'Авто',compact:'Компактные',balanced:'Обычные',strict:'Подробная проверка'}))pick.add(new Option(v,k));
        pick.value=values.Profiles?.[ref]||'';
        pick.onchange=()=>{values.Profiles??={};if(pick.value)values.Profiles[ref]=pick.value;else delete values.Profiles[ref];save()};
        row.append(pick);rules.append(row);
      }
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
    const labels={direct:'Выбор сценария',coordinate:'Уточнение плана',plan:'План',work:'Разработка',peer:'Взаимопроверка',repair:'Исправления',monitor:'Контроль',review:'Приёмка',audit:'Разбор',route:'Стратегия',format:'Формат'};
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
      row.onclick=()=>focusStage(card,t.id);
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
  // Only copy the clicked user request. A single-role conversation may include
  // unrelated turns, private tool output or attachments not intended for the team.
  function desktopPermission(card,j,row){
    const agent=j.Team[j.Spec.Lead],binding=j.Bindings[j.Spec.Lead],pid=card.item.project;
    const windows=/^Win/.test(navigator.platform);
    const preset=extras().Screen;
    let screen=preset?.Role===agent.Name?{...preset}:{Role:agent.Name,Mode:'auto'};
    const label=node('strong'),warning=node('div','muted'),error=node('div','access-warning');
    row.classList.add('desktop-permission');
    error.setAttribute('role','alert');
    row.append(label,warning);
    const external=node('input');external.type='checkbox';
    if(j.Spec.External){
      const choice=node('label','access-warning');
      choice.append(external,' Разрешаю передать данные экрана модели вне этого ПК для этого задания');
      row.append(choice);
    }
    const actions=node('div','dev-row');row.append(actions,error);
    const current=()=>card.el.isConnected&&row.isConnected&&cards.get(j.ID)===card&&card.version===j.Version;
    function describe(){
      external.checked=false;
      label.textContent=[agent.Name,agent.Model,screenModes[screen.Mode],screen.Helper,screen.JSON&&'JSON'].filter(Boolean).join(' · ');
      const source=screen.Mode==='uia'?'Элементы активного окна без снимков':screen.Mode==='helper'?'Снимки всех мониторов для помощника зрения, описание для исполнителя':'Снимки всех мониторов и элементы окна';
      warning.textContent=windows?source+'. Мышь и клавиатура на одно задание, до 60 минут. Закройте личные окна. Удерживайте Esc для остановки.':'Управление ПК доступно на Windows 11 x64.';
    }
    describe();
    let busy=false;
    async function decide(allow){
      if(busy||!current())return;
      busy=true;error.textContent='';
      for(const b of actions.children)b.disabled=true;
      try{
        const data={...jobFields(j),Action:allow?'allow_desktop':'deny_desktop'};
        if(allow){
          if(!windows||!supported)throw Error('Откройте рабочую папку на Windows.');
          if(j.Spec.External&&!external.checked)throw Error('Подтвердите передачу данных экрана внешней модели.');
          const view=await api(base+'?catalog=1');
          if(!current())return;
          if(view.Project!==pid)throw Error('Откройте исходную рабочую папку.');
          const owner=routesFor(view,[agent.Name]).get(agent.Name);
          if(owner.Ref!==agent.Model||owner.Binding!==binding||!!j.Spec.External!==(owner.Class!=='local'))throw Error('Изменилась модель или её адрес. Верните исходную модель для этой роли.');
          if(j.Spec.External&&(!external.checked||!owner.Vision||!owner.Tools||screen.JSON||screen.Mode==='helper'))throw Error('Для внешней модели подтвердите передачу экрана и используйте зрение и вызовы функций без JSON и локального помощника.');
          if(screen.Mode==='helper'&&!view.Catalog.Models.some(m=>m.Class==='local'&&m.Ref===screen.Helper&&m.Binding===screen.Binding))throw Error('Заново выберите локального помощника зрения.');
          data.Access={Desktop:true,Screen:screen};
          data.Spec={ChatRoles:[agent.Name],External:!!j.Spec.External};
          data.Targets={[agent.Name]:binding};
        }
        await post(data,pid);
        card.done=false;
        row.textContent=allow?'Доступ разрешён · продолжаю задание…':'Доступ отклонён';
        await load(card);
      }catch(e){
        error.textContent=e.message;
        await load(card);
      }finally{
        busy=false;
        for(const b of actions.children)b.disabled=!windows&&!b.classList.contains('desktop-deny');
      }
    }
    button(actions,'Разрешить управление ПК и продолжить',()=>decide(true));
    actions.lastChild.className='desktop-allow';actions.lastChild.disabled=!windows;
    button(actions,'Настроить доступ',()=>showScreen({screen,project:pid,save:value=>{
      if(!current())throw Error('Карточка задания изменилась.');
      screen=value;error.textContent='';describe();
    }}));
    actions.lastChild.className='desktop-config';actions.lastChild.disabled=!windows;
    button(actions,'Отказать',()=>decide(false));
    actions.lastChild.className='desktop-deny';
  }
  function prepareTeam(card,j,route){
    const prompt=el('prompt'),dialog=currentDialog();
    if(submitting||!supported||!card.el.isConnected)throw Error('Дождитесь загрузки рабочей папки.');
    if(prompt.value.trim()||readTray().length)throw Error('Сначала сохраните или уберите черновик и вложения из поля ввода.');
    const index=dialog.messages.findIndex(m=>m.job===j.ID);
    if(index<0)throw Error('Откройте диалог с исходным запросом.');
    const user=dialog.messages[index-1];

    if(route!=='auto'&&activeTeam().length<2)throw Error('Добавьте исполнителя через «+ Роль» и повторите передачу.');
    setTarget(null);
    el('dev-route').value=route;
    paintChoice();
    for(const input of [toolConsent,sshConsent,el('dev-screen')])input.checked=false;
    prompt.value=user?.kind==='user'&&user.text?user.text:j.Spec.Goal;
    prompt.dispatchEvent(new Event('input',{bubbles:true}));
    prompt.focus();
    status().textContent=({new:'Новый проект',team:'Команда · доработка',auto:'Авто'})[route]+' · Перенесён только текст запроса. Проверьте его, добавьте уточнения и нужные разрешения, затем нажмите «Отправить».';
  }
  function clarificationChoices(j){
    const choices=[];
    for(const option of j.Options||[]){
      const clean=option.trim();
      if(clean&&!choices.some(v=>v.toLowerCase()===clean.toLowerCase()))choices.push(clean);
    }
    if(choices.length<2){
      for(const value of ['Выбери рекомендуемый вариант и укажи допущения','Начни с минимальной рабочей версии']){
        if(!choices.includes(value))choices.push(value);
        if(choices.length>=2)break;
      }
    }
    return choices;
  }
  function draw(card,j){
    card.version=j.Version;
    const preserve=card.el.querySelector('.chat-run-details')?.open;
    const previous=card.el.querySelector('.flow-scroll');
    const previousBoard=card.el.querySelector('.team-board');
    const draft=card.host.querySelector('.chat-run-reply')?.value||card.el.querySelector('textarea')?.value||'';
    const wrap=card.el;wrap.replaceChildren();
    if(j.Decision&&(j.Spec.Mode!=='single'||j.Decision.action==='request_permission')){
      wrap.append(node('div','dev-decision-note',[decisionTitles[j.Decision.action],j.Decision.reason].filter(Boolean).join(' · ')));
    }
    if(j.Spec.Mode==='single'){
      wrap.classList.add('dev-single');card.done=terminal.has(j.State);

      const body=node('div','msg-body');wrap.append(body);
      if(j.Report)renderChatText(body,j.Report);else body.textContent=text(j.Reason||j.State);
      if(j.State==='completed'&&j.Spec.Goal){
        const row=node('div','dev-handoff');
        if(j.Decision?.action==='request_permission'&&j.Decision.permission==='desktop'&&j.Spec.Direct){
          desktopPermission(card,j,row);
        }else if(j.Decision?.action==='request_permission'){
          button(row,'Проверить разрешения и повторить запрос',()=>prepareTeam(card,j,'auto'));
        }else{
          row.append(node('span','','Передать команде'));
          button(row,'Новый проект',()=>prepareTeam(card,j,'new'));
          button(row,'Доработать текущий',()=>prepareTeam(card,j,'team'));
        }
        wrap.append(row);
      }
      workspacePanel(card,j);
      if(j.State==='running'||['paused','blocked'].includes(j.State)){
        const act=async Action=>{await post({Action,...jobFields(j)},card.item.project);await load(card)};
        if(j.State!=='running')button(wrap,'Продолжить',()=>act('resume'));
        button(wrap,'Остановить',()=>act('cancel'));
      }
      return;
    }
    if(j.Spec.Mode==='developer'&&!j.Spec.Quick&&!j.Spec.RunOnly){
      const count=Object.keys(j.Team||{}).length-1;
      wrap.append(node('div','run-route',count>0?'Командная разработка · исполнителей '+count:'Разработка · только главная роль'));
    }
    wrap.append(node('strong','chat-run-state',j.State==='running'&&j.Stage==='planning'?(j.Clarifications?.length?'Ответ принят · ':'')+'Прораб составляет план':text(j.State)));
    if(j.Reason)wrap.append(node('div','muted',text(j.Reason)));
    usagePanel(card,j);
    interventionLog(card,j);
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
      if(current&&!card.focusTask&&!previous)flow.scrollTop=Math.max(0,current.offsetTop-60);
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
        const highlight=()=>{for(const b of options.children)b.setAttribute('aria-pressed',String(reply.value===b.textContent))};
        for(const choice of clarificationChoices(j)){
          const b=node('button','',choice);b.type='button';
          b.onclick=()=>{reply.value=choice;highlight();reply.focus()};
          options.append(b);
        }
        reply.oninput=highlight;highlight();
        wrap.insertBefore(node('div','muted','Выберите вариант или напишите свой ответ и нажмите «Ответить».'),actions);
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
    dockTask(card,j);
  }
  async function load(card){
    if(!card.host.isConnected||!card.el.isConnected)return;
    if(card.loading){card.pending=true;return}
    card.loading=true;
    try{
      const data=await api(base+'/'+card.item.job+'?chat=1');
      if(!card.host.isConnected||!card.el.isConnected)return;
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
      if(!card.host.isConnected){card.el.remove();cards.delete(id)}
      else if(!card.done)load(card);
    }
  },1100);
  function mount(item,box){
    const content=node('div','chat-run','Загружаю ход задачи…');box.append(content);
    cards.get(item.job)?.el.remove();
    const host=node("div","work-answer");box.append(host);host.append(content);
    const card={item,host,el:content};
    cards.set(item.job,card);queueMicrotask(()=>load(card));
  }
  const jobStatus=j=>text(j.State);
  function paintChoice(){
    const choice=el('dev-route').value;
    for(const b of document.querySelectorAll('.dev-routing button')){
      const value=choice==='new'?'team':['consult','inspect','quick','plan','run'].includes(choice)?'solo':choice;
      b.setAttribute('aria-pressed',String(b.dataset.choice===value));
    }
  }
  for(const b of document.querySelectorAll('.dev-routing button'))b.onclick=()=>{
    el('dev-route').value=b.dataset.choice;paintChoice();el('prompt').focus();
  };
  el('dev-route').onchange=paintChoice;
  const automaticRoute=c=>c==='auto'||c==='solo';
  const decisionTitles={operator:'Обработка заявки',reply:'Ответ Прораба',request_permission:'Нужно разрешение',create_plan:'План разработки',ask_user:'Уточнение требований',inspect_project:'Анализ проекта',quick_edit:'Точечная правка',use_tools:'Работа с инструментами',run_checks:'Запуск проверок',delegate_task:'Добавить поручения',update_plan:'Изменить план',reassign_task:'Сменить исполнителя',pause_task:'Приостановить этап',resume_task:'Продолжить этап',cancel_task:'Удалить этап',complete_project:'Принять проверенный результат'};
  async function askDirector({view,team,goal,choice,prev,active,files,valid}){
    const lead=team[0],route=routesFor(view,[lead]).get(lead),external=route.Class!=='local';
    if(external&&!consent.checked)throw Error('Разрешите передачу запроса главной модели вне этого ПК.');
    const same=j=>j&&j.Team[j.Spec.Lead]?.Name===lead&&j.Bindings[j.Spec.Lead]===route.Binding;
    const solo=choice==='solo';
    const focus=!solo&&same(active)&&!files.length?active:null;
    const capabilities=[files.length&&'attachments',el('dev-screen').checked&&'desktop',el('dev-web').checked&&'web',toolConsent.checked&&'MCP',sshConsent.checked&&'SSH',extras().image&&'image'].filter(Boolean);
    const recall=el('dev-recall').checked?(await local('route',{Choice:'consult',Goal:goal})).Recall||[]:[];
    if(external&&(focus||recall.length)&&!await confirmDialog([focus?'Прораб получит цель, этапы и краткие результаты текущего задания.':'',recall.length?'Память и навыки · '+recall.map(r=>r.Title).join(', '):''].filter(Boolean).join('\n'),'Передать контекст Прорабу?'))return;
    if(!valid())throw Error('Проверьте диалог и отправьте запрос ещё раз.');
    const spec={Mode:'single',Strategy:'assisted',Pipeline:'initial',Goal:goal,ChatRoles:[lead],Trigger:'once',Parallel:1,External:external,Recall:recall,UseBoard:el('chat-facts').checked,
      Direct:{Solo:solo,Roles:solo?[lead]:team,Active:focus?.ID||'',Capabilities:capabilities}};
    if(same(prev)&&prev.Spec.Mode==='single'&&prev.State==='completed')spec.Parent=prev.ID;
    const box=el('dev-decision'),projectID=view.Project;
    let stop=false;
    box.hidden=false;box.firstElementChild.textContent=lead+' · выбирает способ работы…';
    box.lastElementChild.onclick=()=>{stop=true};
    try{
      const data=await post({Action:'start',Spec:spec,Attachments:files,Targets:{[lead]:route.Binding}},projectID);
      for(;;){
        const j=await api(base+'/'+data.id+'?chat=1');
        if(!valid()||stop){
          if(!terminal.has(j.State))await post({Action:'cancel',...jobFields(j)},projectID);
          throw Error('Выбор сценария остановлен. Новая работа не запущена.');
        }
        if(j.State==='completed'&&j.Decision)return j;
        if(j.State!=='running')throw Error('Прораб не выбрал сценарий · '+(j.Tasks[0]?.Attempts?.at(-1)?.Diagnostic||jobStatus(j)||j.State)+'. Повторите запрос или выберите сценарий вручную.');
        const reason=j.Tasks[0]?.Reason;
        box.firstElementChild.textContent=lead+' · '+(reason?text(reason):'выбирает способ работы…');
        await new Promise(resolve=>setTimeout(resolve,350));
      }
    }finally{box.hidden=true;box.lastElementChild.onclick=null}
  }
  async function manageGraph(card,proposal,valid){
    const j=card?.data,d=proposal.Decision,action=d.action;
    if(!j||proposal.Spec.Direct.Active!==j.ID)throw Error('Нет подходящего задания в этом диалоге.');
    const t=j.Tasks.find(x=>x.id===d.task);
    if(action==='get_worker_status')return [j.Spec.Goal,jobStatus(j),...j.Tasks.map(x=>stage(x)+' · '+j.Team[x.agent].Name+' · '+jobStatus(x))].join('\n');
    if(action==='get_worker_output'){
      if(!t)throw Error('Этап не найден. Обновите граф.');
      const live=j.Live?.find(v=>v.Task===t.id);
      return [t.id,j.Team[t.agent].Name,jobStatus(t),t.Result||live?.Text||live?.Tools?.join(', ')||'Результата пока нет'].join('\n');
    }
    const finish=action==='complete_project';
    if(finish&&j.State!=='waiting_release')return 'Результат ещё не готов к приёмке. Проверьте этапы на графе.';
    if(j.Version!==proposal.FocusVersion)throw Error('Граф изменился во время ответа. Проверьте его и повторите запрос.');
    const details=[j.Spec.Goal,d.reason,t&&[d.task,t.prompt].join(' · '),d.agent&&j.Team[d.agent]?.Name,d.text,...(d.tasks||[]).map(a=>[a.id,j.Team[a.agent]?.Name,a.prompt,a.criteria,...a.depends||[],...a.files||[]].join(' · '))];
    if(!await confirmDialog(details.filter(Boolean).join('\n'),decisionTitles[action]+'?'))return;
    if(!valid()||card.data.Version!==proposal.FocusVersion)throw Error('Задание изменилось, повторите запрос.');
    await post({Action:finish?'approve':'direct_apply',...jobFields(j),Value:proposal.ID},card.item.project);
    await load(card);
    return 'Прораб · '+decisionTitles[action]+' · '+(d.reason||'Граф обновлён');
  }
  async function launch(text,attachments){
    submitting=true;
    let selectedMode=mode();const dialog=currentDialog(),team=activeTeam();
    try{
      if(!supported||!team.length)throw new Error('Выберите рабочую папку и главную роль.');
      const snapshot=consentTeam;
      const view=await api(base+'?catalog=1');
      if(dialog!==currentDialog()||snapshot!==consentTeam)throw new Error('Команда изменилась. Проверьте её и отправьте задачу снова.');
      project=view.Project;
      let spec={},goal=text,simple=false,Access,proposal,answerID,toolsOnly=false;
      const dev=selectedMode==='developer',choice=el('dev-route').value;
      const jobs=[...cards.values()].filter(c=>c.el.isConnected&&c.data&&c.item.project===project).reverse();
      const running=jobs.find(c=>c.data.Spec.Mode==='developer'&&!c.done);
      const screen=dev&&el('dev-screen').checked,web=dev&&el('dev-web').checked;
      const Screen=screen?(extras().Screen||{Role:team[0],Mode:'auto'}):undefined;
      if(screen&&!team.includes(Screen.Role))throw Error('Выберите доступную роль в «Зрение и ввод».');
      if(dev){
        const automatic=choice==='auto'||choice==='solo';
        const valid=()=>dialog===currentDialog()&&consentTeam===snapshot&&selectedMode===mode()&&el('dev-route').value===choice&&el('prompt').value.trim()===text&&JSON.stringify(readTray())===JSON.stringify(attachments);
        let intent=automatic?(await local('route',{Goal:text,Choice:'control'})).Intent:choice;
        if(!running&&intent==='status')intent='';
        let chosen=targetStep?.dialog===dialog?targetStep:null;
        const control=['status','pause','resume','cancel','undo'].includes(intent);
        const subject=chosen?.card||(intent==='undo'?jobs.find(c=>c.data.Applied&&!c.data.RolledBack):running);
        const job=subject?.data;
        let answer=job?.State==='waiting_input'&&subject===jobs[0]&&automatic&&!control&&!chosen;
        if(answer&&text.trim().endsWith('?')){
          answer=await confirmDialog('Передать это сообщение как ответ на вопрос «'+job.Question+'»? При отказе оно пойдёт отдельным запросом.','Ответить Прорабу?');
        }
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
          setTarget(null);el('prompt').value='';saveDialogs();renderThread(true);status().textContent='';return;
        }
        if(choice==='solo'&&screen&&Screen.Role!==team[0])throw Error('Для другой роли выберите «Авто» или укажите главную роль в «Зрение и ввод».');
        if(choice==='solo')team.splice(1);
        if(choice==='team'&&team.length<2)throw Error('Для команды добавьте хотя бы одного исполнителя через «+ Роль».');
        if(automatic){
          proposal=await askDirector({view,team,goal:goal||'Изучи вложения.',choice,prev:jobs[0]?.data,active:running?.data,files:attachments,valid});
          if(!proposal)return;
          const d=proposal.Decision;
          switch(d.action){
            case 'reply':case 'request_permission':
              if(attachments.length&&d.action==='reply')intent='consult';
              else {answerID=proposal.ID;intent='consult'}
              break;
            case 'operator':selectedMode='operator';intent='consult';break;
            case 'inspect_project':intent='inspect';break;
            case 'quick_edit':intent='quick';break;
            case 'run_checks':intent='run';break;
            case 'ask_user':case 'create_plan':intent=d.scope;break;
            case 'use_tools':intent='consult';toolsOnly=true;break;
            default:{
              const msg=await manageGraph(running,proposal,valid);
              if(!msg)return;
              dialog.messages.push({kind:'user',who:'Вы',text},{kind:'answer',who:'Agentum',text:msg});
              el('prompt').value='';saveDialogs();renderThread(true);status().textContent='';return;
            }
          }
        }
        const route=answerID?{Pipeline:'initial'}:await local('route',{Goal:text,Choice:intent});
        simple=selectedMode!=='operator'&&['consult','inspect','plan','deploy'].includes(intent);
        if(['quick','run'].includes(intent)&&!route.Paths?.length)throw Error('Нет подходящих исходников в папке. Проверьте проект или выберите «Новый проект».');
        if(screen&&!answerID&&Screen.Role!==team[0]&&(simple||intent==='quick')){
          if(intent!=='consult')throw Error('Для проверки отдельной ролью выберите «Команда» или назначьте управление главной роли.');
          team.splice(0,team.length,Screen.Role);
          proposal=undefined;
        }
        if(simple||['quick','run'].includes(intent))team.splice(1);
        if(!simple&&!['quick','run'].includes(intent)&&Object.keys(selected()).length&&!toolConsent.checked)throw Error('Подтвердите выбранные инструменты MCP или уберите их в карточке.');
        spec={Mode:simple?'single':selectedMode,Pipeline:route.Pipeline,Paths:route.Paths||[],Quick:intent==='quick',RunOnly:intent==='run'};
        if(proposal&&!answerID&&text)spec.DecisionID=proposal.ID;
        if(intent==='plan')goal='Составь только план. Не выполняй действия. '+text;
        if(intent==='deploy')goal='Опиши план развёртывания. Без выполнения команд. '+text;
        if(screen&&['plan','deploy','run'].includes(intent))throw Error('Для управления ПК выберите «Вопрос без файлов», «Быстрая правка» или «Команда».');
        const notes=[...route.Stack||[],...route.Scripts||[],route.Partial?'Выборочный снимок исходников':''].filter(Boolean).join(' · ');
        const active=running?.data;
        const context=[proposal?.Decision?.brief,notes,...(el('dev-recall').checked?route.Memory||[]:[]),simple&&active&&intent!=='consult'?active.Spec.Goal+' · '+active.Tasks.map(t=>t.id+' '+t.State).join(', '):''].filter(Boolean).join('\n');
        spec.ContextNote=context.slice(0,950);
        if(el('dev-recall').checked&&!spec.RunOnly)spec.Recall=route.Recall||[];
        const prev=jobs[0]?.data;
        if(simple&&prev?.Spec.Mode==='single'&&prev.State==='completed'&&prev.Team[prev.Spec.Lead].Name===team[0]&&prev.Team[prev.Spec.Lead].Model===view.Catalog.Roles.find(r=>r.Name===team[0])?.Model)spec.Parent=prev.ID;
      }
      const routes=routesFor(view,team);
      const remote=team.filter(n=>routes.get(n).Class!=='local');
      if(remote.length&&!consent.checked)throw new Error('Для отправки вне этого ПК отметьте разрешение над полем ввода. Роли · '+remote.join(', '));
      if(!answerID&&remote.length&&(spec.Paths?.length||spec.ContextNote||spec.Recall?.length)){
        if(!await confirmDialog('Получатели · '+remote.join(', ')+'\nФайлы для анализа · '+(spec.Paths||[]).join(', ')+'\n'+(spec.ContextNote||'')+(spec.Recall?.length?'\nПамять и навыки · '+spec.Recall.map(r=>r.Title).join(', '):'')+'\nСодержимое выбранных исходников и сведения о проекте будут переданы моделям.','Передать контекст проекта?'))return;
      }
      if(selectedMode==='operator'&&screen)throw Error('Для обработки заявки оператором отключите ручной запрос управления ПК.');
      if(!answerID&&screen){
        const owner=routes.get(Screen.Role);
        if(owner.Class!=='local'&&(!owner.Vision||!owner.Tools||Screen.JSON||Screen.Mode==='helper'))throw Error('Выберите локальный API на этом ПК или внешнюю модель со зрением и вызовами функций. Помощник и JSON доступны локально.');
        const source=Screen.Mode==='uia'?'Названия элементов активного окна без снимков':Screen.Mode==='helper'?'Снимки всех мониторов получит '+Screen.Helper+'. Исполнитель получит описание и элементы окна':'Снимки всех мониторов и элементы активного окна';
        if(!await confirmDialog('«'+Screen.Role+'» · '+owner.Ref+' · '+screenModes[Screen.Mode]+'\n'+source+'. '+(owner.Class==='local'?'':'Данные уйдут за пределы ПК. ')+(remote.length?'Итоги работы могут быть переданы внешним участникам команды. ':'')+'Агент сможет пользоваться мышью и клавиатурой с вашими правами. Закройте личные окна. Одно задание, до 60 минут. Движение мыши поставит управление на паузу. Удерживайте Esc для остановки.','Разрешить управление ПК?'))return;
      }
      if(dialog!==currentDialog()||snapshot!==consentTeam)throw Error('Команда изменилась. Отправьте ещё раз.');
      Access=simple&&!toolsOnly?{}:(takeAccess()||{});
      if(dev){Access.Web=selectedMode!=='operator'&&web&&(toolsOnly||!automaticRoute(choice)||!!proposal?.Decision?.web);Access.Desktop=screen;Access.Screen=Screen;el('dev-screen').checked=false}
      if(simple&&!toolsOnly){sshConsent.checked=false;toolConsent.checked=false}
      const data=answerID?{id:answerID}:await post({Action:'start',Access,Attachments:attachments,Targets:Object.fromEntries(team.map(n=>[n,routes.get(n).Binding])),
        Spec:{Mode:selectedMode,...spec,Goal:goal,ChatRoles:team,MCP:simple&&!toolsOnly?undefined:takeTools(),UseBoard:selectedMode==='developer'&&el('chat-facts').checked,Strategy:selectedMode==='operator'?'automatic':'assisted',
          Hybrid:selectedMode==='developer'&&team.length>1&&el('chat-hybrid').checked,
          Parallel:Math.min(4,Math.max(1,team.length-(selectedMode==='developer'&&el('chat-hybrid').checked?0:1))),External:remote.length>0,Trigger:'once'}});
      const give={kind:'user',who:'Вы',text,attachments:attachments.map(({name,mime,size})=>({name,mime,size}))};
      const response={kind:'answer',who:simple?team[0]:modeNames[selectedMode]+' · '+team[0],text:'',job:data.id,project};
      if(dialog.messages.length===0&&text)dialog.title=text.replace(/\s+/g,' ').slice(0,40);
      dialog.messages.push(give,response);
      if(dialog===currentDialog()){
        if(dev&&['new','team'].includes(choice)&&el('dev-route').value===choice)el('dev-route').value='auto';
        paintChoice();
        if(el('prompt').value.trim()===text&&JSON.stringify(readTray())===JSON.stringify(attachments)){el('prompt').value='';clearTray()}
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
