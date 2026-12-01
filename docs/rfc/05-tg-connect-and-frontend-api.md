# RFC 05: Подключение Telegram из UI и стыковка API с фронтендом (Команда 2)

- **Status:** Implemented (часть 2C; части 2A и 2B дополняются в этом же RFC)
- **Изменённые файлы (2C):** `internal/domain/{alert,chat,company}.go`, `internal/usecase/{interfaces,alert,alert_test,chat,chat_test,company,company_test}.go`, `internal/storage/postgres/{alert,alert_test,chat,chat_contact_test,chat_filter_postgres_test,company}.go`, `internal/handler/{alert,alert_test,chat_filter_test,handler,rbac_test}.go`, `api/openapi.yaml`
- **Date:** 2026-12-01
- **Owner:** Команда 2 — участник 2C (стыковка API с `PLAN.md` и `api/openapi.yaml`)
- **Источник требований:** `docs/wave2_group2_tg_api_frontend_sync.md` (промпт 2C), `docs/telecorp-spec.docx` (FR-19, FR-21, NFR-28), `docs/rfc/04-auth-rbac.md` (JWT/RBAC)

## 1. Фича

API чатов, алертов и настроек компании полностью выравнивается под ожидания готового фронтенда: список «без ответа» сходится с KPI дашборда по порогу компании, в карточках чатов отображается превью последнего сообщения и работают фильтры по периоду и проблемным диалогам, владельцы могут обновлять настройки компании и просматривать архив закрытых алертов, а весь актуальный контракт сервиса описан в `api/openapi.yaml`.

## 2. Бизнес-требования

- **Пользовательские сценарии:**
  1. Руководитель или менеджер открывает список чатов (`GET /chats`) и сразу видит превью последнего сообщения (`last_message_text`), может отфильтровать чаты по периоду (`?from=&to=`), по проблемным диалогам (`?problematic=true`) и по просроченным без ответа (`?unanswered=true` с учётом порога компании `no_reply_threshold`).
  2. Владелец обновляет название, часовой пояс или порог времени ответа компании через `PATCH /companies/:id`.
  3. Владелец или менеджер просматривает активные алерты (по умолчанию), архив закрытых алертов (`?resolved=true`) или все алерты (`?resolved=all`), дополнительно фильтруя по типу (`?type=no_reply|complaint|refusal|negative|urgent`).
  4. Фронтенд-разработчик и тестировщик используют `api/openapi.yaml` (OpenAPI 3.0.3) как единый актуальный контракт всех маршрутов сервера (включая аутентификацию, RBAC, наблюдаемость и ручки Волны 2).
- **Роли и права:**
  - `PATCH /companies/:id` — только `owner` своей компании (`RequireRole(domain.RoleOwner)` + сверка `id` с `companyID` из `requestAuth(c)` при наличии JWT / `AUTH_REQUIRED=true`, иначе `403`).
  - `GET /chats` — `owner` видит всю компанию, `manager` видит только чаты своих назначенных аккаунтов (существующее правило RBAC из RFC 04 сохраняется для всех новых фильтров).
  - `GET /alerts` — `owner` видит алерты всей компании, `manager` видит только алерты по чатам своих назначенных аккаунтов (`domain.ManagerEmployee(ctx, companyID)` в SQL и usecase).
- **Разрешённые и запрещённые действия:**
  - Формат наносекунд (`int64`) для `Company.no_reply_threshold`, `DashboardStats.avg_response_time` и `AccountRating.avg_response_time` **не меняется**.
  - Сортировка `GET /chats/:id/messages` (`sent_at ASC, id ASC`) и наличие `total_messages` в `GET /chats/:id/analytics` **не меняются**.
  - Пути остаются в корне (без `/api/v1`), формат ошибок остаётся плоским `{"error": "текст"}`.
  - В `PATCH /companies/:id` запрещено передавать пустое имя, невалидную IANA-зону, `"Local"` (без учёта регистра) или отрицательный `no_reply_threshold < 0`; запрос с пустым патчем (ни одно поле не передано) отклоняется `400 Bad Request`.
  - Явное обновление контракта относительно RFC 02 / RFC 03: параметр `GET /chats?unanswered=true` теперь фильтрует чаты, просрочившие порог `companies.no_reply_threshold` (та же формула, что в `GetDashboard` и `FindExpiredNoReplyChats`), а не просто `awaiting_reply_since IS NOT NULL`.
