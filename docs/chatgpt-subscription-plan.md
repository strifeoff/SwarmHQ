# План: облачный провайдер «ChatGPT-подписка» (вход через браузер, как в Cline)

> Статус: **только план и эскизы, в основной код ничего не внедрено.**
> Документ описывает, как добавить в Agentum провайдера, который авторизуется
> OAuth-входом в ChatGPT и расходует лимит подписки Plus/Pro, а не API-ключи.

## 0. Главное предупреждение (прочитать до начала)

1. **Это не официальный API.** У подписок ChatGPT нет публичного API. Вход,
   который делает Cline («OpenAI — ChatGPT Subscription»), — это
   переиспользование OAuth-потока официального **Codex CLI** OpenAI и
   **приватного** бэкенда `chatgpt.com/backend-api/...`.
2. **Нарушение ToS OpenAI.** Стороннее приложение с client_id Codex CLI —
   прямое нарушение условий; OpenAI банила аккаунты за подобное. Риск —
   блокировка вашей Plus-подписки.
3. **Хрупкость.** Эндпоинты и заголовки бэкенда недокументированы и меняются;
   поток придётся пересобирать при каждом изменении на стороне OpenAI
   (именно это в README, строка «Входа „залогиниться в ChatGPT Plus" нет и не
   будет» названо причиной не делать фичу — этот вывод придётся осознанно
   пересмотреть и обновить README).
4. Легитимная альтернатива, если риск нежелателен: API-ключ
   platform.openai.com или OpenRouter (уже реализованы).

## 1. Как это работает у Cline / Codex CLI (механика)

### 1.1. Авторизация (один раз, через браузер)

OAuth 2.0 **Authorization Code + PKCE** к Auth0-инстансу OpenAI:

| Шаг | Адрес |
|---|---|
| Авторизация | `https://auth.openai.com/oauth/authorize` |
| Обмен токенов | `https://auth.openai.com/oauth/token` |
| Редирект | `http://localhost:1455/auth/callback` (локальный HTTP-сервер) |
| client_id | **`app_EMoamEEZ73f0CkXaXp7hrann`** — сверено 2026-12-11 по исходникам `github.com/openai/codex`, коммит `007add6`: `codex-rs/login/src/auth/manager.rs:2022` (`pub const CLIENT_ID`), переопределяется env `CODEX_APP_SERVER_LOGIN_CLIENT_ID` |

Параметры authorize-запроса (сверено, `codex-rs/login/src/server.rs:690-704`):
`client_id`, `redirect_uri`, `response_type=code`, `code_challenge` (S256) /
`code_challenge_method`, `scope="openid profile email offline_access
api.connectors.read api.connectors.invoke"`, `state`, плюс дополнительные
параметры (`extra_parameters` — точный состав не разбирался). Пользователь
логинится в браузере; локальный сервер ловит `code` на
`http://127.0.0.1:1455/auth/callback` (`server.rs:81,234,447`); обмен на
токены — `POST https://auth.openai.com/oauth/token`
(`auth/manager.rs:261`; там же `/oauth/revoke` для выхода).

Результат (сверено с реальным `~/.codex/auth.json` на этой машине и
исходниками):

```json
{
  "auth_mode": "chatgpt",
  "OPENAI_API_KEY": null,
  "tokens": {
    "id_token": "<JWT: sub, email, 'https://api.openai.com/auth' (plan и пр.)>",
    "access_token": "<JWT, живёт недолго>",
    "refresh_token": "<долгоживущий>",
    "oauth_provenance": { "...issuer и пр." },
    "login_owner_id": "...",
    "account_id": "<для заголовка chatgpt-account-id>"
  },
  "last_refresh": "2026-12-11T09:00:00Z"
}
```

Важное уточнение к эскизу §2.1: `account_id` лежит в `auth.json` **прямо в
tokens** — парсить JWT ради него не нужно; из claims `id_token` берётся
только план/почта для отображения (проверено: claims содержат
`https://api.openai.com/auth`, `sub`, `email`, `exp` и др.).

### 1.2. Обновление токена (фоновое, на каждый запрос)

```
POST https://auth.openai.com/oauth/token
grant_type=refresh_token&refresh_token=...&client_id=...&scope=offline_access
```

Новый `access_token` (+ иногда новый refresh) сохраняется на диск.

### 1.3. Запросы к модели (приватный бэкенд подписки)

Не `api.openai.com/v1/chat/completions`, а:

```
POST https://chatgpt.com/backend-api/codex/responses
Authorization: Bearer <access_token>
chatgpt-account-id: <account_id из id_token>
Content-Type: application/json
Accept: text/event-stream
originator / User-Agent / session_id — заголовки, которые ставит Codex CLI
```

Тело — формат **Responses API** (не chat-completions):

