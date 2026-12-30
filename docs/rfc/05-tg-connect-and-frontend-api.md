# RFC 05: Подключение Telegram из UI и стыковка API с фронтендом (Команда 2)

- **Status:** Implemented (2A, 2B и 2C влиты в `main`; живой вход в Telegram проверяется человеком)
- **Date:** 2026-12-01
- **Owner:** Команда 2 — участники 2A (подключение/отключение Telegram), 2B (метрики карточки аккаунта и докрутка аналитики), 2C (стыковка API с `PLAN.md` и `api/openapi.yaml`)
- **Источник требований:** `docs/archive/wave2_group2_tg_api_frontend_sync.md`, `docs/telecorp-spec.docx` (FR-9, FR-12, FR-13, FR-19, FR-21, NFR-28), `docs/rfc/01-telegram-sync.md`, `docs/rfc/04-auth-rbac.md`
- **Изменённые файлы (2C):** `internal/domain/{alert,chat,company}.go`, `internal/usecase/{interfaces,alert,alert_test,chat,chat_test,company,company_test}.go`, `internal/storage/postgres/{alert,alert_test,chat,chat_contact_test,chat_filter_postgres_test,company}.go`, `internal/handler/{alert,alert_test,chat,chat_filter_test,company,handler,rbac_test}.go`, `api/openapi.yaml`
- **Изменённые файлы (2A):** `cmd/app/main.go` (integration blocker, согласован), `internal/domain/telegram_connect{,_test}.go`, `internal/storage/postgres/{account,telegram_enrollment,account_connect_test}.go`, `internal/usecase/{interfaces,account_connect,account_connect_test,account_locks,account_locks_test,sync,sync_test}.go`, `internal/telegram/{connect,connect_attempt,connect_driver,connect_login,connect_gotd,connect_test}.go`, `internal/handler/{account_connect,account_connect_test,handler}.go`
- **Изменённые файлы (2B):** `internal/domain/account_daily_stats.go`, `internal/storage/postgres/{alert,alert_test}.go`, `internal/usecase/{account,account_test,account_daily_stats,account_daily_stats_test}.go`, `internal/handler/{account,account_sync,account_sync_test,account_daily_stats_test}.go`
- В `frontend/src/features/accounts/` страница `AccountsPage.tsx` открывает `AccountConnectDialog.tsx`, `DisconnectDialog.tsx`, `AccountMetricsDialog.tsx`, `CreateAccountDialog.tsx` и `ReassignDialog.tsx`. Состояние первой загрузки отображает `FirstImportStep` из `frontend/src/features/onboarding/firstImport.tsx`.

## 1. Фича

Руководитель подключает рабочий Telegram-аккаунт сотрудника прямо из веб-кабинета (по QR-коду или по телефону с кодом и паролем 2FA) и может отключить его, не теряя накопленную переписку; карточка аккаунта показывает метрики активности за период. API чатов, алертов и настроек компании выровнено под готовый фронтенд, а итоговый контракт описан в OpenAPI.

## 2. Бизнес-требования

### Общие ограничения стыковки с фронтендом (все треки)

- Формат наносекунд (`int64`) для `Company.no_reply_threshold`, `DashboardStats.avg_response_time`, `AccountRating.avg_response_time` и любых новых `avg_response_time` **не меняется**.
- Сортировка `GET /chats/:id/messages` (`sent_at ASC, id ASC`) и поле `total_messages` в `GET /chats/:id/analytics` **не меняются**.
- Пути в корне (без `/api/v1`), ошибки — плоские `{"error": "текст"}`, пустые списки — `[]`, никогда `null`.
- Auth/JWT-middleware (Команда 1), `Dockerfile`/`docker-compose.yml`/CI/метрики (Команда 3) не меняются.

### 2A — подключение и отключение Telegram (FR-9, FR-13)

- **Пользовательские сценарии:**
  1. Владелец создаёт аккаунт (`POST /accounts`, статус `connecting`), открывает окно подключения и выбирает QR. Сервер показывает QR-код со ссылкой `tg://login?token=...`; сотрудник сканирует его в Telegram на телефоне; при включённом 2FA владелец вводит облачный пароль; аккаунт становится `active`, синхронизация начинает его обрабатывать.
  2. Владелец выбирает вход по телефону: сервер отправляет код на номер, сохранённый в аккаунте; владелец вводит код (и при необходимости пароль 2FA); аккаунт становится `active`.
  3. Окно подключения поллит статус примерно раз в 2 секунды и перерисовывает QR при его автоматическом перевыпуске Telegram'ом.
  4. Владелец отменяет незавершённое подключение.
  5. Владелец отключает аккаунт: сервер по возможности завершает сессию в Telegram, удаляет её у себя и переводит аккаунт в `disconnected`. Чаты, сообщения, контакты, алерты, саммари и статистика остаются доступными.
  6. Повторное подключение (reconnect) отключённого, заблокированного или ещё не подключённого аккаунта — тот же сценарий 1/2.
- **Роли и права:** все действия 2A (старт, статус, подтверждение, отмена, отключение) доступны только `owner` своей компании. Менеджер получает `403`. Аккаунт другой компании неотличим от отсутствующего (`404`). Статус тоже owner-only: ссылка QR — учётный артефакт входа.
- **Разрешённые и запрещённые действия:**
  - Код по телефону отправляется только на номер, сохранённый в аккаунте; номер из запроса не принимается.
  - Сохраняется только сессия Telegram-пользователя, совпадающего с аккаунтом (цифры телефона и `telegram_user_id`, если он уже известен). Чужая авторизация не сохраняется и по возможности сразу завершается в Telegram.
  - Начать подключение можно для статусов `connecting`, `disconnected`, `banned`. Для `active` — отказ: сначала нужно отключить.
  - Отключение никогда не удаляет историю и не сбрасывает привязку `telegram_user_id`: повторно подключить аккаунт можно только тем же Telegram-пользователем.
  - Код, пароль 2FA, ссылка QR и сессия не логируются и не хранятся в открытом виде; пароль не сохраняется вовсе.
