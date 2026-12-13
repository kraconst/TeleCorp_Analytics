# RFC 07: Теги диалогов и фильтрация по тегам

- **Status:** Draft
- **Date:** 2026-12-06
- **Owner:** TeleCorp Analytics

## 1. Фича

Руководитель и менеджер могут назначать диалогам несколько независимых тегов (например, `#vip`, `#ждём_счёт`, `#причина_потери`, `#личный_чат`) поверх единого статуса воронки и фильтровать список чатов по тегам. Это позволяет одновременно сохранять этап сделки на канбане, сегментировать клиентов и отделять служебные или личные диалоги без раздувания перечня статусов.

## 2. Бизнес-требования

- **Пользовательские сценарии:**
  - Владелец компании управляет справочником тегов компании: создаёт, переименовывает, задаёт цвет и удаляет теги.
  - Владелец и менеджер просматривают теги в списке чатов, в карточке чата и на канбане, а также прикрепляют или снимают теги на доступных им диалогах.
  - Руководитель и менеджер фильтруют список чатов (`GET /chats`) по одному или нескольким тегам (включая исключение служебных/личных диалогов).
  - При генерации AI-саммари (если AI включён и у компании настроены теги) модель может дополнительно рекомендовать релевантные теги из справочника компании (`source: auto`) без перезаписи ручной разметки.
- **Роли и права:**
  - `owner`: создание, редактирование и удаление тегов в справочнике своей компании; просмотр, назначение и снятие тегов на любом чате своей компании.
  - `manager`: просмотр справочника тегов своей компании; просмотр, назначение и снятие тегов только на чатах, привязанных к аккаунтам его `employee_id` (контролируется через `domain.ManagerEmployee`). Изменение справочника тегов компании для `manager` запрещено (`403 Forbidden`).
  - Доступ всегда ограничен `company_id`: операции с тегом или чатом чужой компании не раскрываются и завершаются `404 Not Found` / `403 Forbidden`.
  - При `AUTH_REQUIRED=false` и отсутствии заголовка `Authorization` действует текущее локальное поведение (`parseCompanyID` с правами `owner` выбранной компании).
- **Разрешённые и запрещённые действия:**
  - Поле `chats.status` остаётся одиночным (канбан и воронка не меняют семантику).
  - Имя тега (`name`) непустое после trim, от 1 до 64 символов; `slug` формируется в нижнем регистре и уникален в пределах компании (`company_id`).
  - Допустимый цвет тега (`color`) — ограниченный набор пресетов (`slate`, `blue`, `emerald`, `amber`, `red`, `violet`, `orange`) или значение по умолчанию `slate`.
  - Автоматические AI-рекомендации могут только добавлять отсутствующие на чате связи `(chat_id, tag_id)` из динамически переданного справочника компании и не должны удалять или изменять связи со статусом `source = 'manual'` либо ранее заглушённые пользователем (`muted`).
  - Если пользователь вручную снял тег, ранее добавленный AI (`source = 'auto'`), в `chat_tags` фиксируется состояние `muted` для этой пары `(chat_id, tag_id)`, чтобы при последующих прогонах ИИ не добавлял этот тег повторно (при явном ручном возврате тега состояние сбрасывается обратно на `active` + `manual`).
  - Каждая компания сама задаёт лимиты `max_tags_per_company` (по умолчанию `100`) и `max_tags_per_chat` (по умолчанию `20`) в настройках компании (`PATCH /companies/:id`). При достижении лимита создание нового тега или привязка сверх лимита чата возвращает `400 Bad Request` (`ErrValidation`).
  - Ручное снятие тега с чата доступно независимо от того, был ли тег добавлен вручную или ИИ.