```json
{
  "model": "gpt-5.1-codex",
  "store": false,
  "stream": true,
  "instructions": "<системный промпт>",
  "input": [
    {"type": "message", "role": "user",
     "content": [{"type": "input_text", "text": "..."}]},
    {"type": "function_call", "call_id": "...", "name": "...", "arguments": "..."},
    {"type": "function_call_output", "call_id": "...", "output": "..."}
  ],
  "tools": [{"type": "function", "name": "...", "description": "...",
             "parameters": {}, "strict": false}]
}
```

Стрим — SSE из событий Responses API, нам важны:

| Событие | Что означает |
|---|---|
| `response.output_text.delta` | фрагмент текста → `core.StreamEvent{Kind: EventText, Text: delta}` |
| `response.output_item.added` (type=function_call) | начало вызова инструмента (item_id, call_id) |
| `response.function_call_arguments.delta` | фрагмент аргументов → `EventToolCall{Arguments}` |
| `response.completed` | финал; содержит `response.usage` (input_tokens, output_tokens) → `onUsage` + `EventDone` |
| `response.failed` / `error` | ошибка стрима |

Список моделей для подписки бэкенд не отдаёт публичным `/models` — у Cline и
Codex CLI он статический (`gpt-5.1-codex`, `gpt-5.1-codex-mini`, `gpt-5.1` и
т.п.); в Agentum его логично держать в `settings.json` в `models[]` карточки.

## 2. Куда это ложится в архитектуру Agentum

Сейчас: `resolver.Settings.Providers()` → `providers.NewRegistry` строит для
каждого провайдера **только** `openai.Client` (chat-completions + Bearer),
оборачивает в `usage.New`, маршрутизирует по `имя/модель`. Ключ приходит из
`keySource` (`.agentum/secrets.json`) или env.

Нужны две новые ветки и минимальные правки существующих файлов:

### 2.1. Новый пакет `internal/chatgptauth` — токены и вход через браузер

Отвечает только за авторизацию, к wire-протоколу отношения не имеет.

```go
// Package chatgptauth хранит OAuth-токены подписки ChatGPT (поток Codex CLI)
// и обновляет access-токен по refresh-токену.

type Tokens struct {
    IDToken      string `json:"id_token"`
    AccessToken  string `json:"access_token"`
    RefreshToken string `json:"refresh_token"`
    AccountID    string // из claims id_token ("https://api.openai.com/profile".sub)
    Plan         string // "plus" | "pro" | ...
    ExpiresAt    time.Time
}

// Store — файл .agentum/chatgpt-auth.json (0600, каталог 0700), как keystore.
type Store struct { /* path, mu, tokens */ }

func Load(dir string) (*Store, error)
func (s *Store) Tokens() (Tokens, bool)                    // без обновления
func (s *Store) ValidToken(ctx context.Context) (Tokens, error) // обновит, если истёк

// Login открывает браузер и ждёт код на localhost:1455/auth/callback.
// ctx отменяет ожидание; openURL подставляется в тестах.
func Login(ctx context.Context, openURL func(string) error) (Tokens, error)

// Refresh меняет refresh_token по grant_type=refresh_token.
func Refresh(ctx context.Context, t Tokens) (Tokens, error)
```

Внутренности: PKCE — `crypto/rand` 32 байта → base64url verifier, SHA-256 →
challenge; `state` сверять; локальный сервер — `http.Server` на
`127.0.0.1:1455` с одним маршрутом и таймаутом 5 минут; браузер — `open`
(darwin) / `xdg-open` (linux) / `rundll32` (windows), как уже делается для
«открыть ссылку» в системных инструментах. Claims `id_token` читать без
проверки подписи — это извлечение account_id/plan для заголовков и UI, а не
доверие: токен всё равно отправляется на сервер.

### 2.2. Новый пакет `internal/providers/chatgpt` — клиент бэкенда

Реализует те же методы, что `openai.Client`, чтобы подключиться к Registry
без изменений в остальном коде:

```go
// Package chatgpt реализует клиента приватного бэкенда подписки ChatGPT
// (chatgpt.com/backend-api/codex/responses, формат Responses API).

type Config struct {
    Auth       *chatgptauth.Store // источник и обновлятор токенов
    Originator string              // заголовок originator, по умолчанию "codex_cli_rs"
}

type Client struct { /* auth, http, stream http.Client */ }

func New(cfg Config) (*Client, error)

// Те же сигнатуры, что у openai.Client, — Registry подхватит через
// интерфейс usageReporter:
func (c *Client) Models(ctx context.Context) ([]string, error) // статика или ошибка: список в settings.json
func (c *Client) ChatStream(ctx context.Context, model string,
    messages []core.Message, tools []core.ToolSpec,
    onEvent func(core.StreamEvent) error) error
func (c *Client) ChatStreamUsage(ctx context.Context, model string,
    messages []core.Message, tools []core.ToolSpec,
    onEvent func(core.StreamEvent) error, onUsage func(openai.Usage)) error
```

