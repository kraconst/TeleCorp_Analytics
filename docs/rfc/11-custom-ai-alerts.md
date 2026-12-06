# RFC 11: Кастомные AI-алерты по правилам компании

- **Status:** Draft
- **Date:** 2026-12-06
- **Owner:** TeleCorp Analytics

## 1. Фича

Владелец компании может создавать собственные правила алертов в свободной формулировке (например, *«Клиент просит вернуть деньги»*, *«Упоминание конкурента»*, *«Менеджер пообещал несогласованную скидку»*). При AI-анализе переписки нейросеть проверяет эти правила и автоматически поднимает кастомные алерты в общей очереди.

## 2. Бизнес-требования

- **Пользовательские сценарии:**
  - Владелец открывает настройки алертов (или раздел «Алерты → Правила») и создаёт/редактирует/отключает кастомные правила (`name`, `prompt_condition`, `is_active`).
  - Когда поступают новые сообщения или запускается генерация саммари, ИИ оценивает переписку не только по встроенным сигналам (`complaint`, `refusal`, `negative`, `urgent`), но и по активным правилам компании.
  - Сработавший кастомный алерт появляется в `GET /alerts` и на странице «Алерты» с названием правила и кнопкой «Обработано», не дублируясь при каждом следующем сообщении, пока предыдущий алерт по этому правилу не закрыт.
- **Роли и права:**
  - `owner`: создание, изменение, включение/выключение и удаление кастомных правил своей компании; просмотр и закрытие алертов.
  - `manager`: просмотр сработавших кастомных алертов только по своим чатам и их закрытие (`resolve`); создание/изменение/удаление правил компании запрещено (`403 Forbidden`).
  - Строгая изоляция `company_id`: правила компании A никогда не попадают в AI-контекст и алерты компании B.
- **Разрешённые и запрещённые действия:**
  - Системные 5 типов (`no_reply`, `complaint`, `refusal`, `negative`, `urgent`) продолжают работать независимо от наличия кастомных правил.
  - У каждого чата в любой момент может быть не более одного **активного** (`resolved_at IS NULL`) алерта на конкретное кастомное правило (`rule_id`).
  - Формулировка правила от пользователя экранируется в системном промпте как критерий классификации и не может ломать JSON-схему ответа AI.
  - При выключении или удалении правила существующие закрытые/активные алерты не теряют историю (или корректно отображаются).
- **Граничные случаи:**
  - Если у компании 0 активных кастомных правил → промпт и стоимость анализа не меняются.
  - Если `AI_API_KEY` отсутствует → правила можно создавать и редактировать в БД, но автосрабатывание не выполняется.
  - Лимит на количество активных правил на компанию (например, до 20 активных правил), чтобы не раздувать system prompt и не ухудшать точность модели (`400` при превышении).
- **Non-goals:**
  - Детерминированный конструктор regex/keyword-триггеров без LLM (может быть добавлен отдельно).
  - Внешние webhook/Telegram-уведомления при срабатывании алертов (отдельный RFC).
- **Наблюдаемые критерии приёмки:**
  1. Владелец создаёт правило «Упоминание конкурента», менеджер получает `403` при попытке создать/удалить правило.
  2. При AI-анализе диалога с подходящим текстом создаётся активный алерт, связанный с `rule_id`, и повторный прогон анализа не создаёт второй активный дубликат.
  3. После закрытия алерта (`POST /alerts/:id/resolve`) новое нарушение того же правила в том же чате снова создаёт алерт.
  4. На фронтенде в очереди алертов и в архиве отображается название и описание сработавшего кастомного правила.

## 3. Технические требования

- **Идентификаторы и источники:** `companyID` из `AuthClaims` / `parseCompanyID`; `:id` правила из path-параметра.
- **Company scope:**
  - `AlertRuleStorage` фильтрует все запросы `WHERE company_id = $1`.
  - При создании кастомного алерта `AlertStorage.Create` проверяет, что `chat_id` принадлежит `company_id`, а `rule_id` (если задан) принадлежит той же `company_id`.
- **Затрагиваемые слои (Zone Impact Map):**
  - **In-Scope Zones (порядок выполнения):**
    1. `zone-domain-migrations`: миграция `000016_custom_alert_rules.{up,down}.sql` (таблица `alert_rules`, расширение `alerts` полем `rule_id` и типом `custom`), модели `internal/domain/alert_rule.go` и обновление `internal/domain/alert.go` (`AlertTypeCustom = "custom"`, `RuleID *int64`, `RuleTitle string`).
    2. `zone-storage-postgres`: `internal/storage/postgres/alert_rule.go`, обновление `internal/storage/postgres/alert.go` (уникальность активных алертов с учётом `rule_id`, JOIN `alert_rules` для возврата `rule_title`), тесты.
    3. `zone-usecase`: `internal/usecase/interfaces.go` (`AlertRuleRepository`, расширение `AnalyzeChatInput.CustomRules` и `AIAnalysisResult.MatchedRuleIDs`), `internal/usecase/alert_rule.go`, обновление `internal/usecase/alert.go` и `chat_summary.go`, unit-тесты.
    4. `zone-integrations`: обновление `internal/ai/prompt.go` и `internal/ai/parse.go` (передача списка активных правил в user/system контекст и безопасный парсинг сработавших ID правил с фильтрацией неизвестных ID).
    5. `zone-handler-api`: `internal/handler/alert_rule.go` (`GET/POST /alert-rules`, `PATCH/DELETE /alert-rules/:id`), обновление `GET /alerts` и `api/openapi.yaml`, тесты.
  - **Out of Scope (Do Not Touch):** `internal/telegram/`, `internal/config/`, `go.mod`, `go.sum`, `Dockerfile`, `docker-compose.yml`.
  - **Integration blocker:** регистрация `AlertRuleUsecase` в `cmd/app/main.go`.
