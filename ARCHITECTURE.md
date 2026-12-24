# Agentum · аудит и проект архитектуры

**Изменения этапа 1 от 17.12.2026.** [Решение A](docs/adr/0001-coordination.md) принято. Для выбранной папки `cmd/agentum-ui` подключает [LocalFoundation](internal/uiserver/api_foundation.go). При первом обращении открывается [локальный координатор](internal/foundation/engine.go) и один экземпляр [SQLite](internal/foundation/sqlite.go) на проект и контур. Зависимости основного модуля дополнены `modernc.org/sqlite`, `gofrs/flock`, `google/uuid` и `x/sys` 0.36.0. Существующий `network.Manager` обслуживает разрешённые локальные модели. [Отчёт по реализации](DEVELOPMENT.md#stage1) заменяет выводы аудита для вложений, блокировки ключей и сценария работы со знаниями. Ниже сохранена исходная карта до изменений.

**Этап 0, 16 декабря 2026 года.** Проверены основной модуль `agentum` версии 0.2.0, ветка `dev`, коммит `65d741e` и отдельно рабочее дерево с незавершёнными вложениями. Разделы «Сейчас» описывают код. Все целевые контракты и решения ниже предложены для обсуждения. Приложение, права, сервер и релизы на этом этапе не менялись.

**Главный вывод.** Прораб уже выбирает исполнителя с помощью модели. Сетевой протокол позволяет распределить генерацию ответов между двумя ПК. После остановки процесса теряются очередь и сведения о выполнении поручений. Для длительной работы нужна сохранённая история решений и попыток. Первый полезный результат следующего этапа — продолжить согласование с того же шага после перезапуска, один раз применить подтверждённое решение и показать, чем это доказано.

[Проверки, дефекты и миграция](DEVELOPMENT.md) · [API](API.md) · [Данные](DATA_MODELS.md) · [Режимы и процессы](PIPELINES.md) · [Безопасность](SECURITY.md) · [Выбор архитектуры](docs/adr/0001-coordination.md)

## Сейчас. Путь запроса

~~~mermaid
sequenceDiagram
    actor U as Пользователь
    participant UI as webui + uiserver
    participant O as Project / главный Slot
    participant L as Модель Прораба
    participant S as Slot исполнителя
    participant G as Gateway на VPS
    participant N as Agentum Node
    participant M as Strata на узле
    N->>G: heartbeat и исходящий GET next
    U->>UI: Вопрос
    UI->>O: POST /api/chat → SpawnWithImages
    O->>L: Session + описания Tools
    L-->>O: list_models, spawn_task(role, node, model, prompt)
    O->>S: Проверка политики и постановка tN в очередь
    O-->>L: ID поручения
    L-->>O: collect_result(tN)
    S->>G: POST /v1/chat/completions
    G-->>N: Ответ на next, Work с запросом модели
    N->>M: Локальный запрос генерации
    M-->>N: Фрагменты ответа
    N->>G: POST result с Seq и Done
    G-->>S: SSE
    S-->>O: Task.Done, текст и пути артефактов
    O->>L: Результат инструмента
    L-->>O: Итоговый ответ
    O-->>UI: События ответа, done или error
    UI-->>U: Ответ
~~~

Показан один из вариантов, когда главный слот работает на клиенте и выбрал модель другого ПК. Инициатором связи с VPS выступает Node. При прямом выборе локальной модели путь заканчивается в её провайдере. При выборе `Network/orchestrator` второй вариант Прораба живёт внутри Gateway на время одного HTTP-запроса. Подробности сетевой настройки приведены в [инструкции для узлов](docs/network.md).

1. [cmd/agentum-ui/main.go](cmd/agentum-ui/main.go) в `run` связывает реестр провайдеров, `network.Manager`, инструменты, подтверждения, роли, журнал и проект. Приложение обслуживает встроенный [webui](webui/webui.go) на loopback. [cmd/agentum](cmd/agentum/) содержит CLI для прямого чата и `runProject` для набора ролей. MCP подключается на пути CLI. Настройки сети `local/client/node/mixed` определяют транспорт, независимо от типа пользовательской работы.
2. [handleChat](internal/uiserver/api_work.go) проверяет вход, выбирает запрошенную или главную роль, резервирует её для потока SSE и создаёт задачу. Занятый чат возвращает 409. Есть отдельный фоновый `handleSpawn`. При разрыве ожидающего чата вызывается `Cancel`. Для смены проекта UI перезапускает рабочее окружение.
3. [NewProject, newSlot, fillTools, SetRoles](internal/orchestr/project.go) создают по последовательному исполнителю на роль. Главный слот получает `spawn_task`, `check_task`, `collect_result`, `list_tasks`, `cancel_task`, `send_message`. Отключение сетевого автовыбора само по себе не запрещает локальные поручения. Настройки ролей применяются в живом проекте.
4. [instructions, delegate и checkTarget](internal/orchestr/network.go) дают модели каталог узлов и моделей, предпочтения, подсказку о независимой проверке. Go проверяет роль, запрет делегирования главной роли, закрепления, `AutoNode`, `AutoModel` и политику данных. Пример ссылки — `Network/pc1/Strata/model-id`. Поле `Verify` меняет инструкцию модели. Отдельной обязательной приёмки нет.
5. [Project.spawn и Task.settle](internal/orchestr/tasks.go) регистрируют `tN` в памяти. Состояние `running` выставляется до помещения в очередь ёмкостью 32. В разных ролях возможен параллелизм. При `Routing.Enabled` ограничены активные делегации, связана отмена с родительским контекстом, выделяется отдельная история. Общая файловая система сохраняется. Завершение через `sync.Once` даёт `done/failed/cancelled`. Задачи остаются в коллекции проекта без долговременного индекса и очистки по сроку.
6. [Slot.execute](internal/orchestr/slot.go) запускает [Session.RunImages](internal/core/session.go). Модель выдаёт текст и запросы инструментов, ответы инструментов возвращаются в цикл. Есть ограничение параллелизма инструментов, защита от повторов, [сжатие контекста и бюджеты](internal/orchestr/limits.go). [budgeted.ChatStream](internal/orchestr/budget.go) оборачивает вызовы провайдера. Размер контекста, общий расход и пределы попыток имеют разный смысл.
7. [collectResultTool и остальные инструменты](internal/orchestr/tools.go) позволяют дождаться результата, получить ограниченный фрагмент текста до 4000 рун и пути записанных файлов, передать сообщение на следующий шаг. `reassign_task` создаёт новое поручение после ошибки, с ограничением на повтор того же исходного ID. Сквозной истории попыток и доказательства содержимого файла нет.
8. [Manager.run, worker.poll и generate](internal/network/node.go) публикуют только выбранные локальные модели, получают запрос и возвращают поток. Функции, запрошенные удалённой моделью, при разрешении исполняются на стороне инициатора в окружении роли. Нынешний сетевой Worker предоставляет генерацию. Он не получает рабочую копию проекта или произвольную команду оболочки через `mesh.Work`.
9. [Gateway.register, take, infer и accept](internal/gateway/broker.go) ведут каталог, проверяют группу, сессию, наличие модели, паузу, функции и свободные места. В памяти до 16 ожидающих на узел и 128 заданий всего. Ожидание выдачи ограничено 40 с, опрос 18 с, срок активности узла 24 с, время запроса ограничено [протоколом](internal/mesh/protocol.go). При потере узла запрос завершается ошибкой. [Gateway.orchestrate](internal/gateway/foreman.go) создаёт временные роли `worker1…4` и главную модель, ограничивает число вызовов, отклоняет изображение в последнем запросе и не подключает инструменты рабочего стола.

## Сейчас. Какие части сохраняем

| Область | Проверенная точка расширения | Пробел относительно ТЗ |
|---|---|---|
| Режимы, UI и CLI | `cmd/agentum-ui`, `cmd/agentum`, [Server.Handler](internal/uiserver/server.go), `webui/dist`, `appwindow`, `folderpick` | Нет сохранённого выбора сценария и независимых контроллеров. Для Single Agent нужно исключить делегирование на сервере |
| Команда | `roles.Doc`, `rollib`, `SlotSpec`, `SetRoles` | Роль служит ключом слота. Нужны независимые ID агента и версии назначения, несколько агентов одной роли |
| Модели | [providers.Registry](internal/providers/registry.go), `resolver`, OpenAI-совместимые API, Anthropic, ChatGPT, авторизация Qwen, `modelstat`, `usage` | Нужен единый профиль с источником проверки возможностей, давностью, ценой, задержками и связью с конкретным размещением |
| Прораб и задачи | `orchestr.Project`, `Task`, `Slot`, инструменты делегирования, `core.Session` | Нет сохраняемых планов, DAG, приоритетов готовых задач, критериев приёмки, владения попыткой и восстановления |
| Сеть | `cmd/agentum-gateway`, `gateway`, `mesh`, `network`, исходящий HTTPS и SSE | Нужны версии протокола исполнения, реестр доверия, сверка попыток, аппаратная телеметрия и резервы. Счётчик Busy учитывает только число запросов |
| Рабочие среды | `slottools`, `workspace`, SSH/SFTP, [Git и GitHub](docs/github.md), `repo`, `diff` | Есть ручные рабочие копии и проверки занятости. Нет выдачи копии на задачу, прав на файлы и транзакции приёмки набора изменений |
| Инструменты и разрешения | `core.ToolRegistry`, `caps.Setup`, `tools/*`, `mcp`, `permissions`, `policy`, `uiserver.Broker` | Требуется единая проверка каждого действия, устойчивые согласования, ограничение ресурсов, граница изоляции и аудит |
| Память и проекты | `projects.Doc`, `state`, [saveSession/restoreSessions](cmd/agentum-ui/sessions.go), диалоги UI, `keystore` | Есть история и конфигурация. Отсутствуют версия знаний, происхождение фактов, изоляция по субъекту для общей работы и журнал переходов |
| События и операции | `agentlog`, `uiserver/events.go`, `notify`, `selfdev`, `buildinfo` | Нет подтверждения обработки подписчиком, общего trace ID, оператора с расписанием, восстановлением и историей эффектов |
| Поставка | `scripts`, `portable`, `Agentum.app`, `Start.*`, `build/releases`, [Docker](deploy/network/docker/), systemd, Caddy, конфигурация Traefik | Разделить данные пользователя, исходники и состав релиза. Сборка приложения не проверяет работоспособность конкретного развёртывания |

## Предложение. Границы ответственности

~~~mermaid
flowchart TD
    UI[CLI и существующий UI] --> Mode[Mode Manager]
    Mode --> Single[Single Agent]
    Mode --> Dev[Autonomous Developer A / B / C]
    Mode --> Op[Autonomous Operator]
    Dev --> Pipe[Pipeline Engine]
    Op --> Trigger[Триггеры и расписания]
    Trigger --> Pipe
    Pipe --> Lead[Прораб и проверка предложений]
    Lead --> Agents[Agent Manager]
    Agents --> Models[Model Registry]
    Pipe --> Task[Task Engine]
    Single --> Task
    Task --> S[Scheduler]
    S --> Agents
    S --> W[Worker Registry]
    S --> R[Resource Manager]
    Task --> E[Исполнитель попытки]
    E --> P[Permission Manager]
    E --> LLM[Session и модели через провайдеры]
    E --> T[Tool Runtime и workspace]
    T --> P
    LLM --> G[Network и Gateway]
    Task --> DB[(Транзакции и события)]
    Pipe --> DB
    P --> DB
    DB --> Audit[Аудит и мониторинг]
    DB --> Knowledge[Проверенные результаты и знания]
~~~

Стрелки показывают обращения во время работы. Все контроллеры используют одно хранилище в границах проекта. Для читаемости опущены проверки доступа при выдаче контекста, вызове модели, передаче данных и показе результата.

- **Mode Manager** загружает версию настроек, создаёт запуск с одним режимом и контролирует жизненный цикл. Переключение открывает другой запуск. Активные операции сохраняют режим и снимок прав с учётом последующего отзыва.
- **Прораб** получает цель и доступные кандидаты. Модель предлагает декомпозицию, зависимости, команду, конкретных исполнителей, способ проверки и варианты исправления. Контроллер на Go проверяет схему и ограничения, сохраняет основания назначения, запрашивает согласование. При отклонении возвращает конкретные причины. Модель не записывает состояние напрямую.
- **Pipeline Engine** владеет этапами, их версиями и переходами. **Task Engine** владеет логической задачей, рёбрами, попытками, сроками, отменой, артефактами и принятием результата. Этап может ожидать множество задач. Принятая задача открывает зависимые задачи. Только выполнение выходного контракта всего этапа позволяет перейти дальше.
- **Agent Manager** даёт версию инструкций, роль, ограничения и доступные инструменты. **Model Registry** даёт доступные размещения модели с проверенными свойствами. Замена модели не меняет агента. Прошлая попытка ссылается на прежние версии. Удаление активной конфигурации заменяется деактивацией для новых назначений.
- **Scheduler** формирует допустимый набор и проверяет выбор Прораба. **Resource Manager** единолично подтверждает резерв с учётом других проектов и лимитов владельца. Проверка при выдаче обязательна даже при ручном назначении. Непригодное закрепление блокирует выдачу до решения пользователя.
- **Исполнитель** адаптирует существующий `core.Session` к [контракту попытки](DATA_MODELS.md). Входы и результаты проходят через проверяемые ссылки на артефакты. Подтверждённое изменение знаний публикуется отдельной операцией. Поток фрагментов ответа пригоден для показа, завершение подтверждает запись в хранилище.
- **Наблюдаемость** связывает режим, запуск, этап, задачу, попытку, узел и решение по правам. Измерять ожидание и длительность, ошибки по коду, повторы, занятость, возраст heartbeat, ресурсы, задержку первого фрагмента, токены и стоимость с признаком оценки. Для денег записывать тариф, валюту и версию. Неизвестная цена не равна нулю.

## Предложение. Назначение и обмен результатом

1. Контроллер проверяет уникальность вершин, наличие предшественников и отсутствие циклов топологической сортировкой. Сохраняет граф одной версией. Неудачный обязательный предшественник блокирует зависимых с указанием причины. Готовые сортируются по приоритету, времени ожидания и ID.
2. Сначала применяются жёсткие фильтры по правам, классификации данных, роли, закреплениям, наличию инструментов, контексту с запасом на вывод, сроку heartbeat, лимитам и доступным ресурсам. При неизвестной обязательной характеристике назначение ждёт проверки. Прораб получает допустимых кандидатов с качеством для типа работы, задержкой, стоимостью, скоростью, риском очереди. Решение сохраняется вместе с версией каталога.
3. `Manual` фиксирует пользовательский выбор. `Assisted` требует подтверждения предложения. `Automatic` применяет выбор модели только в разрешённых пределах. Если выбор устарел, Go заново проверяет кандидатов и возвращает Прорабу причину. Пределы попыток, времени и цены обязательны для автономных операций и независимы от пользовательского лимита токенов чата.
4. Владелец ресурсов сверяет CPU, RAM, конкретную GPU, VRAM, диск, занятость, температуру, мощность, расписание и предельную длительность. Из бюджета владельца вычитаются действующие резервы. Свободную память по телеметрии проверяют отдельно с учётом ещё не запущенных резервов, чтобы дважды не вычитать уже работающую задачу. Атомарный резерв выдаётся на попытку и срок. Узел повторно проверяет локальные лимиты, может отказать и освобождает ресурсы по завершении или истечении срока.
5. Производитель передаёт `result_id`, хеш, формат, происхождение и область доступа. Проверяющий читает неизменяемый артефакт, проверяет схему, критерии, тесты и ревью. Зависимая задача получает только разрешённую часть принятого результата. Запрос другому агенту проходит через Прораба с `parent_task_id`, журналом, ограничениями глубины, времени и числа поручений. Старый результат после переназначения не принимается.

Пример для двух ПК. Прораб выбирает модель первого ПК для анализа и второго для независимого ревью. В текущей сети обе модели получают разрешённые сообщения, Git и тесты остаются у инициатора. В целевой схеме вывод первого шага закреплён за версией исходников и хешем патча. При разрыве связи во время ревью сохраняется патч, повторяется только допустимая попытка проверки. Интеграция ждёт успешного ревью и тестов.

## Предложение. Зависимости кода

Оставить сборку зависимостей в `cmd/*`. Контроллеры режимов зависят от операций над запуском и задачей. Pipeline вызывает узкий интерфейс постановки задач, получает результат через сохранённые события. Task Engine не импортирует Pipeline. Scheduler работает со снимками и интерфейсом резерва. Resource Manager не знает о Прорабе. Доменные типы результата и расхода не импортируют HTTP, SQL, UI или SDK провайдера. Конкретные хранилища и транспорт реализуют интерфейсы вызывающего пакета.

В нынешнем графе `network` импортирует `orchestr` для правил, `gateway` для Прораба также зависит от `orchestr`, а `orchestr` зависит от `mesh` и `providers/openai`. Добавление прямого обратного импорта в `orchestr` создаст цикл. При первой реальной интеграции вынести нейтральные типы расхода и размещения на границу `core`, преобразование wire-форматов оставить в адаптерах. Новые пакеты `pipeline`, `tasks`, `events`, `storage`, `knowledge` вводить по мере появления проверяемых операций. Существующий `orchestr` остаётся адаптером выполнения во время миграции.

**Внешние зависимости** по [go.mod](go.mod), Go 1.25.0. Прямые модули — `chromedp` 0.24.6 для браузера, `purego` 0.11.3 для окна macOS, `lib/pq` 1.10.9 для PostgreSQL, `mcp-go` 0.48.0 для MCP, `pkg/sftp` 1.13.9 и `x/crypto` 0.31.0 для SSH, `x/sys` 0.28.0 для системных вызовов. SQLite среди прямых зависимостей нет. Вне Go используются серверы моделей, Git, браузер, ОС и по конфигурации внешние интеграции. Сетевая поставка использует готовый Linux-бинарник в образе `scratch`.

## Приложение. Прямые импорты основного модуля

Снимок `go list ./...` для Windows AMD64, CGO отключён. В таблице 46 пакетов, 137 прямых связей между ними. Слева импортирующий пакет, справа его зависимости без префикса `internal/`. Тестовые импорты, стандартная библиотека и внешние модули исключены. Для остальных платформ набор файлов меняется по build tags. Пустая строка зависимостей означает самостоятельный пакет внутри этого графа.

| Пакет | Прямые импорты |
|---|---|
| [build/network-dist/static-page](build/network-dist/static-page/) | — |
| [cmd/agentum](cmd/agentum/) | `agentlog`, `buildinfo`, `caps`, `chatgptauth`, `core`, `mcp`, `orchestr`, `permissions`, `providers`, `providers/resolver`, `selfdev`, `slottools`, `state`, `tools/builtin`, `workspace` |
| [cmd/agentum-gateway](cmd/agentum-gateway/) | `gateway`, `mesh` |
| [cmd/agentum-ui](cmd/agentum-ui/) | `agentlog`, `appwindow`, `buildinfo`, `caps`, `chatgptauth`, `core`, `folderpick`, `keystore`, `modelstat`, `network`, `notify`, `orchestr`, `permissions`, `policy`, `projects`, `providers`, `providers/resolver`, `qwenauth`, `roles`, `rollib`, `selfdev`, `slottools`, `state`, `tools/builtin`, `tools/web`, `uiserver`, `workspace` |
| [internal/agentlog](internal/agentlog/) | — |
| [internal/appwindow](internal/appwindow/) | — |
| [internal/buildinfo](internal/buildinfo/) | — |
| [internal/caps](internal/caps/) | `agentlog`, `core`, `tools/browser`, `tools/ospack`, `tools/reaper`, `tools/screen` |
| [internal/chatgptauth](internal/chatgptauth/) | — |
| [internal/core](internal/core/) | — |
| [internal/diff](internal/diff/) | — |
| [internal/folderpick](internal/folderpick/) | — |
| [internal/gateway](internal/gateway/) | `core`, `mesh`, `orchestr`, `policy`, `providers/openai` |
| [internal/keystore](internal/keystore/) | — |
| [internal/mcp](internal/mcp/) | `core` |
| [internal/mesh](internal/mesh/) | `core`, `providers/openai` |
| [internal/modelstat](internal/modelstat/) | `core` |
| [internal/network](internal/network/) | `core`, `mesh`, `orchestr`, `policy`, `providers`, `providers/openai`, `providers/resolver`, `providers/usage` |
| [internal/notify](internal/notify/) | — |
| [internal/orchestr](internal/orchestr/) | `agentlog`, `core`, `mesh`, `policy`, `providers/openai` |
| [internal/permissions](internal/permissions/) | — |
| [internal/policy](internal/policy/) | — |
| [internal/projects](internal/projects/) | — |
| [internal/providers](internal/providers/) | `chatgptauth`, `core`, `policy`, `providers/anthropic`, `providers/chatgpt`, `providers/openai`, `providers/resolver`, `providers/usage`, `qwenauth` |
| [internal/providers/anthropic](internal/providers/anthropic/) | `core`, `providers/openai` |
| [internal/providers/chatgpt](internal/providers/chatgpt/) | `chatgptauth`, `core`, `providers/openai` |
| [internal/providers/openai](internal/providers/openai/) | `core` |
| [internal/providers/resolver](internal/providers/resolver/) | `policy` |
| [internal/providers/usage](internal/providers/usage/) | `core`, `providers/openai` |
| [internal/qwenauth](internal/qwenauth/) | `chatgptauth` |
| [internal/repo](internal/repo/) | — |
| [internal/roles](internal/roles/) | `core` |
| [internal/rollib](internal/rollib/) | `roles` |
| [internal/selfdev](internal/selfdev/) | — |
| [internal/slottools](internal/slottools/) | `agentlog`, `core`, `orchestr`, `tools/builtin`, `workspace`, `workspace/ssh` |
| [internal/state](internal/state/) | `agentlog`, `core` |
| [internal/tools/browser](internal/tools/browser/) | `agentlog`, `core` |
| [internal/tools/builtin](internal/tools/builtin/) | `agentlog`, `core`, `diff`, `workspace` |
| [internal/tools/ospack](internal/tools/ospack/) | `agentlog`, `core` |
| [internal/tools/reaper](internal/tools/reaper/) | `agentlog`, `core`, `workspace/ssh` |
| [internal/tools/screen](internal/tools/screen/) | `agentlog`, `core` |
| [internal/tools/web](internal/tools/web/) | — |
| [internal/uiserver](internal/uiserver/) | `agentlog`, `buildinfo`, `chatgptauth`, `core`, `keystore`, `modelstat`, `network`, `notify`, `orchestr`, `permissions`, `projects`, `providers/anthropic`, `providers/chatgpt`, `providers/openai`, `providers/resolver`, `providers/usage`, `qwenauth`, `repo`, `roles`, `rollib`, `state`, `webui` |
| [internal/workspace](internal/workspace/) | — |
| [internal/workspace/ssh](internal/workspace/ssh/) | `workspace` |
| [webui](webui/) | — |