Ключевые преобразования:

1. **Сообщения → input.** `core.Message` (OpenAI wire: string-content либо
   массив parts с картинками) раскладывается в items Responses API:
   `role: "system"` → поле `instructions` (первый system) либо item
   `{"type":"message","role":"system",...}`; `assistant` с `ToolCalls` →
   item'ы `function_call` (+ `output_text` для text-части); tool-сообщения →
   `function_call_output` по `tool_call_id`. Картинки →
   `{"type":"input_image","image_url":"data:..."}` (multimodal-формат уже
   есть в `internal/core/message.go`).
2. **Инструменты.** `core.ToolSpec` → `{"type":"function","name","description","parameters"}`.
3. **SSE → core.StreamEvent.** Каркас берётся из
   `internal/providers/openai/stream.go` (`readEvents`: скользящий буфер,
   склейка multi-line data, лимит строки `maxStreamLine`), но вместо
   `choices[].delta` разбирается поле `type` события Responses API (таблица
   в §1.3). `EventDone` с `FinishReason: "stop"` — на `response.completed`;
   usage туда же: `Usage{PromptTokens: response.usage.input_tokens,
   CompletionTokens: response.usage.output_tokens}`.
4. **Заголовки.** Перед каждым запросом `auth.ValidToken(ctx)` →
   `Authorization: Bearer`, `chatgpt-account-id`, `originator`,
   `Accept: text/event-stream`. Отсутствие/просроченность токена — отдельный
   тип ошибки «нужен вход через браузер», чтобы UI показывал кнопку входа, а
   не голый 401.
5. **Политика данных.** Карточка в `settings.json` получает `"local": false`
   автоматически (эндпоинт публичный) — `deny_cloud` в саморазработке
   продолжит запрещать этого провайдера без правок `internal/policy`.

### 2.3. Правки существующего кода (малые, по файлам)

**`internal/providers/resolver/settings.go`** — одно поле:

```go
type ProviderConfig struct {
    // ...существующие поля...
    // Auth выбирает способ авторизации: "" (Bearer-ключ, как сейчас) или
    // "chatgpt" (OAuth-подписка, токен берёт internal/chatgptauth).
    Auth string `json:"auth,omitempty"`
}
```

Для `auth: "chatgpt"` можно разрешить пустой endpoint (значением по умолчанию
становится `https://chatgpt.com/backend-api`) — сейчас `ParseSettings`
требует endpoint от каждого провайдера; это единственная валидация, которую
нужно ослабить условно.

**`internal/providers/registry.go`** — в `NewRegistry` вместо безусловного
`openai.New(...)`:

```go
for _, cfg := range s.Providers() {
    var p core.Provider // openai.New как сейчас
    if cfg.Auth == "chatgpt" {
        cc, err := chatgpt.New(chatgpt.Config{Auth: r.chatgptAuth})
        if err != nil {
            return nil, fmt.Errorf("provider %q: %w", cfg.Name, err)
        }
        p = cc
    } else {
        client, err := openai.New(openai.Config{ /* как сейчас */ })
        if err != nil {
            return nil, fmt.Errorf("provider %q: %w", cfg.Name, err)
        }
        r.clients[cfg.Name] = client
        p = client
    }
    r.tracker.SetPricing(cfg.Name, cfg.Pricing.InputPer1M, cfg.Pricing.OutputPer1M)
    r.providers[cfg.Name] = usage.New(p, r.tracker, cfg.Name)
}
```

`Registry.clients map[string]*openai.Client` (используется только в
`Models()`) переводится на маленький интерфейс с методом `Models(ctx)`, либо
chatgpt-провайдер исключается из «списка моделей по умолчанию». `keySource`
(keystore) для chatgpt-провайдера не опрашивается. Всё остальное — `Resolve`,
fallback, политика, учёт токенов — работает без изменений, потому что клиент
реализует `usageReporter`.

**`internal/uiserver`** — новый файл `api_chatgpt.go` по образцу
`api_providers.go`, три хендлера:

- `POST /api/chatgpt/login` — запускает `chatgptauth.Login` в фоне (один
  за раз), статус отдаёт существующий events-канал;
- `GET /api/chatgpt/status` — `{logged_in, account, plan, expires_at}`;
- `POST /api/chatgpt/logout` — удаляет файл токенов.

**webui (шаблоны «Быстро»)** — кнопка «ChatGPT (подписка)»: создаёт карточку
`{"name":"chatgpt","auth":"chatgpt","local":false,"models":["gpt-5.1-codex",...]}`
без поля API-ключа; вместо него — строка состояния аккаунта и кнопки
«Войти через браузер» / «Выйти».

**README.md** — абзац «Входа нет и не будет» заменить на описание фичи +
дисклеймер про ToS и хрупкость (решение принимать осознанно, до кода).