- **Граничные случаи:**
  - Повторное назначение уже привязанного тега идемпотентно (`200 OK`); если существующая связь имела `source = 'auto'`, а пользователь назначает её вручную, `source` обновляется на `'manual'`.
  - Повторное снятие отсутствующей на чате связи при существовании и чата, и тега в компании идемпотентно (`200 OK`).
  - Создание тега с уже существующим `slug` в компании → `409 Conflict`.
  - Удаление тега из справочника компании каскадно удаляет его привязки в `chat_tags`, не затрагивая чаты, сообщения, алерты и саммари.
  - Фильтрация по несуществующему `tag` / `tag_id` или при отсутствии совпадений → `200 OK` и пустой JSON-массив `[]` (никогда `null`).
  - Отключённый AI (`AI_API_KEY` пуст) не мешает созданию, назначению и фильтрации тегов.
- **Non-goals:**
  - Перевод `chats.status` во множественное поле (массив статусов).
  - Полнотекстовые отчёты и агрегации ROI/конверсий по тегам на `/analytics/dashboard`.
  - Массовые пакетные операции по смене тегов для списка из сотен чатов за один запрос.
  - Автоматическое создание новых тегов в справочнике компании силами LLM без подтверждения владельцем.
- **Наблюдаемые критерии приёмки:**
  1. Владелец создаёт тег компании и видит его в `GET /tags`; менеджер получает `403` на `POST /tags`, `PATCH /tags/:id`, `DELETE /tags/:id`.
  2. Назначение двух и более тегов одному чату сохраняет все теги в `GET /chats` и `GET /chats/:id`, не меняя `chats.status`.
  3. Менеджер не может просмотреть или изменить теги чата другого сотрудника (`404`/`403` по правилам компании и сотрудника).
  4. `GET /chats?tag=<slug>` и `GET /chats?exclude_tag=<slug>` корректно комбинируются с `status`, `employee_id`, `account_id`, `q`, `unanswered`, `problematic`.
  5. Удаление тега из справочника компании убирает его со всех чатов компании без ошибок целостности БД.

## 3. Технические требования

- **Идентификаторы и источники:** `companyID` и опциональный `EmployeeID` извлекаются через `h.requestAuth(c)` / `domain.ManagerEmployee(ctx, companyID)` (доверяем только проверенным JWT-клеймам; без JWT в dev-режиме `AUTH_REQUIRED=false` — `parseCompanyID`). Идентификаторы `:id` и `:tag_id` парсятся из URL-параметров как положительные `int64`.
- **Company scope:**
  - Все методы `TagRepository` принимают `companyID int64` и явно фильтруют `WHERE company_id = $1`.
  - Привязка/отвязка тега к чату проверяет в одной транзакции принадлежность чата компании через `chats JOIN accounts ON chats.account_id = accounts.id` (и `accounts.employee_id` для `manager`) и принадлежность тега той же компании (`tags.company_id = $1`).
  - AI-пайплайн при применении `suggested_tags` фильтрует предложенные slug по существующему справочнику `tags` конкретной `companyID`.
