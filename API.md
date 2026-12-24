# Интерфейсы Agentum

## Реализовано на этапе 1

Локальный [API знаний](internal/uiserver/api_foundation.go) доступен при `GET /api/info → foundation=true`. Используется обычная защита локальной сессии. Новые маршруты не опубликованы на VPS. Текущий протокол поддерживает один процесс `knowledge.propose.v1`.

| Метод и путь | Контракт |
|---|---|
| `GET /api/v1/runs` | `project_id`, список локальных моделей `models`, допустимые имена `sources`, незавершённые `runs` и согласованный со снимком `cursor` |
| `POST /api/v1/runs` | `{"source":"go.mod","quote":"module agentum","model":"Strata/model-id"}` либо вместо model передать `"manual":{"section":"components","fact":"Имя модуля — agentum","evidence":"module agentum"}`. Возвращает 202 и запуск. ID модели берётся из списка |
| `GET /api/v1/runs/{id}` | Состояние, версия, номер попытки, вход, хеш источника, предложение и хеш решения при его наличии |
| `POST /api/v1/runs/{id}/decision` | `{"decision":"approve","input_digest":"…"}` или `reject`. Передать значение `digest` из черновика. Возвращает сохранённое решение и для принятого факта `board_revision` |
| `POST /api/v1/runs/{id}/cancel` и `/retry` | Пустое тело или `{}`. Отмена незавершённой работы или новая попытка после ошибки |
| `GET /api/v1/board?after=0` и `GET /api/v1/events?after=0` | До 100 записей JSON по возрастанию. Для продолжения подставить последнюю `revision` для доски или `sequence` для событий |
| `GET /api/v1/events/stream?project=…&after=0` | SSE `change` с ID события. Указать `project_id`. Заголовок `Last-Event-ID` имеет приоритет над `after`. Закрытие потока не отменяет запуск |

POST требует `X-Agentum-Project` из снимка и `Idempotency-Key` из 8–100 букв ASCII, цифр, точек, дефисов и подчёркиваний. Для изменения существующего запуска указать `If-Match` с ревизией. Повтор идентичной команды возвращает исходную квитанцию, текущее состояние читается отдельным GET. Ошибка содержит `error.code` и `error.message`. Коды — 403 для запрета, 404 для неизвестного запуска, 409 для конфликта, занятости или смены источника, 422 для ошибки ввода, 503 для недоступной базы.

## Снимок до изменений

Инвентаризация от 16.12.2026. Существуют два разных HTTP-сервера. Совпадающие имена вроде `/api/usage` имеют разный смысл и авторизацию. Новые контракты v1 ниже пока не обслуживаются.

## Локальный сервер приложения

[Server.Handler](internal/uiserver/server.go) и [guard](internal/uiserver/security.go) проверяют loopback Host, Origin, Sec-Fetch-Site и токен сессии для `/api/`. Токен передаётся через `X-Agentum-Token` или `token` в query для потока. Нельзя публиковать URL с токеном. Используются JSON, HTTP-код и `{"error":"текст"}`. Текущие пути локального API без версии.

| Операция | Вход и ответ | Ограничения |
|---|---|---|
| `POST /api/chat` | `{slot?,prompt,attachments?}` → SSE `warn, ready, delta, tool, done, error` | Слот по умолчанию главный, 400 при ошибке вопроса, 409 при занятости. После начала SSE проверять финальное событие. Вложения относятся к незавершённым изменениям |
| `POST /api/spawn` | `{role,prompt}` → 202 `{id,role,state}` | Фоновая работа внутри текущего процесса. 400 при неверном вводе, 409 при отказе очереди |
| `POST /api/cancel` | `{id}` → `{cancelled}` | Пустое значение и `all` вызывают `CancelAll`, неизвестный ID даёт 404 |
| `POST /api/confirm` | `{id,approved}` → `{id,state}` | Ответ на вопрос об исполнении команды. 404 для закрытого вопроса, 409 при отключённом механизме |
| `GET /api/events` | SSE `ready` и `journal`, ping каждые 25 с | До 100 последних записей при подключении. Гарантии непрерывного воспроизведения нет |
| `GET, POST /api/network` | `network.State` для чтения, `network.Config` для записи → `{ok}` | При подключённом Manager. `POST /api/network/test` проверяет настройки, `GET /api/network/discover` возвращает модели и замечания |
| `GET, POST /api/repo` | Состояние рабочей копии или `repo.Request` → статус, diff либо итог операции | [handleRepo](internal/uiserver/api_repo.go) сериализует вызовы, проверяет версию для изменений с оговоркой для clone, учитывает занятость ролей |