- **Граничные случаи:**
  - Чат без сообщений: `last_message_text` пуст и опускается в JSON (`omitempty`).
  - `GET /chats?from=...&to=...`: поддерживаются даты `YYYY-MM-DD` (включительно по конец дня `to`, т.е. `< to + 1 day` в UTC); если `from > to` или формат невалиден — `400 Bad Request`.
  - `GET /chats?problematic=false` или пустое значение — фильтр не применяется; любое значение кроме `""`, `"true"`, `"false"` — `400 Bad Request`.
  - `GET /alerts?resolved=...`: отсутствие параметра или `false` → только активные (`resolved_at IS NULL`); `true` → только закрытые (`resolved_at IS NOT NULL`, сортировка `resolved_at DESC, id DESC`); `all` → все алерты (`created_at DESC, id DESC`); любое другое значение → `400 Bad Request`.
  - `GET /alerts?type=...`: допустимы `no_reply`, `complaint`, `refusal`, `negative`, `urgent`; любое другое значение → `400 Bad Request`.
  - Пустые списки всегда сериализуются как `[]`, никогда `null`.
  - Обратная совместимость: метод `AlertRepository.ListActiveByCompany` и `AlertUsecase.ListActiveByCompany` сохраняются; mock-ветка в `handler.go` и `demoAlertStore` в `alert.go` поддерживают новые параметры, чтобы не ломать существующие unit-тесты.
- **Non-goals:**
  - HTTP-подключение/отключение Telegram (часть 2A) и метрики в `GET /accounts/:id` / фиксы 2B (часть 2B) — реализуются отдельно, но их контракты из ТЗ документируются в `api/openapi.yaml` с пометкой статуса.
  - Изменения схемы БД, `go.mod`, `Dockerfile`, `docker-compose.yml`, `cmd/app/main.go`, `internal/config/`, `internal/telegram/`, `internal/ai/`.
- **Наблюдаемые критерии приёмки:**
  1. `GET /chats?unanswered=true` в PostgreSQL использует `JOIN companies` и формулу `c.awaiting_reply_since IS NOT NULL AND comp.no_reply_threshold >= 0 AND NOW() - c.awaiting_reply_since > (comp.no_reply_threshold / 1000000000.0) * INTERVAL '1 second'`.
  2. `GET /chats` возвращает `last_message_text` (через `LEFT JOIN LATERAL` без N+1) и поддерживает `?from=`, `?to=`, `?problematic=true|false`.
  3. `PATCH /companies/:id` (только `owner` своей компании) валидирует и частично обновляет `name`, `timezone`, `no_reply_threshold`, возвращая `200` и обновлённый `domain.Company`.
  4. `GET /alerts` поддерживает `?resolved=true|false|all` и `?type=no_reply|complaint|refusal|negative|urgent` с соблюдением RBAC-изоляции `owner`/`manager`, сохраняя `ListActiveByCompany`.
  5. `api/openapi.yaml` содержит валидную спецификацию OpenAPI 3.0.3 всех актуальных маршрутов сервера (включая `/auth/*`, `/me`, `/users/invite`, `/health`, `/metrics`, частичный ответ `result` у `POST /accounts/:id/sync`, новые фильтры и `PATCH /companies/:id`).

## 3. Технические требования

- **Идентификаторы и источники:** `companyID`, `role`, `employeeID` извлекаются через существующий `requestAuth(c)` (JWT всегда приоритетнее query/body параметров; при `AUTH_REQUIRED=false` без JWT работает `parseCompanyID(c)`).
- **Company scope:**
  - `ChatStorage.ListByFilter`: `a.company_id = $1`, плюс `JOIN companies comp ON comp.id = a.company_id` и `a.employee_id` для менеджера.
  - `CompanyStorage.Update`: обновление по `WHERE id = $...` после проверки `owner` и `companyID == id` на уровне handler/usecase.
  - `AlertStorage.ListByCompany`: `al.company_id = $1`, `JOIN chats c`, `JOIN accounts a ON a.id = c.account_id AND a.company_id = al.company_id`, и `($2::bigint IS NULL OR a.employee_id = $2)` через `domain.ManagerEmployee(ctx, companyID)`.
