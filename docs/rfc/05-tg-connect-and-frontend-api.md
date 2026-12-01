# RFC 05: Метрики карточки аккаунта, доработка аналитики и стыковка API (Команда 2)

- **Status:** Implemented (часть 2B; части 2A и 2C запланированы отдельно)
- **Date:** 2026-12-01
- **Owner:** Команда 2, участник 2B (FR-12 и edge cases аналитики/алертов/синка)
- **Источник требований:** `docs/wave2_group2_tg_api_frontend_sync.md` (промпт 2B)
- **Изменённые файлы (2B):** `docs/rfc/05-tg-connect-and-frontend-api.md`, `internal/domain/account_daily_stats.go`, `internal/storage/postgres/alert.go`, `internal/storage/postgres/alert_test.go`, `internal/usecase/account.go`, `internal/usecase/account_test.go`, `internal/usecase/account_daily_stats.go`, `internal/usecase/account_daily_stats_test.go`, `internal/handler/handler.go`, `internal/handler/account_sync.go`, `internal/handler/account_sync_test.go`, `internal/handler/account_daily_stats_test.go`

## 1. Фича

Руководитель и менеджер в карточке Telegram-аккаунта сразу видят сводные показатели активности за выбранный период (входящие/исходящие сообщения, активные чаты, новые контакты и среднее время ответа), а при частичном указании дат в аналитике, создании алертов без времени или таймауте ручной синхронизации система ведёт себя предсказуемо и возвращает корректные данные и статусы.

## 2. Бизнес-требования

- **Пользовательские сценарии:**
  - Пользователь открывает карточку аккаунта (`GET /accounts/:id`) с опциональными датами `from`/`to` (по умолчанию за последние 30 дней) и получает основные поля аккаунта вместе со сводными метриками за период.
  - Пользователь запрашивает аналитику, передавая только `from` или только `to`: система сохраняет переданную границу и вычисляет вторую относительно неё / текущей даты UTC вместо перезаписи обеих дат.
  - Фоновый воркер или сервис создаёт алерт с нулевым `CreatedAt`: база получает текущее время UTC, а не нулевую дату `0001-01-01`.
  - Владелец запускает ручную синхронизацию аккаунта, и Telegram не укладывается в таймаут: API возвращает `504 Gateway Timeout` (и накопленный частичный результат, если диалоги уже обработаны), не путая таймаут с внутренней ошибкой `500`.
- **Роли и права:**
  - `GET /accounts/:id` доступен владельцу для любого аккаунта своей компании и менеджеру только для назначенных ему аккаунтов (`company_id` + `employee_id` через `domain.ManagerEmployee`); чужой аккаунт внутри компании возвращает `403`, аккаунт другой компании — `404`.
  - `POST /accounts/:id/sync` доступен только владельцу (`RequireRole(domain.RoleOwner)`), в пределах его `company_id`.
- **Разрешённые и запрещённые действия:**
  - Формат `avg_response_time` остаётся в наносекундах (`time.Duration` → `int64` JSON), совместимо с `DashboardStats` и `AccountRating`.
  - Нельзя ломать обратную совместимость старых тестов/мок-режима, где хранилище статистики не подключено (`metrics` опускается через `omitempty`).
  - Нельзя менять существующие контракты 2A/2C, конфигурацию, `cmd/app/main.go`, `go.mod`, `Dockerfile`.
- **Граничные случаи:**
  - Если статистика за период отсутствует (0 строк в `account_daily_stats`), но сервис статистики подключён, `metrics` возвращается с нулевыми счётчиками.
  - Если `AccountDailyStatsUsecase` (или его репозиторий) равен `nil`, `metrics` не сериализуется (`omitempty`).
  - Передан только `from` → `to = time.Now().UTC()`; передан только `to` → `from = to.AddDate(0, 0, -30)`; если `from.After(to)` → `ErrValidation` (`400`).
  - При `POST /accounts/:id/sync`: если `SyncAccount` вернул `context.DeadlineExceeded`, а клиент сам не отменил запрос (`c.Request.Context().Err() != context.Canceled`) → `504 Gateway Timeout` (при `ChatsProcessed > 0` в JSON включается `"result"`).
  - При `AlertStorage.Create` с `alert.CreatedAt.IsZero()` подставляется `time.Now().UTC()` перед `INSERT`.