- **Граничные случаи:**
  - Без настроек Telegram (`TELEGRAM_API_ID`, `TELEGRAM_API_HASH`, `TELEGRAM_SESSION_KEY`) сервер стартует; старт/статус/подтверждение/отмена отвечают `503`, отключение работает (без завершения сессии в Telegram).
  - Перезапуск сервера во время подключения: попытка теряется, статус возвращает `idle`, владелец начинает заново. Статус аккаунта в БД при этом не меняется.
  - Повторный старт тем же способом во время незавершённой попытки возвращает текущее состояние; другим способом — заменяет попытку.
  - Неверный код или пароль — можно повторить; после 5 неудач попытка завершается ошибкой. Истёкший код — попытка завершается ошибкой.
  - Отключение во время синхронизации этого аккаунта — `409`, нужно повторить позже. Отключение во время подключения отменяет подключение.
  - Повторное отключение уже отключённого аккаунта — успешно (идемпотентно).
- **Non-goals:** хранение попыток подключения в БД и работа нескольких реплик API; генерация PNG QR на сервере; смена номера телефона аккаунта; изменение CLI `import-telegram-session` и `cmd/telegram-dev`; автоматический запуск синхронизации сразу после подключения (её подхватывает существующий воркер или ручной `POST /accounts/:id/sync`).
- **Наблюдаемые критерии приёмки:**
  1. QR-подключение через HTTP переводит аккаунт в `active`, в `accounts.session` лежит шифротекст формата `AccountSessionStorage` (версия 1, AES-256-GCM, AAD `company_id`/`id`), `telegram_user_id` заполнен.
  2. Телефонное подключение с кодом и 2FA даёт тот же результат.
  3. Подключение Telegram-профиля с другим номером завершается `error`/`profile_mismatch`, БД не меняется.
  4. Отмена, таймаут (5 минут) и остановка сервера завершают горутины попытки без утечек (проверяется тестом с `-race`).
  5. Отключение обнуляет `session`, ставит `disconnected`, не удаляет ни одной строки в `chats`, `messages`, `contacts`, `alerts`, `chat_summaries`, `account_daily_stats`, и явно сообщает, удалось ли завершить сессию в Telegram.
  6. Менеджер получает `403`, чужая компания — `404`, отсутствие настроек Telegram — `503` на старте подключения.

### 2B — метрики в карточке аккаунта и докрутка аналитики (FR-12) — Implemented

- **Пользовательские сценарии:** владелец или менеджер (только для назначенных ему аккаунтов) открывает карточку аккаунта и видит за выбранный период (по умолчанию последние 30 дней) число активных чатов, входящих и исходящих сообщений, новых контактов и среднее время ответа.
- **Исправления по аудиту:**
  1. Обе даты включаются в период. Если `to` не задан, берётся сегодняшняя дата по UTC. Если `from` не задан, берётся дата за 29 дней до `to`. Явно заданная граница сохраняется.
  2. `AlertStorage.Create` никогда не пишет в БД `0001-01-01`: нулевое `CreatedAt` заменяется текущим временем UTC.
  3. `POST /accounts/:id/sync`, завершившийся по дедлайну сервера, отвечает `504` вместо `500`.
- **Роли и права:** правило доступа к `GET /accounts/:id` из RFC 04 сохраняется и распространяется на `metrics`: владелец — любой аккаунт своей компании, менеджер — только назначенные (`403` для чужого внутри компании, `404` для другой компании).
- **Граничные случаи:** нет статистики за период — нулевые метрики; хранилище статистики не подключено (мок-режим тестов) — блок `metrics` опускается; `from > to` — `400`.
- **Non-goals:** новые таблицы статистики; изменение пересчёта `account_daily_stats` синхронизацией.
- **Наблюдаемые критерии приёмки:**
  1. `GET /accounts/:id` возвращает прежние поля аккаунта и блок `metrics` за период.
  2. Существующие тесты и JSON-поля аккаунта не меняются.
  3. Независимые дефолты `from`/`to`, отсутствие `0001-01-01` в `alerts.created_at`, `504` при таймауте синка покрыты тестами.

### 2C — стыковка API с `PLAN.md` и OpenAPI (FR-19, FR-21, NFR-28) — Implemented

- **Пользовательские сценарии:**
  1. Руководитель или менеджер открывает список чатов (`GET /chats`) и сразу видит превью последнего сообщения (`last_message_text`), может отфильтровать чаты по периоду (`?from=&to=`), по проблемным диалогам (`?problematic=true`) и по просроченным без ответа (`?unanswered=true` с учётом порога компании `no_reply_threshold`).
  2. Владелец обновляет название, часовой пояс или порог времени ответа компании через `PATCH /companies/:id`.
  3. Владелец или менеджер просматривает активные алерты (по умолчанию), архив закрытых (`?resolved=true`) или все (`?resolved=all`), дополнительно фильтруя по типу (`?type=no_reply|complaint|refusal|negative|urgent`).
  4. Фронтенд-разработчик и тестировщик используют `api/openapi.yaml` (OpenAPI 3.0.3) как единый актуальный контракт всех маршрутов.