- **Затрагиваемые слои и Zone Impact Map (порядок выполнения):**
  1. `zone-domain-migrations` — `internal/domain/chat.go` (`Chat.LastMessageText`, `ChatFilter.From`, `ChatFilter.To`, `ChatFilter.ProblematicOnly`), `internal/domain/alert.go` (`AlertResolvedFilter`, `AlertFilter`), `internal/domain/company.go` (`CompanyPatch`). Новые миграции **не требуются**.
  2. `zone-usecase` — `internal/usecase/interfaces.go` (`CompanyRepository.Update`, `AlertRepository.ListByCompany`), `internal/usecase/chat.go` (валидация `From`/`To`), `internal/usecase/company.go` (`Update` с валидацией и `owner`/company проверкой), `internal/usecase/alert.go` (`ListByCompany` с валидацией `Resolved`/`Type` и fail-closed проверками) + unit-тесты.
  3. `zone-storage-postgres` — `internal/storage/postgres/chat.go` (`LATERAL JOIN` для `last_message_text`, `unanswered=true` с `companies.no_reply_threshold`, фильтры `From`/`To`/`ProblematicOnly`), `internal/storage/postgres/company.go` (`Update`), `internal/storage/postgres/alert.go` (`ListByCompany` с `ManagerEmployee`, `resolved` и `type`) + postgres тесты.
  4. `zone-handler-api` — `internal/handler/handler.go` (парсинг `from`/`to`/`problematic` в `parseChatFilter`, mock-режим `ListChats`, маршрут и хендлер `PATCH /companies/:id` с `RequireRole(domain.RoleOwner)`), `internal/handler/alert.go` (парсинг `resolved`/`type` в `ListAlerts`, поддержка в `demoAlertStore`), тесты `internal/handler/*_test.go` + контрактный файл `api/openapi.yaml`.
  - **Out of Scope (Do Not Touch):** `zone-integrations` (`internal/telegram/`, `internal/ai/`), `migrations/`, `cmd/`, `internal/config/`, `go.mod`, `go.sum`, `Dockerfile`, `docker-compose.yml`, `Caddyfile`.
- **Зависимости и интерфейсы:**
  - `CompanyRepository` дополняется `Update(ctx context.Context, id int64, patch domain.CompanyPatch) (*domain.Company, error)`.
  - `AlertRepository` дополняется `ListByCompany(ctx context.Context, companyID int64, filter domain.AlertFilter) ([]domain.Alert, error)` с сохранением `ListActiveByCompany`.
  - Все существующие моки `CompanyRepository` и `AlertRepository` в `*_test.go` (в `internal/usecase/` и `internal/handler/`) и `demoAlertStore` обновляются для удовлетворения расширенных интерфейсов.