`/api/chat` принимает JSON до 24 МиБ. [prepareAttachments](internal/uiserver/attachments.go) проверяет до трёх файлов, до 8 МиБ на data URL, до 16 МиБ суммарно и до 64 КиБ декодированного текста одного файла. Общий предел других запросов 1 МиБ. `handleSaveDialogs` проверяет 8 МиБ уже после общего декодера. Ограничения разных трактов и ошибки передачи разобраны в [результатах проверки](DEVELOPMENT.md).

## Сетевой Gateway

[Gateway.Handler](internal/gateway/http.go) различает Bearer-ключи `client` и `node`. Идентификаторы и группа берутся из записи ключа. Для внешних подключений требуется HTTPS. Ошибки до начала передачи обычно имеют форму `{"error":{"message":"текст"}}`. Недействительный ключ или назначение — 401, лимит запросов — 429. Объём входящего JSON до 8 МиБ. Сетевой контракт [mesh](internal/mesh/protocol.go) использует свои типы, пути `/api/node/*` пока без версии.

| Операция | Кто | Назначение, формат и ошибки |
|---|---|---|
| `GET /health` | Все | 200 `{ok:true}` показывает доступность обработчика. Работоспособность конкретного Worker проверяется отдельно |
| `GET /v1/models` | client | Список активных `node/provider/model` своей группы и при выполнении условий `orchestrator` |
| `POST /v1/chat/completions` | client | `mesh.Request` с messages, model, tools и stream → JSON либо SSE `data` с `[DONE]` при успехе. 400 при неверном теле, 503 до начала потока при сбое, затем возможен объект ошибки в потоке |
| `GET /api/nodes` | client | Каталог `[]mesh.Node` группы с моделями, занятостью и ограничениями |
| `GET /api/usage` | client | Статистика текущего субъекта `Stats`, 500 при ошибке чтения |
| `GET /api/node/check` | node | Проверка ключа, 204 |
| `POST /api/node/heartbeat` | node | `Hello{session,node,running} → Ack{id,cancel}`. Регистрация и обновление, 409 при конфликте |
| `POST /api/node/leave` | node | Снятие регистрации текущей сессии, 204 |
| `GET /api/node/next` | node | Длинный опрос, 200 `Work{id,request}`, 204 без задания, 409 при недействительной сессии. Повторная проверка отзыва ключа перед выдачей |
| `POST /api/node/result/{id}` | node | `Packet{seq,events,usage,done,error}`. 204 для принятого или старого номера, 409 при пропуске, 410 для утратившего силу задания, 413 при превышении суммарного ответа |

Для `leave, next, result` нужен `X-Node-Session`. Узел отправляет исходящие запросы. `mesh.Poll` равен 18 с, `Lease` 24 с, `Lifetime` 10 минут, `MaxReply` 16 МиБ. Каталог знает контекст, функции и vision, доступность, скорость и цену при наличии. `orchestrator` требует настроенного Прораба и последнего пользовательского сообщения без внешних Tools. Для изображений следует выбирать прямую модель. Поддерживаемые встроенные изображения в mesh — PNG, JPEG и WebP.