- **Роли и права:**
  - `PATCH /companies/:id` — только `owner` своей компании (`RequireRole(domain.RoleOwner)` + сверка `id` с `companyID` из `requestAuth(c)` при наличии JWT / `AUTH_REQUIRED=true`, иначе `403`).
  - `GET /chats` — `owner` видит всю компанию, `manager` — только чаты назначенных аккаунтов (правило RFC 04 действует для всех новых фильтров).
  - `GET /alerts` — `owner` видит алерты компании, `manager` — только по чатам назначенных аккаунтов (`domain.ManagerEmployee(ctx, companyID)` в SQL и usecase).
- **Разрешённые и запрещённые действия:**
  - В `PATCH /companies/:id` запрещены пустое имя, невалидная IANA-зона, `"Local"` (без учёта регистра), `no_reply_threshold < 0`; пустой патч отклоняется `400`.
  - Явное обновление контракта относительно RFC 02 / RFC 03: `GET /chats?unanswered=true` фильтрует чаты, просрочившие порог `companies.no_reply_threshold` (та же формула, что в `GetDashboard` и `FindExpiredNoReplyChats`), а не просто `awaiting_reply_since IS NOT NULL`.
- **Граничные случаи:**
  - Чат без сообщений: `last_message_text` пуст и опускается (`omitempty`).
  - `from`/`to` — даты `YYYY-MM-DD`, `to` включительно (`< to + 1 day` в UTC); `from > to` или неверный формат — `400`.
  - `problematic`: `""`/`false` — фильтр не применяется, `true` — применяется, иное — `400`.
  - `resolved`: нет параметра или `false` — активные; `true` — закрытые (`resolved_at DESC, id DESC`); `all` — все (`created_at DESC, id DESC`); иное — `400`. `type` вне перечня — `400`.
  - Обратная совместимость: `AlertRepository.ListActiveByCompany` и `AlertUsecase.ListActiveByCompany` сохранены; mock-ветка `internal/handler/alert.go` и `demoAlertStore` поддерживают новые параметры.
- **Non-goals:** части 2A и 2B; изменения схемы БД, `go.mod`, `Dockerfile`, `docker-compose.yml`, `cmd/app/main.go`, `internal/config/`, `internal/telegram/`, `internal/ai/`.
- **Наблюдаемые критерии приёмки:**
  1. `GET /chats?unanswered=true` использует `JOIN companies` и формулу `c.awaiting_reply_since IS NOT NULL AND comp.no_reply_threshold >= 0 AND NOW() - c.awaiting_reply_since > (comp.no_reply_threshold / 1000000000.0) * INTERVAL '1 second'`.
  2. `GET /chats` возвращает `last_message_text` (через `LEFT JOIN LATERAL` без N+1) и поддерживает `from`, `to`, `problematic`.
  3. `PATCH /companies/:id` (только `owner` своей компании) валидирует и частично обновляет `name`, `timezone`, `no_reply_threshold`, возвращая `200` и обновлённую компанию.
  4. `GET /alerts` поддерживает `resolved` и `type` с RBAC-изоляцией, `ListActiveByCompany` сохранён.
  5. `api/openapi.yaml` — валидный OpenAPI 3.0.3 по всем актуальным маршрутам (включая `/auth/*`, `/me`, `/users/invite`, `/health`, `/metrics`, частичный `result` у `POST /accounts/:id/sync`, новые фильтры, `PATCH /companies/:id`).

## 3. Технические требования

### 2A

- **Идентификаторы и источники:** `companyID` — из `h.requestCompany(c)` (JWT приоритетнее query/body; без JWT при `AUTH_REQUIRED=false` — Dev Session). `accountID` — path-параметр `:id` (`int64 > 0`, иначе `400`). Телефон, `telegram_user_id` и текущий статус — только из БД через `LoadTelegramEnrollment(ctx, companyID, accountID)`. Telegram user ID и телефон профиля — из `Self` той же авторизованной сессии. Ввод клиента (`mode`, `code`, `password`) не определяет, какой аккаунт или номер используется.
- **Company scope:**
  - handler: `ownerOnly` на всех пяти маршрутах;
  - usecase: `requireOwner(ctx, companyID)`, загрузка аккаунта по паре `(companyID, accountID)`, ключ реестра попыток и lock — `SyncAccountRef{CompanyID, AccountID}`;
  - storage: `LoadTelegramEnrollment`, `ActivateTelegramSession` и новый `Disconnect` фильтруют `WHERE company_id = $1 AND id = $2`; `Disconnect` дополнительно вызывает `requireOwnerScope(ctx, companyID)`;
  - integrations: `AccountSessionStorage` привязывает шифротекст к паре через AAD.
