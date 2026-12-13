# RFC 09: Векторный и полнотекстовый поиск (pgvector + Elasticsearch) по сообщениям

- **Status:** Draft
- **Date:** 2026-12-06
- **Owner:** TeleCorp Analytics

## 1. Фича

Руководитель и менеджер могут искать диалоги и конкретные сообщения не только по точному совпадению подстроки, но и по морфологии/синонимам (полнотекстовый поиск Elasticsearch/OpenSearch) и по смыслу запроса (векторный семантический поиск), получая релевантные фрагменты переписки с переходом в нужный чат.

## 2. Бизнес-требования

- **Пользовательские сценарии:**
  - Пользователь вводит смысловой или нечёткий запрос (например, *«клиент просит отсрочку платежа»* или *«жалоба на доставку в пятницу»*) и получает список найденных диалогов с подсветкой релевантных сообщений.
  - Если внешние поисковые движки (Elasticsearch/OpenSearch или embedding API) не настроены в `.env`, поиск деградирует до текущего PostgreSQL `pg_trgm` (`GET /chats?q=...`) без падения сервера.
- **Роли и права:**
  - `owner`: поиск по всем сообщениям и чатам своей компании (`company_id`).
  - `manager`: поиск строго ограничен сообщениями из чатов аккаунтов его `employee_id`.
  - Межкомпанийные и межсотрудниковые утечки фрагментов сообщений или векторов запрещены.
- **Разрешённые и запрещённые действия:**
  - При фильтрации и ранжировании `company_id` (и `employee_id` для `manager`) применяется **до** возврата топ-K результатов (pre-filtering), а не пост-фильтрацией после выборки топ-K.
  - Индексация новых и обновлённых сообщений выполняется асинхронно после коммита сообщений в PostgreSQL и не должна блокировать `SyncAccount`.
  - В ответы поиска не попадают секреты или технические поля сессий.
- **Граничные случаи:**
  - Пустой поисковый запрос → `400 Bad Request` на `/search/messages`.
  - Нет совпадений → `200 OK` и `[]`.
  - Недоступность Elasticsearch или embedding-провайдера при запросе: гибридный поиск возвращает ошибку `503` (или в режиме `mode=auto` автоматически падает на PostgreSQL fallback с пометкой `degraded: true` в метаданных ответа).
  - Дублирующиеся события индексации для одного `message_id` идемпотентно перезаписывают документ/эмбеддинг.
- **Non-goals:**
  - Поиск по голосовым сообщениям (STT) и содержимому PDF/фото (OCR) в рамках этого RFC.
  - Перенос основного хранилища сообщений из PostgreSQL в Elasticsearch (PostgreSQL остаётся источником истины).
- **Наблюдаемые критерии приёмки:**
  1. Поиск по словоформам («договоры» находит «договору» и «договор») через Elasticsearch возвращает релевантные сообщения с фрагментом текста и `chat_id`.
  2. Семантический поиск («проблемы с оплатой») находит диалог со словами «не проходит платёж по карте».
  3. Менеджер никогда не видит в выдаче сообщения чужого менеджера или чужой компании.
  4. При отключённых `ELASTICSEARCH_URL` и `EMBEDDING_MODEL` сервер запускается и отвечает штатно.

## 3. Технические требования

- **Идентификаторы и источники:** `companyID` и `EmployeeID` из `AuthClaims` / `parseCompanyID`; индексируемые сущности берут `company_id` и `account_id` из PostgreSQL (`messages -> chats -> accounts`).
- **Company scope:**
  - В PostgreSQL (`pgvector`): `message_embeddings` хранит `company_id` и проверяет `JOIN chats/accounts` с фильтром `a.company_id = $1` и `($2::bigint IS NULL OR a.employee_id = $2)`.
  - В Elasticsearch: каждый документ в индексе `telecorp_messages` содержит `company_id`, `account_id`, `employee_id`, `chat_id`, `message_id`; каждый поисковый запрос обязательно включает `term` filter по `company_id` (и `employee_id` для `manager`).