## Предложение. Управление через /api/v1

Сначала использовать локальную сессию и авторизованного владельца проекта. Удалённое управление требует отдельного решения по [ADR 0001](docs/adr/0001-coordination.md). В каждой операции проверять субъект, разрешение в таблице и принадлежность объекта проекту. Обычный сетевой ключ модели не даёт прав управления.

Все пути таблицы относительны `/api/v1`. Для списков использовать `project_id` там, где он нужен, фильтры, `cursor, limit` и ответ `{items,next_cursor}`. ID проекта в теле проверять по доступам из сессии. При изменениях обязательны `Idempotency-Key` и версия существующего объекта через `If-Match`. Создание возвращает 201, принятие длительной команды — 202 с ID, ревизией и состоянием, чтение — 200. Расширять маршруты по мере появления реальных операций.

| Группа и операция | Вход → выход | Право | Частный отказ |
|---|---|---|---|
| Modes `POST /runs` | project_id, mode, config_revision, input_ref → run_id, state | run.create | 422 несовместимый режим |
| Agents `POST /agents` | project_id, role_rev, instructions_ref, limits → agent_id, revision | agent.manage | 422 отсутствует роль |
| Models `GET /models` | фильтры функций и доступности → размещения, свойства, источники | model.read | 400 неверный фильтр |
| Workers `GET /workers` | группа и статус → разрешённые узлы с возрастом данных | worker.read | 403 нет доступа к группе |
| Resources `GET /workers/{id}/resources` | ID → показатели, лимиты, резервы, время наблюдения | resource.read | 404 узел вне области |
| Projects `GET /projects/{id}/board` | revision → версия знаний, факты, доказательства | project.read | 404 ревизия недоступна |
| Tasks `POST /tasks/{id}/cancel` | reason → task_id, state, revision | task.cancel | 409 задача уже завершена |
| Pipelines `GET /pipelines/{id}` | ID запуска процесса → этапы, ссылки на результаты, блокировки | pipeline.read | 404 запуск вне области |
| Operators `POST /operators/{id}/pause` | reason → operator_id, state, checkpoint_ref | operator.control | 409 недопустимый переход |
| Permissions `POST /permissions/evaluate` | объект, действие, параметры → allow, deny или approval_required, причины | permission.inspect | 403 проверка чужого субъекта |
| Events `GET /events` | run_id, Last-Event-ID → SSE с ID и версией события | event.read | 410 курсор устарел, перечитать снимок |
| Memory `GET /memory` | scope, query, cursor → разрешённые факты и происхождение | memory.read | 403 область закрыта |
| Monitoring `GET /monitoring` | окно времени и агрегат → счётчики, единицы, точность | monitoring.read | 422 слишком большой интервал |
| Approvals `POST /approvals/{id}/decision` | decision, input_digest, reason → decision_id, revision, state | approval.decide | 409 решение устарело или уже принято |

Для всех операций единая ошибка, например `{"error":{"code":"revision_conflict","message":"Версия изменилась","retryable":false,"request_id":"r7"}}`. Общие коды — 400 неверный JSON, 401 нет сессии, 403 запрещено, 404 нет видимого объекта, 409 конфликт состояния или ключа, 412 несовпадение If-Match, 413 размер, 422 нарушение контракта, 429 перегрузка, 503 временная недоступность. Проверка разрешения сама по себе полномочий не выдаёт.

**Долговременные события.** Использовать `id, schema_version, scope_id, project_id, run_id, sequence, type, occurred_at, correlation_id, causation_id, payload_ref`. Примеры — `task.assigned`, `worker.disconnected`, `resource.limit_exceeded`, `approval.required` и `pipeline.stage_completed`. Поток упорядочен в пределах запуска. Сначала подписчик читает снимок с номером, затем воспроизводит более новые события. Подтверждение после обработки, повтор с тем же ID безопасен. Отсоединение наблюдателя не отменяет автономный запуск.

