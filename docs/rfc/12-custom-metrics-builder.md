# RFC 12: Отдельная вкладка «Метрики» и конструктор аналитических виджетов

- **Status:** Draft
- **Date:** 2026-12-06
- **Owner:** TeleCorp Analytics

## 1. Фича

В интерфейсе появляется отдельная вкладка «Метрики» с конструктором пользовательских метрик и графиков. Руководитель может выбирать показатели, группировки (по дням, неделям, сотрудникам, аккаунтам, статусам, тегам), фильтры и тип отображения (KPI-карточка, график, таблица), а также сохранять настроенные виджеты на вкладке. Перетаскивание виджетов на главном дашборде и его открытие после входа — [отдельная задача на будущее](../wave3_backlog.md#на-будущее--настраиваемый-главный-дашборд).

## 2. Бизнес-требования

- **Пользовательские сценарии:**
  - Владелец открывает вкладку «Метрики» (`/metrics`) и нажимает «Добавить виджет».
  - В конструкторе выбирает:
    - **Показатель (metric):** входящие сообщения, исходящие, всего сообщений, активные чаты, новые контакты, среднее/максимальное время ответа, доля просроченных чатов, количество алертов, количество чатов;
    - **Разрез / группировка (group_by):** без группировки (итоговое KPI), по дням (`day`), по неделям (`week`), по сотрудникам (`employee`), по аккаунтам (`account`), по статусам (`status`), по тегам (`tag`, при наличии RFC 07);
    - **Фильтры:** период (`from`, `to`), конкретные сотрудники/аккаунты/статусы/типы алертов;
    - **Визуализация (`chart_type`):** `kpi`, `bar`, `line`, `table`.
  - Конструктор показывает превью в реальном времени (через `POST /metrics/query`) и позволяет сохранить виджет на доску (`POST /metrics/widgets`), поменять его настройки или экспортировать таблицу в CSV.
- **Роли и права:**
  - `owner` (и будущая роль `analyst` после её включения в доменную модель): полный доступ к конструктору, выполнению запросов и сохранению/удалению виджетов компании.
  - `manager`: доступ к конструктору метрик/алертов закрыт (`403 Forbidden`), как и на `/analytics/dashboard` и `/analytics/accounts`.
- **Разрешённые и запрещённые действия:**
  - Конструктор работает строго через **белый список (allowlist)** допустимых метрик, группировок и фильтров на сервере. Передача произвольного SQL или выражений с клиента категорически запрещена.
  - Расчёт выполняется строго в пределах `company_id` и в часовом поясе компании (`companies.timezone`).
  - Все запросы ограничены максимальным диапазоном дат (например, до 366 дней) и лимитом строк группировки (например, до 200), чтобы тяжёлый запрос не перегружал PostgreSQL.
- **Граничные случаи:**
  - Нет данных за период → `200 OK` с нулями / пустым `series: []` (никогда `null`).
  - Несовместимая пара `metric + group_by` (например, `alerts_count` + `group_by=tag` или недопустимая комбинация) → `400 Bad Request` с понятным описанием.
  - `from > to` или диапазон > 366 дней → `400 Bad Request`.
- **Non-goals:**
  - Написание пользователем произвольных SQL-запросов или формул-выражений.
  - Фоновая генерация PDF-отчётов или рассылка на почту.
- **Наблюдаемые критерии приёмки:**
  1. Владелец на вкладке «Метрики» строит график «Среднее время ответа по сотрудникам за 30 дней» и видит корректные значения в секундах/минутах.
  2. При сохранении виджета он остаётся на вкладке после перезагрузки страницы.
  3. Менеджер получает `403` на `POST /metrics/query` и `POST /metrics/widgets`.
  4. Попытка подставить неизвестное имя метрики/группировки или SQL-инъекцию возвращает `400 Bad Request`.

## 3. Технические требования

- **Идентификаторы и источники:** `companyID` и `UserID` из `AuthClaims` / `parseCompanyID`; проверка `RoleOwner` через `h.RequireRole(domain.RoleOwner)`.
- **Company scope:** каждый SQL-запрос в `MetricsQueryStorage` джойнит `accounts` / `companies` и фильтрует `WHERE a.company_id = $1`.
- **Затрагиваемые слои (Zone Impact Map):**
  - **In-Scope Zones (порядок выполнения):**
    1. `zone-domain-migrations`: миграция `000017_custom_metrics.{up,down}.sql` (таблица `metric_widgets`), модели `internal/domain/custom_metrics.go` (`MetricType`, `MetricGroupBy`, `MetricQuery`, `MetricSeriesPoint`, `MetricWidget`).
    2. `zone-storage-postgres`: `internal/storage/postgres/custom_metrics.go` (allowlist-генератор параметризованных SQL-запросов к `messages`, `chats`, `account_daily_stats`, `alerts` + CRUD `metric_widgets`), тесты.
    3. `zone-usecase`: `internal/usecase/interfaces.go` (`CustomMetricsRepository`), `internal/usecase/custom_metrics.go` (валидация комбинаций `metric + group_by`, проверка диапазона дат и часового пояса компании), unit-тесты.
    4. `zone-handler-api`: `internal/handler/custom_metrics.go` (`POST /metrics/query`, `GET/POST /metrics/widgets`, `PATCH/DELETE /metrics/widgets/:id`), обновление `api/openapi.yaml`, тесты.
    5. Frontend: новая страница `frontend/src/features/metrics/MetricsBuilderPage.tsx`, маршрут `/metrics` в `App.tsx` и пункт меню в `AppShell.tsx`.
  - **Out of Scope (Do Not Touch):** `internal/telegram/`, `internal/ai/`, `internal/config/`, `go.mod`, `go.sum`, `Dockerfile`, `docker-compose.yml`.
  - **Integration blocker:** регистрация `CustomMetricsUsecase` в `cmd/app/main.go`.
- **Ошибки:** неизвестная метрика/группировка/фильтр, невалидный период или превышение лимита виджетов → `domain.ErrValidation` (`400`); виджет не найден → `domain.ErrNotFound` (`404`); доступ не-owner → `domain.ErrForbidden` (`403`).
- **Транзакционность и идемпотентность:** `POST /metrics/query` — read-only; CRUD виджетов использует стандартный scope `company_id`.
- **Фоновые задачи и таймауты:** фоновые воркеры не требуются; SQL-запрос выполняется с контекстным таймаутом (например, 10s).
- **Открытые вопросы:**
  1. Нужно ли поддерживать в конструкторе составные формулы (например, отношение `messages_out / messages_in`) как заранее зашитые безопасные метрики?
  2. Нужен ли лимит сохранённых виджетов на компанию (например, 30 виджетов)?
- **Ожидаемые проверки:** unit-тесты валидации всех комбинаций allowlist и защиты от недопустимых полей, интеграционные тесты PostgreSQL на группировки и таймзоны, `go test -race ./...`, `npm run typecheck && npm run lint && npm run test -- --run`.

## 4. Контракты

### 4.1. `POST /metrics/query` (preview / расчёт метрики)
- **Метод и путь:** `POST /metrics/query`
- **Request body:**
  ```json
  {
    "metric": "messages_in|messages_out|total_messages|active_chats|new_contacts|avg_response_time|unanswered_chats|alerts_count|chats_count",
    "group_by": "none|day|week|employee|account|status|alert_type|tag",
    "from": "2026-11-01",
    "to": "2026-11-30",
    "filters": {
      "employee_ids": [1],
      "account_ids": [2],
      "statuses": ["negotiation"],
      "alert_types": ["no_reply"]
    }
  }
  ```
- **Response body:** `{ "metric": string, "unit": "count|seconds", "total": float64, "series": [{ "key": string, "label": string, "value": float64 }] }` (`series` всегда `[]`, никогда `null`; длительности возвращаются в наносекундах или секундах согласно единому формату проекта — для длительностей `avg_response_time` в наносекундах `int64`, адаптируемых существующим `durationToSeconds`).
- **Success status:** `200 OK`.
- **Ошибки:** `400`, `401`, `403`, `500`.

### 4.2. `GET /metrics/widgets`, `POST /metrics/widgets`, `PATCH /metrics/widgets/:id`, `DELETE /metrics/widgets/:id`
- **Request body (`POST`):** `{ "title": string, "chart_type": "kpi|bar|line|table", "position"?: int, "query": MetricQuery }`.
- **Response body (`GET`):** `[]MetricWidget` (никогда `null`).
- **Success status:** `200 OK` / `201 Created`.
- **Ошибки:** `400`, `401`, `403`, `404`.
- **Совместимость:** существующие `/analytics/dashboard`, `/analytics/accounts` и `/metrics` (Prometheus) не затрагиваются; во избежание коллизии с Prometheus `GET /metrics` в Go-роутере, новые эндпоинты конструктора размещаются под префиксом `/analytics/custom/...` или `/metrics/query` и `/metrics/widgets`.

## 5. Схема БД

- **Используемые существующие таблицы:** `companies`, `employees`, `accounts`, `account_daily_stats`, `chats`, `messages`, `alerts`.
- **Новые таблицы и миграции:** `migrations/000017_custom_metrics.{up,down}.sql`.
- **Столбцы (`metric_widgets`):**
  - `id BIGSERIAL PRIMARY KEY`
  - `company_id BIGINT NOT NULL`
  - `title VARCHAR(120) NOT NULL`
  - `chart_type VARCHAR(16) NOT NULL`
  - `position INT NOT NULL DEFAULT 0`
  - `query_config JSONB NOT NULL`
  - `created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`
  - `updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`
- **Ключи и ограничения:** `company_id -> companies(id) ON DELETE CASCADE`, `CHECK (chart_type IN ('kpi', 'bar', 'line', 'table'))`, `CHECK (char_length(btrim(title)) BETWEEN 1 AND 120)`.
- **Индексы:** `idx_metric_widgets_company_pos ON metric_widgets (company_id, position, id)`.
- **Company scope и связи:** `metric_widgets.company_id -> companies.id`; все запросы конструктора выполняются только с фильтром `company_id`.
- **Up/down-стратегия:** `up` создаёт `metric_widgets` и индекс; `down` выполняет `DROP TABLE IF EXISTS metric_widgets;`.
- **Существующие данные:** не затрагиваются.