- **Затрагиваемые слои (Zone Impact Map):**
  - **In-Scope Zones (порядок выполнения):**
    1. `zone-domain-migrations`: миграция `000014_message_search_vectors.{up,down}.sql` (таблицы `message_embeddings` + `search_index_outbox`), доменные модели `internal/domain/search.go`.
    2. `zone-storage-postgres`: `internal/storage/postgres/search.go` (векторный поиск / outbox-очередь), интеграция записи outbox-событий при импорте сообщений в `telegram_sync.go` / `message.go`.
    3. `zone-integrations`: новый пакет или адаптер в `internal/search/` (Elasticsearch HTTP-клиент + OpenAI-compatible embeddings client по шаблону `internal/ai/`, с таймаутами и контекстом).
    4. `zone-usecase`: `internal/usecase/interfaces.go` (`MessageSearchEngine`, `EmbeddingClient`, `SearchOutboxRepository`), `internal/usecase/search.go` (гибридное слияние RRF — Reciprocal Rank Fusion, RBAC-проверки, фоновый воркер индексации + backfill).
    5. `zone-handler-api`: `internal/handler/search.go`, роут `GET /search/messages` и `POST /search/reindex` (ownerOnly), обновление `api/openapi.yaml`.
  - **Out of Scope / Integration Blockers (требуется явное разрешение по AGENTS.md #7):**
    - Добавление контейнера Elasticsearch/OpenSearch и/или образа `pgvector/pgvector:pg16` в `docker-compose.yml` и `Dockerfile`.
    - Новые конфиги в `internal/config/` (`ELASTICSEARCH_URL`, `ELASTICSEARCH_API_KEY`, `EMBEDDING_API_BASE_URL`, `EMBEDDING_API_KEY`, `EMBEDDING_MODEL`, `EMBEDDING_DIMENSIONS`).
    - Подключение воркера и хендлера в `cmd/app/main.go`.
    - Добавление драйвера `pgvector-go` в `go.mod` (Elasticsearch HTTP API допустимо вызывать через `net/http` без тяжёлого SDK).
- **Ошибки:** пустой `q` или невалидный `mode` → `domain.ErrValidation` (`400`); сбой/отключение поисковых бэкендов при явном `mode=vector|elastic` → `domain.ErrUnavailable` / `domain.ErrBadGateway` (`503`/`502`).
- **Транзакционность и идемпотентность:** запись сообщений и событий в `search_index_outbox` происходит в одной PostgreSQL-транзакции; индексация в ES и upsert вектора идемпотентны по `message_id`.
- **Фоновые задачи:** outbox-воркер с graceful shutdown по `appCtx.Done()`, пакетной обработкой (batch 50–100 сообщений) и backoff при временной ошибке.
- **Таймауты и внешние отказы:** жёсткие таймауты на HTTP-запросы в Elasticsearch и Embedding API (например, 5–10s на поиск, 30s на batch-индексацию).
- **Принятое архитектурное решение (pgvector vs dense_vector в Elasticsearch):** выбираем **хранение и BM25-текста, и `dense_vector` (HNSW kNN) внутри Elasticsearch/OpenSearch**, оставляя PostgreSQL на стандартном образе `postgres:16-alpine` как источник истины + очередь `search_index_outbox`. Причина: раз для морфологического полнотекстового поиска всё равно поднимается Elasticsearch/OpenSearch, единый поисковый индекс позволяет выполнять гибридный запрос (BM25 + kNN + RRF) и `company_id`/`employee_id` pre-filtering в одном движке без пересборки/миграции образа PostgreSQL и без двойной синхронизации между `pgvector` и ES.
- **Открытые вопросы:**
  1. Выбираем ли Elasticsearch (single-node) или более лёгкий OpenSearch под лимит RAM локальной машины?
  2. Какую модель эмбеддингов и размерность (`1536` для `text-embedding-3-small` или иную) фиксируем в конфиге по умолчанию?
- **Ожидаемые проверки:** unit-тесты RRF и RBAC в `usecase`, mock HTTP-тесты Elasticsearch/embeddings, интеграционные тесты PostgreSQL на `000014` миграцию и `company_id` изоляцию, `go test -race ./...`, `docker compose config -q`.

## 4. Контракты

- **Метод и путь:** `GET /search/messages`
- **Path/query-параметры:**
  - `q`: string, required, 1..500 символов после trim.
  - `mode`: `"hybrid" | "elastic" | "vector" | "auto"`, optional, default `"auto"`.
  - `account_id`, `employee_id`, `chat_id`: optional positive `int64`.
  - `from`, `to`: optional `YYYY-MM-DD`.
  - `limit`: optional `1..50`, default `20`.
- **Response body:**
  - `{ "mode_used": string, "degraded": bool, "items": [{ "chat_id": int64, "message_id": int64, "account_id": int64, "contact_name": string, "snippet": string, "sent_at": string, "score": float64 }] }` (`items` всегда `[]`, никогда `null`).
- **Success status:** `200 OK`.
- **Ошибки:** `400` (`ErrValidation`), `401`, `403`, `502`, `503`.
- **Дополнительный admin-метод:** `POST /search/reindex` (только `owner`, ставит переиндексацию сообщений своей компании в outbox → `202 Accepted`).
- **Совместимость:** существующий `GET /chats?q=...` сохраняется без изменений.

## 5. Схема БД

- **Используемые существующие таблицы:** `messages`, `chats`, `accounts`, `contacts`.
- **Новые таблицы и миграции:** `migrations/000014_message_search_outbox.{up,down}.sql` (таблица `search_index_outbox` для гарантированной асинхронной доставки новых и обновлённых сообщений в Elasticsearch/OpenSearch; образ `postgres:16-alpine` не меняется).
- **Столбцы:**
  - `search_index_outbox`: `id BIGSERIAL PRIMARY KEY`, `company_id BIGINT NOT NULL`, `message_id BIGINT NOT NULL`, `attempts INT NOT NULL DEFAULT 0`, `next_retry_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`, `last_error TEXT`, `created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`.
- **Ключи и ограничения:** `message_id -> messages(id) ON DELETE CASCADE`, `company_id -> companies(id) ON DELETE CASCADE`, `UNIQUE (message_id)` в `search_index_outbox`.
- **Индексы:** `idx_search_outbox_pending ON search_index_outbox (next_retry_at, id)`.
- **Company scope и связи:** `company_id` хранится в `search_index_outbox` и в документах индекса Elasticsearch (`company_id`, `account_id`, `employee_id`, `chat_id`, `message_id`, `text`, `embedding` `dense_vector`), где каждый поисковый запрос фильтрует `company_id` (и `employee_id` для `manager`) на уровне pre-filter.
- **Up/down-стратегия:** `up` создаёт `search_index_outbox` и индекс идемпотентно; `down` удаляет `search_index_outbox`.
- **Существующие данные:** не затрагиваются; исторические сообщения догружаются через `POST /search/reindex`.