- **Ошибки:** невалидные параметры/даты/enums/таймзоны/`from > to` → `domain.ErrValidation` (`400`); чужая компания или роль `manager` на `PATCH /companies/:id` → `domain.ErrForbidden` (`403`); отсутствующая компания → `domain.ErrNotFound` (`404`); `nil` обязательный репозиторий → внутренняя ошибка (`500`, fail-closed).
- **Транзакционность:** одиночные `SELECT` и атомарный `UPDATE ... RETURNING` в `CompanyStorage.Update`; многотабличные транзакции не требуются.
- **Идемпотентность:** `GET /chats`, `GET /alerts` и `PATCH /companies/:id` с теми же полями идемпотентны.
- **Фоновые задачи:** не требуются.
- **Таймауты и внешние отказы:** внешние API не вызываются; `ctx` прокидывается во все SQL-запросы.
- **Открытые вопросы:** нет.
- **Ожидаемые проверки:** `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `go build ./...`, проверка валидности YAML в `api/openapi.yaml`.

## 4. Контракты

### `GET /chats` (расширение)
- **Метод и путь:** `GET /chats`
- **Новые query-параметры** (поверх существующих `company_id`, `status`, `employee_id`, `account_id`, `priority`, `unanswered`, `q`, `sort`, `limit`, `offset`):
  - `from`: `YYYY-MM-DD` (опционально; фильтр `c.last_message_at >= from 00:00:00Z`).
  - `to`: `YYYY-MM-DD` (опционально; фильтр `c.last_message_at < (to + 1 day) 00:00:00Z`). При `from > to` → `400`.
  - `problematic`: `true | false` (опционально; при `true` — чаты с активным алертом `resolved_at IS NULL` ИЛИ со статусом `unhappy`/`lost`/`action_required` ИЛИ с `chat_summaries.risk = 'high'`). Иные непустые значения → `400`.
  - `unanswered=true`: теперь использует порог компании `companies.no_reply_threshold` (совпадает с KPI дашборда).
- **Response body:** `200 []domain.Chat` (никогда `null`), каждый элемент дополнительно содержит `last_message_text` (`string`, `omitempty` — текст последнего сообщения по `sent_at DESC, id DESC`).
- **Ошибки:** `400` (`ErrValidation`), `401`, `403`, `500`.

### `PATCH /companies/:id` (новый)
- **Метод и путь:** `PATCH /companies/:id` (защищён `RequireRole(domain.RoleOwner)`).
- **Path/query-параметры:** `id` (`int64 > 0`). При наличии JWT или `AUTH_REQUIRED=true` требуется `id == claims.CompanyID` (иначе `403`).
- **Request body:** `{ "name"?: string, "timezone"?: string, "no_reply_threshold"?: int64 }` (хотя бы одно поле обязательно; `name` не пустое после `TrimSpace`, `timezone` — валидная IANA-зона и не `"Local"`, `no_reply_threshold >= 0` в наносекундах).
- **Response body:** `200 domain.Company` (`id`, `name`, `timezone`, `no_reply_threshold`, `created_at`).
- **Ошибки:** `400` (`ErrValidation`), `401`, `403` (`ErrForbidden`), `404` (`ErrNotFound`), `500`.

### `GET /alerts` (расширение)
- **Метод и путь:** `GET /alerts`
- **Новые query-параметры:**
  - `resolved`: `false` (по умолчанию, только активные `resolved_at IS NULL`, сортировка `created_at DESC, id DESC`) | `true` (только закрытые `resolved_at IS NOT NULL`, сортировка `resolved_at DESC, id DESC`) | `all` (все алерты компании, сортировка `created_at DESC, id DESC`). Любое иное непустое значение → `400`.
  - `type`: `no_reply | complaint | refusal | negative | urgent` (опционально). Любое иное непустое значение → `400`.
- **Response body:** `200 []domain.Alert` (никогда `null`). Для `manager` — только алерты по чатам его аккаунтов.
- **Ошибки:** `400` (`ErrValidation`), `401`, `403`, `500`.

### `api/openapi.yaml` (новый)
- OpenAPI `3.0.3` документ, описывающий все актуальные маршруты Go-сервера (`/health`, `/metrics`, `/auth/*`, `/me`, `/users*`, `/companies*`, `/employees*`, `/accounts*` включая частичный ответ `result` у `/accounts/:id/sync`, `/chats*`, `/contacts*`, `/analytics/*`, `/alerts*`, а также планируемые ручки 2A `/accounts/:id/connect|confirm|disconnect` с явной пометкой в описании).

## 5. Схема БД

- **Используемые существующие таблицы:**
  - `companies (id, name, timezone, no_reply_threshold, created_at)` — `UPDATE` и `JOIN` по `id`.
  - `accounts (id, company_id, employee_id, ...)` — `JOIN` для tenant/RBAC-изоляции.
  - `chats (id, account_id, contact_id, status, status_source, priority, last_message_at, awaiting_reply_since, unread_count)` — `SELECT` и фильтрация.
  - `messages (id, chat_id, text, sent_at, ...)` — `LEFT JOIN LATERAL (... ORDER BY m.sent_at DESC, m.id DESC LIMIT 1)` (использует существующий индекс по `(chat_id, sent_at DESC, id DESC)` / `idx_messages_chat_sent_at`).
  - `alerts (id, company_id, chat_id, type, created_at, resolved_at)` — `SELECT` с фильтрами по `resolved_at` и `type` и `EXISTS` в `problematic=true`.
  - `chat_summaries (chat_id, risk, ...)` — `EXISTS` в `problematic=true`.
- **Новые таблицы и миграции:** новая миграция не требуется (текущий baseline `migrations/000011_auth_and_access_logs.{up,down}.sql`).
- **Столбцы / Ключи / Ограничения / Индексы:** без изменений.
- **Company scope и связи:** поддерживается через `accounts.company_id`, `alerts.company_id` и `companies.id`.
- **Up/down-стратегия:** неприменимо.
- **Существующие данные:** не затрагиваются.