- **Non-goals:**
  - HTTP-подключение/отключение Telegram (2A), фильтры `GET /chats`, `PATCH /companies/:id`, архив `GET /alerts?resolved=...` и `api/openapi.yaml` (2C) в рамках данной задачи 2B не реализуются.
- **Наблюдаемые критерии приёмки:**
  1. `GET /accounts/:id?from=...&to=...` возвращает поля `domain.Account` и объект `metrics` (`messages_in`, `messages_out`, `active_chats`, `new_contacts`, `avg_response_time` в нс); без подключённого сервиса статистики поле `metrics` опускается; невалидные даты возвращают `400`.
  2. `AccountDailyStatsUsecase` независимо подставляет дефолты для `from` и `to`, не затирая переданную границу, и возвращает `domain.ErrValidation` при `from.After(to)`.
  3. `AlertStorage.Create` подставляет `time.Now().UTC()`, если `alert.CreatedAt.IsZero()`.
  4. `POST /accounts/:id/sync` возвращает `504` при `context.DeadlineExceeded` (когда запрос не отменён клиентом), сохраняя `"result"` при `ChatsProcessed > 0`.

## 3. Технические требования

- **Идентификаторы и источники:** `company_id` и роль/сотрудник берутся через `h.requestCompany(c)` / `domain.ManagerEmployee(ctx, companyID)`; `accountID` из path `:id` (`> 0`).
- **Company scope:** `AccountUsecase.GetByID` и `AccountDailyStatsUsecase.GetByAccountAndDateRange`/`GetAccountMetrics` проверяют `companyID` и назначение менеджера (`accountForCompany`); `AccountDailyStatsStorage.GetByAccountAndDateRange` фильтрует `JOIN accounts a ... WHERE s.account_id = $1 AND a.company_id = $2`.
- **Затрагиваемые слои и Zone Impact Map:**
  - **In-Scope Zones (порядок):**
    1. `zone-domain-migrations`: `internal/domain/account_daily_stats.go` (структура `AccountMetrics` без внешних зависимостей).
    2. `zone-storage-postgres`: `internal/storage/postgres/alert.go`, `internal/storage/postgres/alert_test.go`.
    3. `zone-usecase`: `internal/usecase/account.go`, `internal/usecase/account_daily_stats.go`, тесты в `internal/usecase/`.
    4. `zone-handler-api`: `internal/handler/handler.go` (`GetByID`), `internal/handler/account_sync.go`, тесты в `internal/handler/`.
  - **Out of Scope (Do Not Touch):** `cmd/`, `internal/config/`, `internal/telegram/`, `internal/ai/`, `migrations/`, `go.mod`, `go.sum`, `Dockerfile`, `docker-compose.yml`. Изменение `cmd/app/main.go` не требуется, так как `accountDailyStatsUsecase` уже передаётся в `handler.New(...)`.
- **Зависимости и интерфейсы:** `AccountDailyStatsRepository` в `internal/usecase/interfaces.go` остаётся без breaking changes; вычисление `AccountMetrics` использует существующий `GetByAccountAndDateRange` с единым helper-агрегатором (взвешенное по `messages_out` среднее `avg_response_time` через `math/big`, `SUM` для сообщений и контактов, `MAX` для `active_chats`). `AccountUsecase` получает опциональный `SetStatsRepository` и метод `GetDetails` с единой структурой `AccountDetails`.
- **Ошибки:**
  - `domain.ErrValidation` → `400`
  - `domain.ErrForbidden` → `403`
  - `domain.ErrNotFound` → `404`
  - `context.DeadlineExceeded` в `SyncAccount` (без отмены клиентом) → `504 Gateway Timeout`