- **Машина состояний попытки (`ConnectManager` в `internal/telegram/connect.go`, состояние в `connect_attempt.go`, шаги входа в `connect_login.go`):**
  - Реестр попыток в памяти процесса под `sync.Mutex`, ключ `(companyID, accountID)`. В БД пишется только итог. Статус аккаунта в БД при старте не меняется. Ограничение: одна реплика API (как и claim синка).
  - Состояния: нетерминальные `waiting_qr`, `code_required`, `2fa_required`; терминальные `active`, `error`, `canceled`. При отсутствии попытки статус — `idle`. Терминальное состояние хранится 2 минуты, затем запись удаляется.
  - Режим `qr`: gotd-клиент с `session.StorageMemory`, резолвером из `createProxyDialer` (при заданном прокси), `qrlogin.OnLoginToken` и `client.QR().Auth`; `show` обновляет `qr_url = Token.URL()` и `expires_at = Token.Expires()` (gotd сам перевыпускает токен). `is2FARequired` → `2fa_required`, затем `Auth().Password` с паролем из канала.
  - Режим `phone`: `SendCode` на `account.Phone` → `code_required`; код из канала → `SignIn`; при требовании 2FA → `2fa_required` (или немедленное применение пароля, если он пришёл вместе с кодом).
  - Ошибки ввода `PHONE_CODE_INVALID`/`PASSWORD_HASH_INVALID` оставляют состояние и возвращаются вызывающему как ошибка валидации; счётчик неудач — не более 5 на попытку, затем `error`/`too_many_attempts`. `PHONE_CODE_EXPIRED` → `error`/`phone_code_expired`. `FLOOD_WAIT_N` → `error`/`flood_wait` с `retry_after = N`.
  - После авторизации в том же `client.Run`: `Self` → `matchesEnrollmentIdentity(account, self.ID, self.Phone)`. Несовпадение → best-effort `auth.logOut` (таймаут 10 с), `error`/`profile_mismatch`, сессия не сохраняется. Совпадение → данные из `StorageMemory` шифруются `AccountSessionStorage.seal`, финальная запись `ActivateTelegramSession` выполняется под общим lock аккаунта (см. «Транзакционность»); `ErrConflict` → `error`/`account_changed`; иначе → `active`.
  - Поле `error` — стабильный машинный код: `timeout`, `profile_mismatch`, `account_changed`, `phone_code_expired`, `too_many_attempts`, `flood_wait`, `telegram_unavailable`, `internal`. Сырые тексты gotd/Telegram наружу не отдаются (пишутся в лог без секретов).
  - Работа с gotd скрыта за внутренним интерфейсом шага логина пакета `telegram`, чтобы машина состояний тестировалась фейком без сети.
  - Глобальный предел одновременных нетерминальных попыток — 32; превышение → `domain.ErrUnavailable` (`503`).
- **Затрагиваемые слои и Zone Impact Map 2A (порядок выполнения):**
  1. `zone-domain-migrations` — новый `internal/domain/telegram_connect.go`: `ConnectMode` (`qr`, `phone`), `ConnectStateName` (`idle`, `waiting_qr`, `code_required`, `2fa_required`, `active`, `error`, `canceled`), `ConnectState{State, QRURL, ExpiresAt *time.Time, Error string, RetryAfter int}` с JSON `state`, `qr_url,omitempty`, `expires_at,omitempty`, `error,omitempty`, `retry_after,omitempty`. Миграции не нужны.
  2. `zone-storage-postgres` — `internal/storage/postgres/account.go`: `Disconnect(ctx, companyID, accountID) error`; тест в `internal/storage/postgres/account_telegram_test.go` (или новом `account_connect_test.go`).
  3. `zone-usecase` — `internal/usecase/interfaces.go` (`TelegramConnector`, `TelegramEnrollmentRepository`), новый `internal/usecase/account_locks.go` (`AccountLocks`), `internal/usecase/sync.go` (claim через `AccountLocks` при сохранении текущего поведения), новый `internal/usecase/account_connect.go` (`AccountConnectUsecase`) и тесты `account_connect_test.go`, `sync_test.go`.
  4. `zone-integrations` — `internal/telegram/connect.go` (`ConnectManager`, реализация `TelegramConnector`, `LogOut` по сохранённой сессии) с интерфейсами в `connect_driver.go`, реализацией в `connect_gotd.go` и тестами в `connect_test.go`.
  5. `zone-handler-api` — новый `internal/handler/account_connect.go` (хендлеры, `SetAccountConnect`), маршруты в `InitRoutes` (`internal/handler/handler.go`), тест `internal/handler/account_connect_test.go`.
  6. **Integration blocker (согласован этим RFC, выполняется отдельным шагом после зон с подтверждением человека):** `cmd/app/main.go` — при `cfg.Telegram.Configured()` создать `ConnectManager` на `appCtx`; создать один `usecase.AccountLocks` и передать его в `SyncUsecase` и `AccountConnectUsecase`; `h.SetAccountConnect(...)` (usecase создаётся всегда, чтобы disconnect работал без Telegram); зарегистрировать остановку менеджера в `workers`. `internal/config/` не меняется, новых env нет.
  - **Out of Scope (Do Not Touch):** `internal/ai/`, `migrations/`, `internal/config/`, `cmd/telegram-dev/`, `cmd/app/telegram_import.go`, auth/JWT-middleware (`internal/handler/middleware.go`, `internal/handler/auth.go`), наблюдаемость Команды 3, файлы 2B/2C, `go.mod`, `go.sum`, `Dockerfile`, `docker-compose.yml`, `Caddyfile`.
- **Зависимости и интерфейсы:** направление `handler → usecase → (storage, telegram)`; `telegram` зависит от `usecase`/`domain` (как сейчас), но не от `handler`.
  ```go
  // internal/usecase/interfaces.go
  type TelegramConnector interface {
      Start(ctx context.Context, account domain.Account, mode domain.ConnectMode) (domain.ConnectState, error)
      Status(companyID, accountID int64) (domain.ConnectState, bool)
      Confirm(ctx context.Context, companyID, accountID int64, code, password string) (domain.ConnectState, error)
      Cancel(companyID, accountID int64) domain.ConnectState // ждёт завершения горутины попытки
      LogOut(ctx context.Context, companyID, accountID int64) error
  }
  type TelegramEnrollmentRepository interface {
      LoadTelegramEnrollment(ctx context.Context, companyID, accountID int64) (domain.Account, error)
      ActivateTelegramSession(ctx context.Context, account domain.Account, userID int64, ciphertext []byte) error
      Disconnect(ctx context.Context, companyID, accountID int64) error
  }
  ```
  `ConnectManager` получает `TelegramAccountStateRepository` + `TelegramEnrollmentRepository`, `config.TelegramConfig`, `*usecase.AccountLocks` и корневой контекст. `AccountConnectUsecase` получает `TelegramEnrollmentRepository`, `TelegramConnector` (может быть `nil` → `ErrTelegramUnavailable`) и `*AccountLocks`. `AccountLocks` — `TryLock(SyncAccountRef) bool` / `Unlock(SyncAccountRef)`; `SyncUsecase` при `nil` создаёт собственный экземпляр.