- **Затрагиваемые слои (Zone Impact Map):**
  - **In-Scope Zones (порядок выполнения):**
    1. `zone-domain-migrations`: новая миграция `migrations/000013_chat_tags.{up,down}.sql`, модель `internal/domain/tag.go` (`Tag`, `TagColor`, `ChatTagSource`, `ChatTag`), расширение `internal/domain/chat.go` (`Chat.Tags []Tag`, `ChatFilter.Tags []string`, `ChatFilter.ExcludeTags []string`).
    2. `zone-storage-postgres`: новый репозиторий `internal/storage/postgres/tag.go` (`TagStorage`), расширение `internal/storage/postgres/chat.go` (`ListByFilter` для фильтрации по `Tags`/`ExcludeTags` и подгрузки тегов чатов), тесты в `internal/storage/postgres/tag_test.go` и `internal/storage/postgres/chat_contact_test.go`.
    3. `zone-usecase`: расширение `internal/usecase/interfaces.go` (`TagRepository`, опциональное поле `SuggestedTags []string` в `AIAnalysisResult`), новый `internal/usecase/tag.go`, обновление `internal/usecase/chat.go` (`GetDetails` / `ListByFilter` возвращают теги, пустой слайс инициализируется как `[]`), опциональная интеграция с `ChatSummaryUsecase` / `AlertUsecase` для применения авто-тегов, unit-тесты в `internal/usecase/tag_test.go`.
    4. `zone-handler-api`: `internal/handler/tag.go`, расширение `internal/handler/handler.go` (роуты тегов и `parseChatFilter`), обновление `api/openapi.yaml`, тесты в `internal/handler/tag_test.go` и `internal/handler/rbac_test.go`.
    5. `zone-integrations`: расширение `internal/ai/prompt.go` и `internal/ai/parse.go` (`suggested_tags`) при включении авто-разметки тегами (опциональный шаг после основного API).
  - **Out of Scope (Do Not Touch):** `internal/telegram/`, `internal/config/`, `go.mod`, `go.sum`, `Dockerfile`, `docker-compose.yml`.
  - **Integration blocker:** подключение нового `usecase.NewTagUsecase` к `handler.Handler` и при необходимости к `summaryUsecase` затрагивает composition root `cmd/app/main.go`, который не входит в coder-зоны и выполняется отдельно на этапе интеграции.
- **Зависимости и интерфейсы:** `handler -> usecase -> domain`, `storage/postgres -> domain`, `ai -> usecase/domain`. Внешних сетевых зависимостей для ручных тегов нет.
- **Ошибки:**
  - Пустое/слишком длинное имя, невалидный `slug`/`color`, некорректный ID → `domain.ErrValidation` → `400 Bad Request`.
  - Попытка `manager` создать/изменить/удалить тег в справочнике или доступ к чужому чату/компании → `domain.ErrForbidden` → `403 Forbidden`.
  - Не найден чат или тег в пределах компании → `domain.ErrNotFound` → `404 Not Found`.
  - Дубликат `slug` в компании → `domain.ErrConflict` (`23505` в `mapPgError`) → `409 Conflict`.
- **Транзакционность:** прикрепление/снятие тега к чату выполняется в транзакции с блокировкой/проверкой существования строки чата и тега одной компании; чтение списков и фильтров — read-only запросы без длительных транзакций.
- **Идемпотентность:** `PUT /chats/:id/tags/:tag_id` (`ON CONFLICT (chat_id, tag_id) DO UPDATE ...`) и `DELETE /chats/:id/tags/:tag_id` идемпотентны; `POST /tags` возвращает `409 Conflict` при повторном `slug`.
- **Фоновые задачи:** отдельные воркеры не требуются; возможные авто-теги применяются внутри уже существующей очереди `summaryUsecase` по аналогии с `ApplyAIAnalysis`.
- **Таймауты и внешние отказы:** `ctx` HTTP-запроса пробрасывается в `usecase` и PostgreSQL; ошибка применения AI-тегов логируется как частичный успех и не отменяет сохранение уже сформированного саммари.
- **Открытые вопросы:** нет (решения зафиксированы: лимиты настраиваются компанией через `max_tags_per_company` и `max_tags_per_chat`; ручное снятие AI-тега ставит `muted`; справочник тегов компании передаётся в LLM динамически в `AnalyzeChatInput.AvailableTags`).
- **Ожидаемые проверки:** `go fmt ./...`, `go vet ./...`, `go test -race -count=1 ./...`, `go build ./...`, проверка обратимости миграций `000013` (`up -> down -> up`), живые интеграционные тесты PostgreSQL для `company_id` и RBAC `owner`/`manager`, контрактные тесты `httptest` + обновление `api/openapi.yaml`.

## 4. Контракты