- **Транзакционность и идемпотентность:** `AlertStorage.Create` сохраняет транзакцию `withChatAccess` и `ON CONFLICT (chat_id, type) WHERE resolved_at IS NULL DO NOTHING`; чтения статистики идемпотентны и без блокировок.
- **Фоновые задачи:** не затрагиваются (используется существующий воркер алертов, который выигрывает от дефолта `CreatedAt`).
- **Таймауты и внешние отказы:** `SyncAccount` обрабатывает `context.DeadlineExceeded` отдельным условием до общей ошибки/partial progress и пишет ошибку в `c.Error(err)` для access-лога без утечки деталей наружу.
- **Открытые вопросы:** нет.
- **Ожидаемые проверки:** `gofmt -l`, `go vet ./...`, `go test -race ./...`, `go build ./...`.

## 4. Контракты

### `GET /accounts/:id`

- **Метод и путь:** `GET /accounts/:id`
- **Path/query-параметры:**
  - `id` (path, `int64 > 0`, обязателен)
  - `from` (query, `YYYY-MM-DD`, опционально; по умолчанию `to - 30 дней`)
  - `to` (query, `YYYY-MM-DD`, опционально; по умолчанию текущая дата UTC)
- **Request body:** отсутствует
- **Response body (`200`):** поля `domain.Account` на верхнем уровне + опциональный объект `metrics` (опускается, если статистика не подключена):
  ```json
  {
    "id": 1,
    "company_id": 1,
    "employee_id": 1,
    "phone": "+79991112233",
    "username": "@sales_anna",
    "employee_name": "Анна",
    "telegram_user_id": 1001,
    "status": "active",
    "last_activity_at": "2026-11-30T10:00:00Z",
    "created_at": "2026-11-01T10:00:00Z",
    "metrics": {
      "messages_in": 120,
      "messages_out": 95,
      "active_chats": 14,
      "new_contacts": 8,
      "avg_response_time": 180000000000
    }
  }
  ```
- **Success status:** `200 OK`
- **Ошибки:** `400` (некорректный `id`, формат `from`/`to`, `from > to`), `401`/`403` (RBAC/JWT), `404` (`account not found` или чужая компания), `500` (ошибка хранилища).
- **Совместимость:** полностью обратно совместимо с существующим контрактом `domain.Account`.

### `POST /accounts/:id/sync` (уточнение ошибки таймаута)

- **Метод и путь:** `POST /accounts/:id/sync`
- **Ошибки (дополнение):** при `errors.Is(err, context.DeadlineExceeded)` и отсутствии отмены клиентом (`!errors.Is(c.Request.Context().Err(), context.Canceled)`) возвращается `504 Gateway Timeout` с телом `{"error": "Telegram sync timed out"}` или `{"error": "Telegram sync timed out", "result": {...}}` при `ChatsProcessed > 0`.

## 5. Схема БД

- **Используемые существующие таблицы:**
  - `accounts` (`id`, `company_id`, `employee_id`, `phone`, `username`, `employee_name`, `telegram_user_id`, `status`, `session`, `last_activity_at`, `created_at`)
  - `account_daily_stats` (`account_id`, `day`, `messages_in`, `messages_out`, `active_chats`, `new_contacts`, `avg_response_time`)
  - `alerts` (`id`, `company_id`, `chat_id`, `type`, `created_at`, `resolved_at`)
- **Новые таблицы и миграции:** новая миграция не требуется (текущий максимум в `migrations/` — `000011_auth_and_access_logs`).
- **Company scope и связи:** `account_daily_stats.account_id` ссылается на `accounts(id) ON DELETE CASCADE`, выборки в storage ограничены `a.company_id`; `alerts.chat_id` проверяется через `withChatAccess` и `a.company_id`.
- **Up/down-стратегия и существующие данные:** не затрагиваются.
