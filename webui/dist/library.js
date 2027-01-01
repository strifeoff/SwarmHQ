'use strict';
// A single project-scoped view. All actionable data returns to the server for
// revision and approval checks. Packets never carry provider configuration.
async function openAgentLibrary({action,show,panel,notice,modal,base,post,selected,bindTools,routesFor}) {
  const title='Библиотека проекта';
  const labels={memory:'Память',skill:'Навыки',role:'Роли',tools:'Наборы MCP',history:'Опыт',schedule:'Фоновые задания'};
  let tab='skill',query='',seq=0;
  show(title);
  const dialog=currentDialog(),view=await api(base+'?catalog=1'),pid=view.Project;
  const call=(Action,fields={})=>api(base+'/library',{method:'POST',headers:{'X-Agentum-Project':pid},body:{Action,...fields}});
  const ref=e=>({ID:e.ID,Version:e.Version});
  const section=()=>node('section','lib-section');
  const row=()=>node('div','dev-row');
  const input=(placeholder,value='')=>{
    const f=node('input');f.placeholder=placeholder;f.value=value;f.type='text';f.setAttribute('aria-label',placeholder);return f;
  };
  function field(box,label,control){const l=node('label','muted',label);l.append(control);box.append(l)}
  const changed=()=>dialog!==currentDialog()||!modal.open||el('integration-title').textContent!==title;
  function editor(e={}){
    const box=section(),name=input('Название',e.Title),role=input('Пусто — всем ролям',e.Role),body=node('textarea');
    name.maxLength=110;body.rows=6;body.maxLength=4000;body.value=e.Body||'';
    field(box,'Название',name);
    if(tab==='memory'||tab==='skill')field(box,'Только для роли',role);
    if(tab==='role'&&!e.ID){
      const copy=node('select');copy.add(new Option('Скопировать инструкцию из роли…',''));
      for(const r of state.roles)copy.add(new Option(r.name,r.name));
      copy.onchange=()=>{const r=state.roles.find(r=>r.name===copy.value);if(r){name.value=r.name;body.value=r.system||''}};
      box.append(copy);
    }
    const names=e.Tools||Object.keys(selected());
    if(tab==='tools')box.append(node('p','muted',names.length?'Инструменты команды · '+names.join(', '):'Сначала выберите инструменты через «+ Роль → MCP».'));
    field(box,tab==='role'?'Инструкция роли':tab==='tools'?'Комментарий':'Содержание',body);
    const buttons=row();box.append(buttons);
    action(buttons,'Сохранить на проверку',async()=>{
      if(tab==='tools'&&!names.length)throw Error('Нет выбранных инструментов MCP');
      await call('save',{...ref(e),Item:{Kind:tab,Title:name.value.trim(),Body:body.value.trim(),Role:role.value.trim(),Tools:tab==='tools'?names:undefined}});
      query='';await draw();
    }).className='primary';
    action(buttons,'Отмена',draw);
    const grid=node('div','lib-grid');grid.append(box);
    panel.replaceChildren(grid);name.focus();
  }
  async function preview(file){
    if(!file||file.size>65536)throw Error('Нужен файл Agentum JSON до 64 КиБ.');
    const packet=JSON.parse(await file.text());
    const item=await call('preview',{Package:packet});
    const box=section();
    box.append(node('strong','',labels[item.Kind]+' · '+item.Title),node('p','muted','SHA-256 совпадает. Это проверка целостности. Авторство файла не подтверждено.'),node('pre','',JSON.stringify(item,null,2)));
    action(box,'Импортировать на проверку',async()=>{await call('import',{Package:packet});tab=item.Kind;query='';await draw()});
    action(box,'Отмена',draw);panel.replaceChildren(box);
  }
  function entry(e){
    const box=section(),head=node('div','integration-head'),buttons=row(),approved=e.State==='approved';
    head.append(node('strong','',e.Title),node('small',approved?'lib-ok':'lib-wait',approved?'Одобрено':'На проверке'));
    box.append(head,node('small','muted',[e.Origin==='manual'?'Создано вручную':e.Origin==='import'?'Импорт':'Из задания '+e.Origin.slice(0,8),e.Role,'v'+e.Version].filter(Boolean).join(' · ')));
    box.append(node('pre','',[e.Body,...e.Tools||[]].filter(Boolean).join('\n')),buttons);
    const mutate=async act=>{await call(act,ref(e));await draw()};
    action(buttons,approved?'Отключить':'Одобрить',()=>mutate(approved?'disable':'approve')).className=approved?'':'primary';
    action(buttons,'Изменить',()=>editor(e));
    if(approved&&e.Kind!=='memory'){
      action(buttons,'Экспорт JSON',async()=>{
        const packet=await call('export',ref(e));
        const link=node('a');link.download='Agentum-'+e.Kind+'-'+e.ID.slice(-8)+'.json';
        link.href=URL.createObjectURL(new Blob([JSON.stringify(packet,null,2)],{type:'application/json'}));link.click();setTimeout(()=>URL.revokeObjectURL(link.href),30000);
      });
      if(e.Kind==='role')action(buttons,'Добавить в команду',async()=>{
        if(changed())return;
        const model=state.roles.find(r=>r.name===state.main)?.model;
        if(!model)throw Error('Сначала выберите главную модель');
        modal.close();await addRoleFromLibrary({name:e.Title,system:e.Body,model,tools:[]});
      });
      if(e.Kind==='tools')action(buttons,'Выбрать для команды',async()=>{
        const servers=await api('/api/mcp'),draft={};
        for(const name of e.Tools){
          const found=servers.filter(s=>s.ID&&s.Tools?.some(t=>t.function.name===name));
          if(found.length!==1)throw Error('Подключите один доверенный сервер MCP для '+name);
          draft[name]=found[0].ID;
        }
        if(changed())return;bindTools(draft);modal.close();
      });
    }
    action(buttons,'Удалить',()=>{buttons.replaceChildren();action(buttons,'Подтвердить удаление',()=>mutate('remove'));action(buttons,'Отмена',draw)});
    return box;
  }
  async function schedules(root){
    const latest=await api(base);
    if(latest.Project!==pid)throw Error('Проект изменился');
    const box=section(),goal=node('textarea'),trigger=node('select'),every=input('Минуты','60'),clock=input('Время','09:00'),allow=node('input');
    const lead=state.main;allow.type='checkbox';clock.type='time';every.type='number';every.min=1;every.max=43200;
    trigger.add(new Option('Каждые N минут','interval'));trigger.add(new Option('Каждый день','daily'));
    trigger.onchange=()=>{clock.hidden=trigger.value!=='daily';every.hidden=!clock.hidden};trigger.onchange();
    goal.rows=3;goal.placeholder='Повторяющийся запрос главной роли';
    box.append(node('strong','','Фоновый агент · '+(lead||'роль не выбрана')),node('p','muted','Работает, пока запущен Agentum с этой папкой. Только текст запроса, без доступа к файлам, экрану и командам. Смена модели или роли остановит расписание.'),goal,trigger,every,clock);
    const label=node('label');label.append(allow,' Разрешаю повторные запросы и расход токенов, включая передачу выбранной внешней модели.');box.append(label);
    action(box,'Создать расписание',async()=>{
      if(!allow.checked||!goal.value.trim()||!lead||changed()||lead!==state.main)throw Error('Проверьте роль, запрос и согласие');
      const route=routesFor(view,[lead]).get(lead);
      await post({Action:'schedule',Targets:{[lead]:route.Binding},Spec:{Mode:'single',ChatRoles:[lead],Goal:goal.value.trim(),Trigger:trigger.value,Daily:clock.value,Interval:Number(every.value),Strategy:'automatic',Parallel:1,External:route.Class!=='local'}},pid);await draw();
    }).className='primary';
    root.append(box);
    for(const s of latest.Schedules||[]){
      if(s.Spec.Mode!=='single'||s.State==='stopped')continue;
      const item=section(),buttons=row();
      item.append(node('strong','',s.Spec.Goal),node('small','muted',[s.Spec.ChatRoles?.[0],s.State==='active'?'Далее · '+new Date(s.Next).toLocaleString():'Пауза','Запусков '+s.Runs,s.Error].filter(Boolean).join(' · ')),buttons);
      const send=async Action=>{await post({Action,...ref(s)},pid);await draw()};
      if(s.State==='active')action(buttons,'Запустить сейчас',()=>send('trigger'));
      action(buttons,s.State==='active'?'Пауза':'Продолжить',()=>send(s.State==='active'?'pause_operator':'resume_operator'));
      action(buttons,'Остановить',()=>send('stop_operator'));
      if(s.Last)action(buttons,'Последний ответ',async()=>{
        const result=item.querySelector('pre')||node('pre');item.append(result);
        do{
          const j=await api(base+'/'+s.Last+'?chat=1');
          result.textContent=j.Report||j.Reason||(j.State==='running'?'В работе…':j.State);
          if(j.State!=='running')break;
          await new Promise(resolve=>setTimeout(resolve,2000));
        }while(!changed()&&item.isConnected);
      });
      root.append(item);
    }
  }
  async function draw(){
    const req=++seq,nav=row(),root=node('div','lib-grid');
    if(changed())return;
    panel.replaceChildren(nav,root);
    for(const [id,title] of Object.entries(labels)){
      const b=action(nav,title,()=>{tab=id;query='';return draw()});
      b.classList.toggle('primary',id===tab);
    }
    if(tab==='schedule')return schedules(root);
    const v=await call('list',{Query:query});if(req!==seq||changed())return;
    const search=row(),q=input('Поиск по проекту',query);
    q.maxLength=120;search.append(q);
    const submit=()=>{query=q.value.trim();return draw()};
    action(search,'Найти',submit);q.onkeydown=e=>{if(e.key==='Enter'){e.preventDefault();submit().catch(e=>notice.textContent=e.message)}};
    root.append(search);
    if(tab==='history'){
      root.append(node('p','muted','Завершено '+v.Passed+' · после исправлений '+v.Repaired+' · требуют внимания '+v.Blocked));
      for(const x of v.History||[]){
        const item=section();
        item.append(node('strong','',x.Goal),node('small','muted',new Date(x.Updated).toLocaleString()+' · '+x.State),node('pre','',[x.Problem,x.Solution].filter(Boolean).join('\n')));
        action(item,'Сохранить как навык',()=>{tab='skill';editor({Title:x.Goal.replace(/\s+/g,' ').slice(0,60),Body:[x.Problem,x.Solution].filter(Boolean).join('\n')})});
        root.append(item);
      }
      return;
    }
    action(search,'+ Создать',()=>editor());
    const file=node('input');file.type='file';file.accept='.json';file.hidden=true;
    file.onchange=()=>preview(file.files[0]).catch(e=>notice.textContent=e.message);search.append(file);
    action(search,'Импорт',()=>file.click());
    const list=(v.Entries||[]).filter(e=>e.Kind===tab);
    root.append(node('p','muted',tab==='memory'?'Факты и предпочтения только для этой папки. Память не экспортируется.':tab==='tools'?'Переносятся только названия инструментов. Доверенный сервер подключается на каждом ПК отдельно.':tab==='role'?'Шаблон роли получит текущую главную модель без её ключей и разрешений.':'После успешных проверок появятся предложения. Перед одобрением проверьте содержание. Изменение требует повторного одобрения.'));
    if(!list.length)root.append(node('p','muted','Записей пока нет.'));
    for(const e of list)root.append(entry(e));
  }
  await draw();
}