- **Ошибки:** пустое название/условие или превышение лимита правил → `domain.ErrValidation` (`400`); правило не найдено → `domain.ErrNotFound` (`404`); дубль имени/кода → `domain.ErrConflict` (`409`); доступ `manager` к управлению правилами → `domain.ErrForbidden` (`403`).
- **Транзакционность и идемпотентность:** создание алерта использует `withChatAccess` и частичный уникальный индекс `ON CONFLICT DO NOTHING` (раздельный для встроенных типов и для `(chat_id, rule_id) WHERE resolved_at IS NULL`).
- **Фоновые задачи:** без новых воркеров (работает в существующем контуре `summaryUsecase`).
- **Таймауты и внешние отказы:** при ошибке AI-вызова правила не срабатывают, ошибка классифицируется штатно; при ошибке записи одного из алертов частичный успех логируется в `ApplyAIAnalysis`.
- **Открытые вопросы:**
  1. Какой лимит активных кастомных правил на компанию оптимален (10 или 20)?
  2. Нужно ли при удалении правила удалять связанные алерты (CASCADE) или оставлять историю алертов с `rule_id = NULL` / `rule_title` (архивное имя)?
- **Ожидаемые проверки:** тесты на частичные уникальные индексы `alerts` в PostgreSQL, тесты `internal/ai` на парсинг и защиту от инъекций в условиях правил, тесты RBAC `owner`/`manager`, `go test -race ./...`.

## 4. Контракты

### 4.1. `GET /alert-rules`
- **Метод и путь:** `GET /alert-rules`
- **Response body:** `[]AlertRule` (`id`, `company_id`, `name`, `condition`, `is_active`, `created_at`, `updated_at`), никогда `null`.
- **Success status:** `200 OK`.

### 4.2. `POST /alert-rules`, `PATCH /alert-rules/:id`, `DELETE /alert-rules/:id` (только `owner`)
- **Request body (`POST`):** `{ "name": string, "condition": string, "is_active"?: bool }` (`name` 1..80 символов, `condition` 5..500 символов).
- **Request body (`PATCH`):** `{ "name"?: string, "condition"?: string, "is_active"?: bool }`.
- **Success status:** `201 Created` (`POST`), `200 OK` (`PATCH`, `DELETE`).
- **Ошибки:** `400`, `401`, `403`, `404`, `409`.

### 4.3. Расширение `GET /alerts`
- В объекте `Alert` добавляются опциональные поля `"rule_id"?: int64`, `"rule_name"?: string`, а для кастомных алертов `type` равен `"custom"`.
- Query-параметр `?type=custom` (и при необходимости `?rule_id=<id>`) поддерживается наравне со встроенными типами.
- **Совместимость:** 100% обратная совместимость; встроенные типы `no_reply`, `complaint`, `refusal`, `negative`, `urgent` не меняются.

## 5. Схема БД

- **Используемые существующие таблицы:** `companies`, `chats`, `accounts`, `alerts`.
- **Новые таблицы и миграции:** `migrations/000016_custom_alert_rules.{up,down}.sql`.
- **Столбцы:**
  - Таблица `alert_rules`: `id BIGSERIAL PRIMARY KEY`, `company_id BIGINT NOT NULL`, `name VARCHAR(80) NOT NULL`, `condition TEXT NOT NULL`, `is_active BOOLEAN NOT NULL DEFAULT TRUE`, `created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`, `updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`.
  - Изменения `alerts`: добавление `rule_id BIGINT REFERENCES alert_rules(id) ON DELETE SET NULL` (или `CASCADE`), `rule_name_snapshot VARCHAR(80)`, обновление `CHECK`-ограничения `type` с добавлением `'custom'`.
- **Ключи и ограничения:**
  - Замена старого `UNIQUE (chat_id, type) WHERE resolved_at IS NULL` на два частичных индекса:
    1. `idx_alerts_active_builtin ON alerts (chat_id, type) WHERE resolved_at IS NULL AND type <> 'custom'`
    2. `idx_alerts_active_custom ON alerts (chat_id, rule_id) WHERE resolved_at IS NULL AND rule_id IS NOT NULL`
  - `UNIQUE (company_id, lower(name))` (или `UNIQUE (company_id, name)`) в `alert_rules`.
- **Индексы:** `idx_alert_rules_company_active ON alert_rules (company_id, is_active)`.
- **Company scope и связи:** `alert_rules.company_id -> companies(id) ON DELETE CASCADE`; на уровне триггера/SQL проверяется принадлежность `rule_id` и `chat_id` одной компании.
- **Up/down-стратегия:** `up` создаёт `alert_rules`, расширяет `alerts` и пересоздаёт частичные индексы; `down` откатывает индексы/колонки `alerts` и удаляет `alert_rules` (предварительно очистив строки с `type = 'custom'`).
- **Существующие данные:** существующие алерты получают `rule_id = NULL` и продолжают работать без изменений.