**Протокол Worker.** Для новых функций выделить `/api/worker/v1` с явным согласованием версии и возможностей. Регистрация сообщает тип исполнения и ограничения. Heartbeat несёт ID сессии, активные попытки, показатели и их возраст. Выдача содержит `attempt_id, epoch, expires_at, input_digest` и ограниченные ссылки на права и данные. Результат связывается с той же сессией и поколением, проверяется порядок и хеш. Устаревший результат отвергается. Конфликт основного номера версии запрещает новое исполнение. Старые узлы продолжают только генерацию через существующий mesh. Произвольные команды в `mesh.Request` не добавлять.

## Приложение. Регистрация локальных маршрутов в текущем коде

В [Server.Handler](internal/uiserver/server.go) найдено 51 объявление для `/api/`, включая условные. Статика отдельно. `/api/appearance` объявлен без метода, запись выполняет POST.

| Шаблон | Метод Server |
|---|---|
| `GET /api/info` | `handleInfo` |
| `GET /api/network` | `networkState` |
| `POST /api/network` | `networkSave` |
| `POST /api/network/test` | `networkSave` |
| `GET /api/network/discover` | `networkDiscover` |
| `GET /api/slots` | `handleSlots` |
| `POST /api/chat` | `handleChat` |
| `POST /api/spawn` | `handleSpawn` |
| `POST /api/cancel` | `handleCancel` |
| `POST /api/confirm` | `handleConfirm` |
| `GET /api/approve` | `handleApprove` |
| `POST /api/approve` | `handleApproveSet` |
| `POST /api/answer` | `handleAnswer` |
| `GET /api/usage` | `handleUsage` |
| `GET /api/events` | `handleEvents` |
| `GET /api/journal` | `handleJournal` |
| `GET /api/settings` | `handleGetSettings` |
| `POST /api/settings` | `handleSaveSettings` |
| `GET /api/permissions` | `handlePermissions` |
| `POST /api/permissions` | `handlePermissionsEdit` |
| `GET /api/notify` | `handleGetNotify` |
| `POST /api/notify` | `handleSaveNotify` |
| `POST /api/notify/test` | `handleNotifyTest` |
| `GET /api/roles` | `handleGetRoles` |
| `POST /api/roles` | `handleSaveRoles` |
| `GET /api/role-library` | `handleGetRoleLibrary` |
| `POST /api/role-library` | `handleSaveRoleLibrary` |
| `GET /api/dialogs` | `handleGetDialogs` |
| `POST /api/dialogs` | `handleSaveDialogs` |
| `GET /api/repo` | `handleRepo` |
| `POST /api/repo` | `handleRepo` |
| `GET /api/projects` | `handleGetProjects` |
| `POST /api/projects` | `handleAddProject` |
| `POST /api/projects/select` | `handleSelectProject` |
| `POST /api/pick-folder` | `handlePickFolder` |
| `GET /api/tools` | `handleTools` |
| `GET /api/providers` | `handleGetProviders` |
| `POST /api/providers` | `handleSaveProviders` |
| `GET /api/chatgpt/status` | `handleChatGPTStatus` |
| `POST /api/chatgpt/login` | `handleChatGPTLogin` |
| `POST /api/chatgpt/logout` | `handleChatGPTLogout` |
| `POST /api/chatgpt/models` | `handleChatGPTModels` |
| `GET /api/qwen/status` | `handleQwenStatus` |
| `POST /api/qwen/login` | `handleQwenLogin` |
| `POST /api/qwen/logout` | `handleQwenLogout` |
| `POST /api/qwen/models` | `handleQwenModels` |
| `/api/appearance` | `handleAppearance` |
| `POST /api/providers/models` | `handleProviderModels` |
| `POST /api/use` | `handleUse` |
| `POST /api/reasoning` | `handleReasoning` |
| `POST /api/contour` | `handleContour` |