## 3. Пошаговый план внедрения (когда решите делать)

1. ~~**Разведка (0.5 дня).**~~ **Выполнено 2026-12-11** по коммиту `007add6`
   `github.com/openai/codex`: клиент-идентификатор, scope, port/redirect,
   URL токенов и формат `auth.json` сверены (см. §1.1 и журнал внизу).
   Осталось на этот момент: точный состав `extra_parameters` authorize и
   финальный базовый URL бэкенда (`/responses` относительно базы
   ChatGPT-провайдера; в примерах — `https://chatgpt.com/backend-api/`).
2. ~~**`internal/chatgptauth` + тесты**~~ **Готово 2026-12-11**: PKCE, вход
   через браузер (порт 1455), refresh, хранение 0600, fallback на
   `~/.codex/auth.json`; тесты зелёные.
3. ~~**`internal/providers/chatgpt`**~~ **Готово 2026-12-11**: клиент
   `/responses` (Responses API), SSE-парсер событий, конвертеры сообщений и
   инструментов, usage из `response.completed`; тесты на httptest зелёные.
4. ~~**Интеграция**~~ **Готово 2026-12-11**: поле `auth` в resolver (пустой
   endpoint по умолчанию — бэкенд Codex), ветка в `NewRegistry` через
   `WithChatGPTAuth`, защита `Models()`; все существующие тесты зелёные.
5. ~~**UI**~~ **Готово 2026-12-11**: `/api/chatgpt/{status,login,logout}`,
   кнопка «＋ ChatGPT (подписка)» и блок входа в карточке; тесты хендлеров
   есть.
6. ~~**README**~~ **Готово 2026-12-11**: абзац «Входа нет и не будет» заменён
   на описание провайдера с дисклеймером про серую зону ToS.

Оценка: шаги 2–3 — основное тело работы (~60–70%); интеграция и UI — малые.

## 4. Открытые вопросы

- **Инструменты (tools).** Codex-бэкенд поддерживает function calling, но
  строгая схема аргументов (`strict`) и параллельные вызовы могут отличаться
  от chat-completions — проверить на шаге 3; при расхождениях ограничиться
  последовательными вызовами.
- **Reasoning-модели.** У Responses API есть `reasoning.effort`; в Agentum
  нет поля для этого — либо игнорировать, либо добавлять в карточку позже.
- **Стрим-обрывы.** Codex-бэкенд шлёт heartbeat-комментарии; каркас
  `readEvents` их уже пропускает — ок.
- **Сессии.** Бэкенд ждёт стабильный `session_id`/`x-codex-*` заголовки;
  решить: генерировать на каждый запуск Agentum или на каждый чат.
- **Лёгкая альтернатива шагам 1–2**: если установлен официальный Codex CLI и
  в нём есть вход, можно просто читать `~/.codex/auth.json` и обновлять токены
  из него — в разы меньше кода, но зависимость от Codex CLI и тот же ToS-риск.
  На этой машине Codex установлен и залогинен (`~/.codex/auth.json`,
  `auth_mode: "chatgpt"`) — этот вариант здесь доступен уже сейчас.

## 5. Журнал проверок

- **2026-12-11** — `sh scripts/check.sh` в Agentum: зелёное (build + vet +
  `go test ./...`, EXIT=0) — текущая реализация провайдеров исправна.
- **2026-12-11** — разведка по `github.com/openai/codex@007add6` (2026-12-11):
  - `CLIENT_ID = "app_EMoamEEZ73f0CkXaXp7hrann"` —
    `codex-rs/login/src/auth/manager.rs:2022` (старое значение
    `...GHd71UumQJj` устарело — хороший пример хрупкости);
  - authorize: `{issuer}/oauth/authorize`, issuer `https://auth.openai.com`,
    scope `openid profile email offline_access api.connectors.read
    api.connectors.invoke` — `codex-rs/login/src/server.rs:690-704`;
  - локальный сервер: порт `1455`, путь `/auth/callback` — `server.rs:81,234,447`;
  - токены: `POST https://auth.openai.com/oauth/token`, выход —
    `/oauth/revoke` — `auth/manager.rs:261-262`;
  - бэкенд: путь запроса `/responses` (`codex-rs/core/src/client.rs:2099`),
    база ChatGPT-провайдера по умолчанию `https://chatgpt.com/backend-api/`
    (`thread-manager-sample/src/main.rs:380`); заголовки: `originator`
    (`core/src/client.rs:82` → `codex_login::default_client::
    add_originator_header`), `chatgpt-account-id`, `OpenAI-Beta`
    (`client.rs:173`);
  - `~/.codex/auth.json` на этой машине: `auth_mode=chatgpt`,
    `tokens.account_id` присутствует — парсить JWT для account_id не нужно.