### 4.1. `GET /tags`
- **Метод и путь:** `GET /tags`
- **Path/query-параметры:** `company_id` (optional, positive int, default `1` только без JWT в dev-режиме).
- **Request body:** нет.
- **Response body:** JSON-массив `[]Tag` (никогда `null`), элементы `{ "id": int64, "company_id": int64, "name": string, "slug": string, "color": string, "created_at": string }`, сортировка по `name ASC, id ASC`.
- **Success status:** `200 OK`.
- **Ошибки:** `400` (`ErrValidation`), `401` (без токена при `AUTH_REQUIRED=true`), `500`.
- **Совместимость:** новый endpoint, существующих клиентов не ломает.

### 4.2. `POST /tags` (только `owner`)
- **Метод и путь:** `POST /tags`
- **Path/query-параметры:** `company_id` (optional в dev-режиме).
- **Request body:** `{ "name": string, "slug"?: string, "color"?: "slate"|"blue"|"emerald"|"amber"|"red"|"violet"|"orange" }` (`name` обязателен, 1..64 символа после trim; если `slug` не задан, вычисляется на сервере из `name`).
- **Response body:** созданный объект `Tag`.
- **Success status:** `201 Created`.
- **Ошибки:** `400` (`ErrValidation`), `401`, `403` (если роль не `owner`), `409` (`slug` уже существует в компании), `500`.
- **Совместимость:** новый endpoint.

### 4.3. `PATCH /tags/:id` (только `owner`)
- **Метод и путь:** `PATCH /tags/:id`
- **Path/query-параметры:** `:id` (positive `int64`).
- **Request body:** `{ "name"?: string, "color"?: string }` (должно быть задано хотя бы одно поле).
- **Response body:** обновлённый объект `Tag`.
- **Success status:** `200 OK`.
- **Ошибки:** `400` (`ErrValidation`), `401`, `403`, `404` (тег не найден в компании), `409` (конфликт `slug`, если обновляется), `500`.
- **Совместимость:** новый endpoint.

### 4.4. `DELETE /tags/:id` (только `owner`)
- **Метод и путь:** `DELETE /tags/:id`
- **Path/query-параметры:** `:id` (positive `int64`).
- **Request body:** нет.
- **Response body:** `{ "status": "deleted" }`.
- **Success status:** `200 OK`.
- **Ошибки:** `400`, `401`, `403`, `404` (тег не найден в компании), `500`.
- **Совместимость:** новый endpoint.

### 4.5. `PUT /chats/:id/tags/:tag_id` и `DELETE /chats/:id/tags/:tag_id`
- **Метод и путь:** `PUT /chats/:id/tags/:tag_id` (прикрепить тег к чату), `DELETE /chats/:id/tags/:tag_id` (снять тег с чата).
- **Path/query-параметры:** `:id` (`chat_id`, positive `int64`), `:tag_id` (`tag_id`, positive `int64`).
- **Request body:** нет.
- **Response body:** `{ "status": "attached" }` для `PUT`; `{ "status": "detached" }` для `DELETE`.
- **Success status:** `200 OK` (оба вызова идемпотентны).
- **Ошибки:** `400` (невалидный `:id` или `:tag_id`), `401`, `403` (менеджер пытается менять теги чужого чата), `404` (чат или тег не найден в компании), `500`.
- **Совместимость:** новые endpoints; доступны ролям `owner` и `manager` (в границах чатов своего `employee_id`).

### 4.6. Расширение `GET /chats` и `GET /chats/:id`
- **Метод и путь:** `GET /chats`, `GET /chats/:id`.
- **Новые query-параметры в `GET /chats`:**
  - `tag`: строковый `slug` (допустимо повторять параметр или передавать через запятую; фильтрация через пересечение/существование тега, пустое значение игнорируется; невалидный `slug` → `400`).
  - `exclude_tag`: строковый `slug` (исключает чаты, содержащие указанный тег, например `exclude_tag=личное`; пустое значение игнорируется).
