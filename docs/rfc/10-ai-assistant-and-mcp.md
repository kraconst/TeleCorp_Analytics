# RFC 10: Встроенный AI-ассистент поиска чатов и MCP/Skills-интерфейс для внешних LLM

- **Status:** Draft
- **Date:** 2026-12-06
- **Owner:** TeleCorp Analytics

## 1. Фича

В интерфейсе появляется отдельный чат с AI-ассистентом, который по вопросу руководителя или менеджера на естественном языке ищет нужные диалоги, объясняет найденное и показывает карточки чатов с кнопкой быстрого перехода в переписку. Параллельно проект предоставляет стандартный MCP-сервер и пакет готовых скиллов, чтобы внешние AI-клиенты (Claude, Cursor, Antigravity) могли безопасно запрашивать данные компании и чаты напрямую.

## 2. Бизнес-требования

- **Пользовательские сценарии:**
  - **Веб-ассистент:** пользователь открывает вкладку/панель «AI-помощник», спрашивает: *«Покажи диалоги за последний месяц, где обсуждали скидку или клиент остался недоволен»*. Ассистент вызывает внутренние инструменты поиска/аналитики, отвечает текстом и прикрепляет кликабельные карточки чатов с кнопкой **«Перейти в чат»** (`/chats?view=split&chat_id=<id>`).
  - **MCP / внешние нейронки:** владелец компании выпускает read-only API-токен (или использует JWT), подключает MCP-сервер TeleCorp и/или готовые `.md`-скиллы к своему AI-агенту и получает ответы по чатам, алертам и статистике в своей IDE/ассистенте.
- **Роли и права:**
  - Доступ ассистента и MCP строго наследует права вызвавшего пользователя (`owner` видит всю компанию `company_id`, `manager` видит только чаты и алерты своего `employee_id`, а инструменты уровня компании вроде `/analytics/dashboard` менеджеру недоступны).
  - Создание и отзыв MCP/API-токенов доступны только `owner` (или каждому пользователю для собственного scoped-токена, наследующего его роль и `employee_id`).
- **Разрешённые и запрещённые действия:**
  - В первой версии ассистент и MCP работают строго в режиме **read-only** (поиск чатов, чтение саммари, сообщений, тегов, алертов, аналитики) и **не могут** менять статусы, удалять сущности или отправлять сообщения в Telegram.
  - Внешний API-токен хранится в БД только в виде криптографического хеша (`SHA-256`) и показывается пользователю ровно один раз при создании.
  - Все тексты сообщений, передаваемые в LLM-ассистента, проходят через ту же защиту от prompt injection и маскирование телефонов, что и RFC 02.
- **Граничные случаи:**
  - Если `AI_API_KEY` не задан → веб-ассистент возвращает `503 Service Unavailable` с понятным сообщением в UI, при этом MCP-сервер (который отдаёт данные внешней LLM клиента) продолжает работать без серверного AI-ключа.
  - Запрос слишком длинный или история диалога с ассистентом превышает лимит → усечение контекста с явным предупреждением или `400`.
  - Ограничение числа tool-call итераций на один вопрос (например, максимум 5 шагов) и общий таймаут запроса, чтобы LLM не ушла в бесконечный цикл.
- **Non-goals:**
  - Отправка сообщений клиентам в Telegram от лица AI-ассистента.
  - Мультиагентное выполнение административных действий (создание сотрудников, подключение Telegram-аккаунтов) через чат или MCP.
- **Наблюдаемые критерии приёмки:**
  1. Пользователь задаёт вопрос в чате ассистента и получает ответ со списком релевантных чатов (`chat_id`, имя контакта, фрагмент/причина), где кнопка перехода открывает `/chats?view=split&chat_id=<id>`.
  2. Подключение менеджера (через JWT или scoped-токен) не позволяет ассистенту или MCP прочитать чаты другого менеджера или дашборд компании.
  3. Внешний MCP-клиент успешно перечисляет tools (`search_chats`, `search_messages`, `get_chat_details`, `list_alerts`, `get_dashboard_stats`) и получает валидные JSON-ответы.
  4. В репозитории лежат готовые инструкции/скилл для подключения внешних нейронок к MCP.

## 3. Технические требования