- **Ошибки:**
  - неверный `id`, `mode`, отсутствие `code`/`password` для текущего состояния, неверный код/пароль → `domain.ErrValidation` → `400`;
  - менеджер → `domain.ErrForbidden` → `403`;
  - аккаунт отсутствует или в другой компании → `domain.ErrNotFound` → `404` (`account not found`);
  - старт для `active`, подтверждение в состоянии без ожидания ввода, отключение во время синка → `domain.ErrConflict` → `409` с конкретным сообщением (handler маппит сам, как `account_sync.go`, без обезличенного `resource conflict`);
  - Telegram не сконфигурирован → `usecase.ErrTelegramUnavailable` → `503` `Telegram is not configured`; превышен предел попыток → `domain.ErrUnavailable` → `503`;
  - превышено ожидание первого состояния или результата шага → `context.DeadlineExceeded` → `504` `Telegram did not respond in time`;
  - прочее → `500` `internal server error`.
- **Транзакционность:** многотабличных транзакций нет; `ActivateTelegramSession` — CAS-`UPDATE` по `phone` и `telegram_user_id`, `Disconnect` — атомарный `UPDATE ... RETURNING id`. Конкурентность внутри процесса координируется общим `AccountLocks`:
  - `SyncUsecase.SyncAccount` берёт lock на весь синк (как текущий claim);
  - финальная активация попытки берёт lock (`TryLock`; при занятости — короткое ожидание в пределах дедлайна попытки, затем `error`/`account_changed`);
  - `Disconnect`: отменить попытку и дождаться её горутины → `TryLock` (занят → `409` `account sync is running`) → logout → `Disconnect` → `Unlock`.
  Это исключает перезапись очищенной или новой сессии завершающимся синком (`WithAccount` пишет сессию через `UpdateSession` без проверки статуса).
- **Идемпотентность:** `POST /connect` с тем же `mode` при нетерминальной попытке возвращает текущее состояние; с другим `mode` — отменяет старую и начинает новую; при терминальной/отсутствующей — новая попытка. `POST /connect/cancel` и `POST /disconnect` идемпотентны. `GET /connect/status` без побочных эффектов. `POST /confirm` не идемпотентен (каждый вызов — попытка ввода).
- **Фоновые задачи:** одна горутина на попытку, контекст — производный от корневого контекста менеджера (контекст приложения `appCtx`) с дедлайном 5 минут, а не от контекста HTTP-запроса. `Cancel` и `Close()` отменяют контекст и ждут горутины (`sync.WaitGroup`); остановка менеджера регистрируется в `workers` и укладывается в `workerStopTimeout` (5 с). Очистка терминальных записей — ленивая при обращении к реестру или по таймеру внутри той же группы ожидания.
- **Таймауты и внешние отказы:** дедлайн попытки 5 минут → `error`/`timeout`; ожидание первого состояния в `POST /connect` — 30 с (попытка отменяется, `504`); ожидание результата шага в `POST /confirm` — 30 с (`504`, попытка продолжается); `DialTimeout` gotd — 15 с (как `syncRPCTimeout`); logout при несовпадении профиля — 10 с, при отключении — 15 с. Ошибка logout при отключении не блокирует локальное отключение и явно маркируется в ответе (`telegram_logout: "failed"`). Ретраев входа нет: Telegram сам ограничивает частоту, `FLOOD_WAIT` возвращается клиенту.
- **Безопасность:** ответы connect/status/confirm с `Cache-Control: no-store`; в логи не попадают `qr_url`, код, пароль, сессия, ключ; телефон маскируется (последние 4 цифры); буферы пароля и сессии очищаются после использования (best effort).
- **Открытые вопросы 2A:** нет.
- **Ожидаемые проверки 2A:**
  - unit `internal/telegram/connect_test.go` с фейковым шагом логина: QR до `active`, перевыпуск QR (новые `qr_url`/`expires_at`), телефон + код, телефон + 2FA, пароль вместе с кодом, неверный код и лимит 5, `PHONE_CODE_EXPIRED`, `FLOOD_WAIT`, `profile_mismatch` с вызовом logout, `account_changed`, таймаут, отмена, смена режима, идемпотентный повторный старт, хранение терминального состояния 2 минуты (фейковые часы), предел 32, `Close()` без утечек горутин;
  - unit `internal/usecase/account_connect_test.go` с моками: допустимые статусы, `409` для `active`, `409` при занятом lock, `404` чужой компании, `403` менеджеру, `503` без коннектора, disconnect без коннектора (`skipped`), идемпотентность disconnect, отмена попытки при disconnect; `sync_test.go` — прежнее поведение claim через `AccountLocks`;
  - PostgreSQL-тест `Disconnect`: `session IS NULL`, `status='disconnected'`, `telegram_user_id` сохранён, строки `chats`/`messages`/`contacts`/`alerts` на месте, чужая компания → `ErrNotFound`, менеджер → `ErrForbidden`;
  - httptest `internal/handler/account_connect_test.go`: коды `200/400/403/404/409/503/504`, `Cache-Control: no-store`, плоский `{"error"}`;
  - `gofmt -l` по изменённым файлам, `go vet ./...`, `go test -race ./...`, `go build ./...`;
  - живой вход в Telegram (QR и телефон с 2FA) — ручная проверка человека на тестовой БД, в CI не входит.