- **Изменения Response body:** в элементах `GET /chats` и в ответе `GET /chats/:id` добавляется поле `"tags": Tag[]` (для обратной совместимости всегда возвращается массив `[]`, никогда `null`).
- **Совместимость:** полностью обратно совместимо для существующих клиентов, игнорирующих новые поля.
- **Внутренние Go-интерфейсы (`internal/usecase/interfaces.go`):** новый `TagRepository` (`Create`, `ListByCompany`, `GetByID`, `Update`, `Delete`, `AttachToChat`, `DetachFromChat`, `ListByChatIDs`), а также `AIAnalysisResult.SuggestedTags []string` (опционально для AI-этапа).

## 5. Схема БД

- **Используемые существующие таблицы:**
  - `companies` (`id`) — владелец тега.
  - `accounts` (`id`, `company_id`, `employee_id`) — изоляция компании и сотрудника для чатов.
  - `chats` (`id`, `account_id`, `status`) — целевой чат для привязки тегов.
- **Новые таблицы и миграции:**
  - `migrations/000013_chat_tags.up.sql`
  - `migrations/000013_chat_tags.down.sql`
- **Столбцы:**
  - Таблица `tags`:
    - `id BIGSERIAL PRIMARY KEY`
    - `company_id BIGINT NOT NULL`
    - `name VARCHAR(64) NOT NULL`
    - `slug VARCHAR(64) NOT NULL`
    - `color VARCHAR(16) NOT NULL DEFAULT 'slate'`
    - `created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`
  - Таблица `chat_tags`:
    - `chat_id BIGINT NOT NULL`
    - `tag_id BIGINT NOT NULL`
    - `source VARCHAR(16) NOT NULL DEFAULT 'manual'`
    - `state VARCHAR(16) NOT NULL DEFAULT 'active'` (`'active'` | `'muted'`)
    - `created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`
  - Изменения `companies`: добавление `max_tags_per_company INT NOT NULL DEFAULT 100` и `max_tags_per_chat INT NOT NULL DEFAULT 20` (редактируются через `PATCH /companies/:id`).
- **Ключи:**
  - `tags.company_id -> companies(id) ON DELETE CASCADE`
  - `chat_tags PRIMARY KEY (chat_id, tag_id)`
  - `chat_tags.chat_id -> chats(id) ON DELETE CASCADE`
  - `chat_tags.tag_id -> tags(id) ON DELETE CASCADE`
- **Ограничения:**
  - `UNIQUE (company_id, slug)` в `tags`
  - `CHECK (char_length(btrim(name)) BETWEEN 1 AND 64)` и `CHECK (char_length(slug) BETWEEN 1 AND 64)` в `tags`
  - `CHECK (color IN ('slate', 'blue', 'emerald', 'amber', 'red', 'violet', 'orange'))` в `tags`
  - `CHECK (source IN ('manual', 'auto'))` и `CHECK (state IN ('active', 'muted'))` в `chat_tags`
  - `CHECK (max_tags_per_company BETWEEN 1 AND 500)` и `CHECK (max_tags_per_chat BETWEEN 1 AND 100)` в `companies`
- **Индексы:**
  - `idx_tags_company_name` на `tags (company_id, name, id)` для быстрого вывода справочника компании.
  - `idx_chat_tags_tag_id_chat_id` на `chat_tags (tag_id, chat_id)` для фильтрации `GET /chats?tag=...` и `exclude_tag`.
- **Company scope и связи:** `tags` напрямую привязана к `companies.id`; `chat_tags` не имеет собственного поля `company_id`, поэтому изоляция обеспечивается проверкой на уровне `usecase`/`storage` в одном SQL-запросе через `chats -> accounts.company_id = tags.company_id` (межкомпанийные привязки невозможны).
- **Up/down-стратегия:** `000013_chat_tags.up.sql` создаёт таблицы и индексы с `IF NOT EXISTS`; `000013_chat_tags.down.sql` удаляет `DROP TABLE IF EXISTS chat_tags;` и затем `DROP TABLE IF EXISTS tags;`.
- **Существующие данные:** не затрагиваются (таблица `chats` и колонка `chats.status` не изменяются, существующие диалоги автоматически имеют пустой список тегов `[]`).