- **Идентификаторы и источники:**
  - Веб-ассистент использует существующий JWT из `Authorization: Bearer` (или `companyID` в dev-режиме).
  - MCP-транспорт (Streamable HTTP `/mcp` и/или локальный stdio-процесс `cmd/mcp`) аутентифицируется по JWT или API-токену из `api_tokens`, формируя `domain.AuthClaims{UserID, CompanyID, Role, EmployeeID}` в `context.Context`.
- **Company scope:** все tool-вызовы ассистента и MCP идут не в SQL напрямую, а через существующие `ChatUsecase`, `MessageUsecase`, `AlertUsecase`, `AccountDailyStatsUsecase` и `SearchUsecase` (RFC 09), которые уже обеспечивают `company_id` и `domain.ManagerEmployee` изоляцию.
- **Затрагиваемые слои (Zone Impact Map):**
  - **In-Scope Zones (порядок выполнения):**
    1. `zone-domain-migrations`: миграция `000015_assistant_and_mcp_tokens.{up,down}.sql` (таблицы `assistant_sessions`, `assistant_messages`, `api_tokens`), модели `internal/domain/assistant.go`.
    2. `zone-storage-postgres`: `internal/storage/postgres/assistant.go` и `api_token.go` (CRUD токенов по `token_hash`, сохранение истории чата ассистента).
    3. `zone-integrations`: расширение `internal/ai/` поддержкой OpenAI `tools` (function calling) для ассистента + отдельный пакет `internal/mcp/` с регистрацией read-only инструментов.
    4. `zone-usecase`: `internal/usecase/assistant.go` (tool-loop с лимитом шагов, маппинг найденных `chat_id` в ссылки/карточки), `internal/usecase/api_token.go`.
    5. `zone-handler-api`: `internal/handler/assistant.go` (`POST /assistant/sessions`, `POST /assistant/sessions/:id/messages`, `GET /assistant/sessions/:id`), `internal/handler/api_token.go` (`GET/POST/DELETE /tokens`), endpoint `/mcp` (или отдельный `cmd/mcp`), обновление `api/openapi.yaml`.
    6. Frontend + Skills: новая страница/виджет чата ассистента в `frontend/src/features/assistant/` и готовый skill-файл (например, `docs/skills/telecorp-mcp/SKILL.md`).
  - **Out of Scope / Integration Blockers:**
    - Подключение новых сервисов, роута `/mcp` или отдельного бинарника `cmd/mcp` затрагивает `cmd/app/main.go` (и при добавлении официального MCP Go SDK — `go.mod`, что требует разрешения по `AGENTS.md` #7).
    - Конфиги MCP/токенов в `internal/config/`.
- **Ошибки:** пустой вопрос → `400`, истёкший/отозванный API-токен → `401`, вызов owner-only инструмента менеджером → ошибка инструмента без падения сессии или `403`, сбой LLM → `502`/`503`.
- **Транзакционность и идемпотентность:** запись сообщений ассистента и проверка токена выполняются с явной привязкой к `(company_id, user_id)`; отзыв токена идемпотентен.
- **Фоновые задачи:** не требуются (синхронный request/response или SSE-стрим в рамках HTTP-таймаута).
- **Таймауты и внешние отказы:** отдельный таймаут `ASSISTANT_TIMEOUT` (например, 60s) с пробросом `WriteTimeout` в `http.Server`.
- **Принятый выбор транспорта MCP (по совместимости с ChatGPT/Codex, Claude/Claude Code, Gemini/Antigravity):** основным и обязательным транспортом выбирается **Streamable HTTP (`/mcp`) внутри `cmd/app`** с аутентификацией через `Authorization: Bearer <api_token_or_jwt>`. Причина: ChatGPT (веб-коннекторы) работает только с удалённым HTTP/SSE MCP, а Claude, Claude Code, Codex CLI, Cursor и Antigravity все поддерживают удалённый Streamable HTTP MCP напрямую (включая работу с Docker-контейнером без локальной сборки Go-бинарника). Опциональный stdio-мост `cmd/mcp` может быть добавлен позже при необходимости.
- **Открытые вопросы:**
  1. Нужно ли хранить историю переписок с AI-ассистентом в БД (`assistant_sessions`) или в первой версии достаточно stateless-запросов с историей на клиенте?
  2. Должны ли менеджеры иметь право выпускать себе персональные read-only MCP-токены, или выпуск любых токенов разрешён только владельцу?
- **Ожидаемые проверки:** тесты RBAC для каждого MCP-инструмента (`owner` vs `manager` vs чужая компания), unit-тесты tool-calling цикла в `usecase/assistant_test.go`, тесты хеширования и отзыва `api_tokens`, `go test -race ./...`, `npm run typecheck && npm run test -- --run`.

## 4. Контракты

### 4.1. `POST /assistant/query` (или `POST /assistant/sessions/:id/messages`)
- **Метод и путь:** `POST /assistant/query`
- **Request body:** `{ "question": string, "history"?: [{ "role": "user"|"assistant", "content": string }] }` (`question` обязателен, 1..2000 символов).
- **Response body:**
  - `{ "answer": string, "chats": [{ "id": int64, "contact_name": string, "status": string, "reason": string, "url": string }], "tools_used": string[] }` (`chats` и `tools_used` всегда `[]`, никогда `null`; `url` вида `/chats?view=split&chat_id=<id>`).
- **Success status:** `200 OK`.
- **Ошибки:** `400`, `401`, `502`, `503`.

### 4.2. `GET /tokens`, `POST /tokens`, `DELETE /tokens/:id` (API-токены для MCP)
- **Метод и путь:** `GET /tokens`, `POST /tokens`, `DELETE /tokens/:id`.
- **Request body (`POST /tokens`):** `{ "name": string, "expires_in_days"?: int }`.
- **Response body (`POST /tokens`):** `{ "id": int64, "name": string, "token": string, "role": string, "employee_id": int64|null, "expires_at": string|null, "created_at": string }` (`token` возвращается только при создании).
- **Response body (`GET /tokens`):** массив метаданных токенов без секрета (`[]`, никогда `null`).
- **Success status:** `200 OK` / `201 Created`.
- **Ошибки:** `400`, `401`, `403`, `404`.

### 4.3. MCP Tools (`MCP JSON-RPC 2.0`)
- Инструменты read-only:
  - `search_chats(query, status, tag, unanswered, problematic, from, to, limit)`
  - `search_messages(query, mode, limit)` (использует RFC 09 или fallback на PostgreSQL)
  - `get_chat_details(chat_id, messages_limit)`
  - `list_alerts(resolved, type)`
  - `get_dashboard_stats(from, to)` (только для `owner`)
- **Совместимость:** существующие REST endpoints не меняются.

## 5. Схема БД

- **Используемые существующие таблицы:** `users`, `companies`, `employees`, `chats`, `messages`, `alerts`.
- **Новые таблицы и миграции:** `migrations/000015_assistant_and_mcp_tokens.{up,down}.sql`.
- **Столбцы:**
  - `api_tokens`: `id BIGSERIAL PRIMARY KEY`, `company_id BIGINT NOT NULL`, `user_id BIGINT NOT NULL`, `name VARCHAR(128) NOT NULL`, `token_hash VARCHAR(64) NOT NULL`, `last_used_at TIMESTAMPTZ`, `expires_at TIMESTAMPTZ`, `revoked_at TIMESTAMPTZ`, `created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`.
  - (Опционально при stateful-ассистенте) `assistant_sessions` (`id`, `company_id`, `user_id`, `title`, `created_at`) и `assistant_messages` (`id`, `session_id`, `role`, `content`, `referenced_chat_ids JSONB`, `created_at`).
- **Ключи и ограничения:** `company_id -> companies(id) ON DELETE CASCADE`, `user_id -> users(id) ON DELETE CASCADE`, `UNIQUE (token_hash)`.
- **Индексы:** `idx_api_tokens_company_user ON api_tokens (company_id, user_id)`, `idx_api_tokens_hash ON api_tokens (token_hash) WHERE revoked_at IS NULL`.
- **Company scope и связи:** `api_tokens` привязана к `users.id` и `companies.id`; при верификации токена проверяются `revoked_at IS NULL`, `expires_at` и актуальная роль/привязка `user_id` к компании.
- **Up/down-стратегия:** `up` создаёт таблицы и индексы; `down` удаляет `assistant_messages`, `assistant_sessions`, `api_tokens`.
- **Существующие данные:** не затрагиваются.