### 2B

- **Идентификаторы и источники:** `companyID` — `requestCompany(c)`, `accountID` — path-параметр; период — query `from`/`to` (`YYYY-MM-DD`).
- **Company scope:** `GetByID` сохраняет текущую фильтрацию `company_id` и проверку назначения менеджера; запрос статистики — по паре `(companyID, accountID)` через существующий `AccountDailyStatsRepository`.
- **Затрагиваемые слои и Zone Impact Map 2B (порядок):** `zone-domain-migrations` (тип блока метрик, если решено), `zone-storage-postgres` (`internal/storage/postgres/alert.go` — дефолт `CreatedAt`; агрегирующий запрос, если решено), `zone-usecase` (`internal/usecase/account.go`, `internal/usecase/account_daily_stats.go`), `zone-handler-api` (`GetByID` в `internal/handler/account.go`, `internal/handler/account_sync.go`). **Out of Scope:** `internal/telegram/`, `internal/ai/`, `migrations/`, `cmd/`, `internal/config/`, файлы 2A/2C, `go.mod`, `Dockerfile`.
- **Зависимости и интерфейсы:** `AccountUsecase` получает опциональную зависимость статистики; при её отсутствии блок `metrics` опускается.
- **Ошибки:** неверные даты, `from > to` → `400`; чужой аккаунт → `404`; таймаут синка по дедлайну сервера → `504`.
- **Транзакционность / идемпотентность / фоновые задачи:** только чтение и одиночный `INSERT`; фоновые задачи не требуются.
- **Таймауты и внешние отказы:** внешних вызовов нет, кроме существующего синка; `ctx` прокидывается в SQL.
- **Решения 2B (реализовано, открытых вопросов нет):**
  1. Форма ответа: обёртка `usecase.AccountDetails`, встраивающая `domain.Account`, плюс `metrics` (`omitempty`); `GET /accounts` и `POST /accounts` не меняются. `AccountUsecase.SetStatsRepository` + `GetDetails`.
  2. Агрегация из `account_daily_stats` через `GetByAccountAndDateRange`: `SUM` для сообщений и `new_contacts`, `MAX` для `active_chats`.
  3. `avg_response_time` — среднее, взвешенное по `messages_out` (`math/big`), в наносекундах.
  4. Границы периода — UTC.
  5. Методы `AccountDailyStatsUsecase` используют `normalizeStatsDateRange`. Пропущенный `to` получает текущее время UTC. Для пропущенного `from` функция `DefaultStatsStart` отсчитывает 30 календарных дат, включая `to`.
  6. Менеджер видит метрики назначенного ему аккаунта.
  7. `504` `Telegram sync timed out` — при `context.DeadlineExceeded`, если клиент сам не отменил запрос; `result` включается при `ChatsProcessed > 0`.
- **Ожидаемые проверки 2B:** unit на `GET /accounts/:id` с метриками и без репозитория статистики, независимые `from`/`to`, дефолт `CreatedAt`, `504` при таймауте синка; `go vet ./...`, `go test -race ./...`, `go build ./...`.

### 2C — Implemented

- **Идентификаторы и источники:** `companyID`, `role`, `employeeID` — через `requestAuth(c)` (JWT приоритетнее; при `AUTH_REQUIRED=false` без JWT — Dev Session).
- **Company scope:**
  - `ChatStorage.ListByFilter`: `a.company_id = $1`, `JOIN companies comp ON comp.id = a.company_id`, `a.employee_id` для менеджера.
  - `CompanyStorage.Update`: `WHERE id = $...` после проверки `owner` и `companyID == id` в handler/usecase.
  - `AlertStorage.ListByCompany`: `al.company_id = $1`, `JOIN chats c`, `JOIN accounts a ON a.id = c.account_id AND a.company_id = al.company_id`, `($2::bigint IS NULL OR a.employee_id = $2)` через `domain.ManagerEmployee(ctx, companyID)`.
- **Zone Impact Map 2C (выполнено):**
  1. `zone-domain-migrations` — `internal/domain/chat.go` (`Chat.LastMessageText`, `ChatFilter.From/To/ProblematicOnly`), `internal/domain/alert.go` (`AlertResolvedFilter`, `AlertFilter`), `internal/domain/company.go` (`CompanyPatch`).
  2. `zone-usecase` — `interfaces.go` (`CompanyRepository.Update`, `AlertRepository.ListByCompany`), `chat.go`, `company.go`, `alert.go` + тесты.
  3. `zone-storage-postgres` — `chat.go` (`LATERAL JOIN`, порог компании, новые фильтры), `company.go` (`Update`), `alert.go` (`ListByCompany`) + тесты.
  4. `zone-handler-api` — `chat.go` (`parseChatFilter`, mock-режим), `company.go` (`PATCH /companies/:id`), `alert.go` (`resolved`/`type`, `demoAlertStore`), тесты, `api/openapi.yaml`.
  - **Out of Scope:** `internal/telegram/`, `internal/ai/`, `migrations/`, `cmd/`, `internal/config/`, `go.mod`, `go.sum`, `Dockerfile`, `docker-compose.yml`, `Caddyfile`.
- **Зависимости и интерфейсы:** `CompanyRepository.Update(ctx, id int64, patch domain.CompanyPatch) (*domain.Company, error)`; `AlertRepository.ListByCompany(ctx, companyID int64, filter domain.AlertFilter) ([]domain.Alert, error)` при сохранённом `ListActiveByCompany`; моки и `demoAlertStore` обновлены.
- **Ошибки:** невалидные параметры/даты/enum/таймзоны/`from > to` → `400`; чужая компания или `manager` на `PATCH /companies/:id` → `403`; нет компании → `404`; `nil` обязательный репозиторий → `500` (fail-closed).
- **Транзакционность / идемпотентность / фоновые задачи / таймауты:** одиночные `SELECT` и атомарный `UPDATE ... RETURNING`; `GET /chats`, `GET /alerts` и одинаковый `PATCH` идемпотентны; фоновых задач и внешних вызовов нет.
- **Открытые вопросы 2C:** нет.
- **Ожидаемые проверки 2C (пройдены в ветке 2C):** `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `go build ./...`, валидность YAML `api/openapi.yaml`.

### Порядок мержа и OpenAPI

По исходному плану треки вливались последовательно. В текущем `InitRoutes` (`internal/handler/handler.go`) маршруты 2A уже зарегистрированы и описаны в `api/openapi.yaml`.

## 4. Контракты

Общее: пути в корне; ошибки `{"error":"текст"}`; `401` — отсутствующий/недействительный JWT по правилам RFC 04.

### 2A — подключение и отключение

Общие свойства ручек 2A: только `owner` (`403` менеджеру); `:id` — `int64 > 0` (`400` иначе); аккаунт ищется в компании запроса (`404` `account not found`); ответы с `Cache-Control: no-store` (кроме disconnect). Объект состояния `ConnectState`:

```json
{
  "state": "waiting_qr",
  "qr_url": "tg://login?token=AQID...",
  "expires_at": "2026-12-01T10:00:30Z"
}
```

`state` ∈ `idle | waiting_qr | code_required | 2fa_required | active | error | canceled`. `qr_url` и `expires_at` — только при `waiting_qr`; `error` — только при `error`; `retry_after` — только при `error: "flood_wait"`.

#### `POST /accounts/:id/connect`
- **Request body:** `{"mode": "qr" | "phone"}`; тело или поле может отсутствовать — по умолчанию `qr`; иное значение → `400`.
- **Response:** `200 ConnectState` с первым наблюдаемым состоянием (`waiting_qr` с `qr_url`/`expires_at` или `code_required`), либо текущее состояние при идемпотентном повторе.
- **Ошибки:** `400` неверный `mode`/`id`; `403`; `404`; `409` `account already connected; disconnect first` (статус `active`); `503` `Telegram is not configured` или `too many connect attempts in progress`; `504` `Telegram did not respond in time` (за 30 с нет первого состояния, попытка отменена); `500`.

#### `GET /accounts/:id/connect/status`
- **Response:** `200 ConnectState`; без попытки (или после истечения 2 минут хранения терминального состояния) — `{"state":"idle"}`.
- **Ошибки:** `400`, `403`, `404`, `503` `Telegram is not configured`, `500`.

#### `POST /accounts/:id/confirm`
- **Request body:** `{"code"?: string, "password"?: string}`. В `code_required` обязателен непустой `code`; в `2fa_required` — непустой `password`. Значения обрезаются по краям; `password` не логируется и не сохраняется.
- **Response:** `200 ConnectState` после выполнения шага (`2fa_required`, `active` или терминальный `error`).
- **Ошибки:** `400` отсутствует требуемое поле, `invalid code` или `invalid password` (состояние не меняется, повтор разрешён; после 5-й неудачи — `200` с `error: "too_many_attempts"`); `403`; `404`; `409` `no connect step awaits input` (нет попытки, `waiting_qr` или терминальное состояние); `503`; `504` (шаг не завершился за 30 с, попытка продолжается — смотреть status); `500`.

#### `POST /accounts/:id/connect/cancel`
- **Response:** `200 {"status":"canceled"}` — также при отсутствии или завершённости попытки (идемпотентно). Отмена ждёт остановки горутины попытки.
- **Ошибки:** `400`, `403`, `404`, `503` `Telegram is not configured`, `500`.

#### `POST /accounts/:id/disconnect`
- **Request body:** нет.
- **Response:** `200 {"status":"disconnected","telegram_logout":"done"|"failed"|"skipped"}`. `skipped` — Telegram не сконфигурирован или сессии нет (в т. ч. повторное отключение); `failed` — локальное отключение выполнено, но завершить сессию в Telegram не удалось (частичный успех).
- **Эффект:** незавершённая попытка подключения отменяется; `accounts.session = NULL`, `accounts.status = 'disconnected'`; история и `telegram_user_id` сохраняются.
- **Ошибки:** `400`, `403`, `404`, `409` `account sync is running`, `500`. `503` не возвращается.

**Совместимость 2A:** новые маршруты; существующие контракты (`/accounts*`, `/accounts/:id/sync`, CLI `import-telegram-session`) не меняются. Фронтенд поллит `status` примерно раз в 2 с и сам рендерит QR из `qr_url`. После `active` фронтенд перечитывает `GET /accounts/:id`.

### 2B — метрики карточки аккаунта — Implemented

#### `GET /accounts/:id`
- **Query:** `from`, `to` — `YYYY-MM-DD`, опциональны, по умолчанию последние 30 календарных дат включительно. Те же границы применяются на дашборде и в рейтинге аккаунтов.
- **Response:** `200` — существующие поля `Account` + `metrics` (`active_chats`, `messages_in`, `messages_out`, `new_contacts` — `int`; `avg_response_time` — `int64` наносекунд); `metrics` опускается без репозитория статистики.
- **Ошибки:** `400` неверные даты или `from > to`; `403`; `404`; `500`.
- **Совместимость:** прежние поля и ответ без query не меняются (кроме добавления `metrics`).

#### `POST /accounts/:id/sync` (изменение)
- Дедлайн сервера (и запрос не отменён клиентом) → `504` `{"error": "Telegram sync timed out"}`, при `ChatsProcessed > 0` — с `"result": {...}`. Счётчики включают `chats_processed`, `new_chats` и `new_messages`.
- У первичной загрузки отдельные маршруты владельца. `GET /accounts/:id/first-import` возвращает состояние (`200`), `POST /accounts/:id/first-import/retry` принимает повторный запуск (`202`).

### 2C — Implemented

#### `GET /chats` (расширение)
- **Новые query-параметры** (поверх `company_id`, `status`, `employee_id`, `account_id`, `priority`, `unanswered`, `q`, `sort`, `limit`, `offset`):
  - `from`: `YYYY-MM-DD` — `c.last_message_at >= from 00:00:00Z`;
  - `to`: `YYYY-MM-DD` — `c.last_message_at < (to + 1 day) 00:00:00Z`; `from > to` → `400`;
  - `problematic`: `true | false` — при `true` чаты с активным алертом (`resolved_at IS NULL`, кроме `personal_chat`), или со статусом `unhappy`/`lost`/`action_required`, или с `chat_summaries.risk = 'high'`; иное непустое значение → `400`;
  - `unanswered=true`: учитывает `companies.no_reply_threshold` (совпадает с KPI дашборда).
- **Response:** `200 []Chat` (не `null`), элементы содержат `last_message_text` (`string`, `omitempty`; последнее сообщение по `sent_at DESC, telegram_message_id DESC`).
- **Ошибки:** `400`, `401`, `403`, `500`.

#### `PATCH /companies/:id` (новый)
- **Path:** `id` (`int64 > 0`); при JWT или `AUTH_REQUIRED=true` требуется `id == claims.CompanyID`, иначе `403`. Маршрут под `RequireRole(domain.RoleOwner)`.
- **Request body:** `{"name"?: string, "timezone"?: string, "no_reply_threshold"?: int64, "max_tags_per_company"?: int, "max_tags_per_chat"?: int}` — хотя бы одно поле; `name` непустое после `TrimSpace`; `timezone` — валидная IANA-зона, не `Local`; `no_reply_threshold >= 0` (наносекунды).
- **Response:** `200 Company` (`id`, `name`, `timezone`, `no_reply_threshold`, `max_tags_per_company`, `max_tags_per_chat`, `created_at`).
- **Ошибки:** `400`, `401`, `403`, `404`, `500`.

#### `GET /alerts` (расширение)
- **Query:** `resolved` = `false` (по умолчанию; активные, `created_at DESC, id DESC`) | `true` (закрытые, `resolved_at DESC, id DESC`) | `all` (все, `created_at DESC, id DESC`); `type` = `no_reply | complaint | refusal | negative | urgent | custom | personal_chat`. Иные значения → `400`.
- **Response:** `200 []Alert` (не `null`); менеджер видит только алерты по чатам своих аккаунтов.
- **Ошибки:** `400`, `401`, `403`, `500`.

#### `api/openapi.yaml` (новый)
- [OpenAPI 3.0.3](../../api/openapi.yaml) описывает маршруты 2A–2C, включая `ConnectState` и частичный `result` при ошибке синхронизации.

## 5. Схема БД

- **Используемые существующие таблицы:**
  - 2A: `accounts (id, company_id, phone, telegram_user_id BIGINT NOT NULL DEFAULT 0, status VARCHAR(32) CHECK IN ('connecting','active','disconnected','banned'), session BYTEA NULL)` — чтение `LoadTelegramEnrollment`, CAS-`UPDATE` `ActivateTelegramSession`, новый `UPDATE` `Disconnect`. `chats`, `messages`, `contacts`, `alerts`, `chat_summaries`, `account_daily_stats`, `account_assignments` не изменяются и не удаляются при отключении. Воркер синка (`status='active' AND octet_length(session) > 0`) перестаёт брать отключённый аккаунт автоматически.
  - 2B: `account_daily_stats (account_id, day, messages_in, messages_out, active_chats, new_contacts, avg_response_time BIGINT)` — чтение; `alerts.created_at` — запись без нулевой даты; при distinct-варианте агрегации (открытый вопрос 2) — чтение `messages`, `chats`, `contacts`.
  - 2C: `companies (id, name, timezone, no_reply_threshold, created_at)` — `UPDATE` и `JOIN`; `accounts (id, company_id, employee_id)` — изоляция; `chats (id, account_id, contact_id, status, status_source, priority, last_message_at, awaiting_reply_since, unread_count)`; `messages (id, chat_id, telegram_message_id, text, sent_at)` — `LEFT JOIN LATERAL` с сортировкой `sent_at DESC, telegram_message_id DESC`; `alerts (id, company_id, chat_id, type, created_at, resolved_at)`; `chat_summaries (chat_id, risk)`.
- **Новые таблицы и миграции:** новая миграция не требуется (baseline `000011_auth_and_access_logs.{up,down}.sql`). Если решения 2B потребуют индекса или столбца, следующей будет `000012_*` по согласованию.
- **Столбцы / ключи / ограничения / индексы:** без изменений. `Disconnect` пишет только значения, разрешённые `chk_accounts_status`.
- **Company scope и связи:** все запросы 2A фильтруют `accounts` по паре `(company_id, id)`; шифротекст сессии привязан к той же паре через AAD; история связана с аккаунтом через `chats.account_id` и при отключении сохраняется.
- **Up/down-стратегия:** неприменимо.
- **Существующие данные:** не затрагиваются; отключение меняет только `session` и `status` одной строки `accounts`.
