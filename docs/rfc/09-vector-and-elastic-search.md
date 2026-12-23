# RFC 09: Полнотекстовый и векторный поиск по сообщениям (OpenSearch)

- **Status:** Ready — открытые вопросы закрыты 2026-12-14
- **Date:** 2026-12-06, обновлён 2026-12-14
- **Owner:** TeleCorp Analytics

## 1. Фича

Руководитель и менеджер ищут сообщения не только по точной подстроке, но и по словоформам (полнотекстовый поиск OpenSearch) и по смыслу запроса (векторный поиск по эмбеддингам). В выдаче — релевантные фрагменты переписки со ссылкой на нужный чат.

## 2. Бизнес-требования

- **Пользовательские сценарии:**
  - Пользователь вводит смысловой или нечёткий запрос (например, *«клиент просит отсрочку платежа»* или *«жалоба на доставку в пятницу»*) и получает список сообщений с фрагментом текста и `chat_id` для перехода в чат.
  - Владелец после первого включения поиска или смены модели эмбеддингов запускает переиндексацию истории своей компании.
  - Если OpenSearch не настроен или недоступен, поиск в режиме `auto` отвечает через PostgreSQL `pg_trgm` с пометкой `degraded: true`; сервер не падает.
  - Если эмбеддинги отключены или провайдер эмбеддингов недоступен, продолжает работать полнотекстовый поиск.
- **Роли и права:**
  - `owner`: поиск по сообщениям всех аккаунтов своей компании (`company_id`).
  - `manager`: поиск только по сообщениям чатов тех аккаунтов, которые закреплены за ним на момент запроса.
  - Утечки сообщений, фрагментов и векторов между компаниями и между менеджерами запрещены, в том числе после передачи аккаунта другому сотруднику.
  - `POST /search/reindex` доступен только `owner`.
- **Разрешённые и запрещённые действия:**
  - Ограничения по компании и аккаунтам применяются в OpenSearch до отбора топ-K (pre-filtering), а не пост-фильтрацией после выборки.
  - Индексация выполняется асинхронно после коммита сообщения в PostgreSQL и не блокирует `SyncAccount`.
  - PostgreSQL остаётся источником истины: выдача собирается из PostgreSQL по `message_id`, найденным в OpenSearch, с теми же ограничениями доступа. Сообщение, которого уже нет в PostgreSQL или которое недоступно пользователю, в выдачу не попадает.
  - Текст сообщений и поисковых запросов уходит провайдеру эмбеддингов без псевдонимизации (RFC 13 её не покрывает). Компания, которой это не подходит, указывает локальную модель (например, `bge-m3` через Ollama или vLLM) или отключает эмбеддинги (`EMBEDDING_MODEL=none`).
  - В ответы не попадают секреты, технические поля сессий и векторы.
  - Поиск с JWT записывается в журнал доступа (`access_logs`, действие `search_messages`) до отправки ответа: по одной записи на каждый чат, сообщения которого попали в выдачу. Текст запроса в журнал не пишется. Если запись не удалась, выдача не отправляется (`500`). Пустая выдача и Dev Session без токена не записываются.
- **Граничные случаи:**
  - Пустой после trim или длиннее 500 символов `q`, неизвестный `mode`, некорректные фильтры → `400`.
  - Нет совпадений → `200 OK` и `items: []`.
  - Явный `mode=fulltext|vector|hybrid` при отключённом или недоступном бэкенде → `503`; некорректный ответ бэкенда → `502`.
  - `mode=auto`: `hybrid`, если доступны OpenSearch и эмбеддинги; при отказе или отключении эмбеддингов — `fulltext`; при отказе или отключении OpenSearch — PostgreSQL. При деградации ответ содержит `degraded: true` и фактический `mode_used`.
  - Повторное событие индексации для одного `message_id` идемпотентно перезаписывает документ.
  - Провайдер вернул вектор длины, отличной от `EMBEDDING_DIMENSIONS`: документ индексируется без вектора, событие остаётся в очереди с ошибкой.
  - Провайдер отклонил отдельный текст: без вектора остаётся только это сообщение, остальные сообщения пачки получают векторы.
  - Индекс удалили при работающем сервере: воркер пересоздаёт его с маппингом RFC, историю возвращает `POST /search/reindex`. До пересоздания явные режимы отвечают `503`, `auto` — через PostgreSQL.
  - Смена `EMBEDDING_MODEL` или `EMBEDDING_DIMENSIONS`: приложение создаёт новый индекс, векторы разных моделей не смешиваются. До переиндексации история в выдаче неполная.
  - Передача аккаунта другому менеджеру действует на выдачу сразу, без переиндексации.
  - У менеджера нет аккаунтов → `200 OK` и `items: []` без обращения к OpenSearch.
- **Non-goals:**
  - Поиск по голосовым сообщениям (STT) и содержимому PDF/фото (OCR).
  - Перенос основного хранилища сообщений из PostgreSQL в OpenSearch.
  - Псевдонимизация текста перед отправкой на эмбеддинги.
  - Особые правила индексации подтверждённых личных чатов (второй этап RFC 07). До них личные чаты индексируются наравне с остальными и подчиняются тем же правам доступа.
  - Автоматическое удаление старого индекса после смены модели и физическая очистка документов удалённых сообщений (такие документы отсекаются при сборке выдачи из PostgreSQL).
  - Интерфейс поиска во фронтенде.
- **Наблюдаемые критерии приёмки:**
  1. Запрос «договоры» находит сообщения со словами «договору» и «договор» (русская морфология) и возвращает фрагмент текста и `chat_id`.
  2. При включённых эмбеддингах запрос «проблемы с оплатой» находит сообщение «не проходит платёж по карте».
  3. Менеджер не видит в выдаче сообщения чужого менеджера и чужой компании. После передачи аккаунта прежний менеджер сразу перестаёт находить его сообщения, а новый — находит.
  4. Без `OPENSEARCH_URL` сервер стартует, `GET /search/messages` в режиме `auto` отвечает через PostgreSQL с `degraded: true`, явные режимы отвечают `503`.
  5. С `EMBEDDING_MODEL=none` или без ключа эмбеддингов работает полнотекстовый поиск, `mode=vector` отвечает `503`.
  6. `POST /search/reindex` от владельца ставит все сообщения его компании в очередь и отвечает `202`; от менеджера — `403`.
  7. После поиска с JWT в `access_logs` есть записи `search_messages` по чатам выдачи; при отказе журнала ответ `500` без сообщений.

## 3. Технические требования

- **Решения по открытым вопросам (2026-12-14):**
  1. Поисковый движок — **OpenSearch**: single-node для локального окружения, образ `opensearchproject/opensearch:3.6.0` (первая LTS-ветка 3.x). Elasticsearch не используется.
  2. Эмбеддинги по умолчанию — `text-embedding-3-small`, размерность `1536`. Модель, размерность, адрес и ключ провайдера задаются конфигом, модель меняется без правок кода:
     - `EMBEDDING_MODEL` — default `text-embedding-3-small`; значение `none` отключает векторный поиск;
     - `EMBEDDING_DIMENSIONS` — default `1536`, целое `1..4096`;
     - `EMBEDDING_API_BASE_URL` — по умолчанию значение `AI_API_BASE_URL` (а если и оно пустое — `https://api.openai.com/v1`);
     - `EMBEDDING_API_KEY` — по умолчанию значение `AI_API_KEY`. Пустой итоговый ключ отключает эмбеддинги, как пустой `AI_API_KEY` отключает AI.

     Для компаний, которые не хотят отправлять переписку во внешний API, — локальная `bge-m3` (размерность `1024`) через Ollama или vLLM: `EMBEDDING_API_BASE_URL=http://<host>:11434/v1` (Ollama) или адрес vLLM, `EMBEDDING_MODEL=bge-m3` (в vLLM — имя модели на сервере, например `BAAI/bge-m3`), `EMBEDDING_DIMENSIONS=1024`, `EMBEDDING_API_KEY` — любое непустое значение, если сервер не проверяет ключ.
- **Конфигурация OpenSearch:** `OPENSEARCH_URL` (пусто — полнотекстовый и векторный поиск выключены), `OPENSEARCH_USERNAME` и `OPENSEARCH_PASSWORD` (basic auth, опционально; пароль маскируется в логах и `String()`), `OPENSEARCH_INDEX` (префикс индекса, default `telecorp_messages`). Имена `ELASTICSEARCH_URL` и `ELASTICSEARCH_API_KEY` из черновика не используются.
- **Идентификаторы и источники:** `companyID`, роль и `EmployeeID` берутся из `AuthClaims` / `parseCompanyID`. `company_id`, `account_id` и `chat_id` документа берутся из PostgreSQL (`messages → chats → accounts`) в момент индексации. Список аккаунтов менеджера читается из PostgreSQL при каждом запросе.
- **Company scope:**
  - OpenSearch: каждый документ содержит `company_id`, `account_id`, `chat_id`, `message_id`, `sent_at`, `text` и при включённых эмбеддингах `embedding`. Каждый запрос содержит filter `term company_id`, для `manager` — ещё `terms account_id` по его текущим аккаунтам. В kNN-запросе фильтр передаётся внутрь `knn` (efficient filtering), чтобы топ-K считался только среди разрешённых документов. `employee_id` в документе не хранится, поэтому смена ответственного не требует переиндексации.
  - PostgreSQL: найденные `message_id` загружаются повторно с `a.company_id = $1` и ограничением менеджера по действующему шаблону (`domain.ManagerEmployee`).
  - Outbox хранит `company_id`; переиндексация ставит в очередь только сообщения своей компании.
- **Индекс OpenSearch:** физическое имя `<OPENSEARCH_INDEX>-<slug модели>-<размерность>` (например, `telecorp_messages-text-embedding-3-small-1536`) или `<OPENSEARCH_INDEX>-text` при отключённых эмбеддингах. Slug — нижний регистр, все символы кроме `[a-z0-9-]` заменяются на `-`. Приложение создаёт индекс при старте, если его нет, а воркер проверяет его наличие перед каждой пачкой и непосредственно перед bulk-запросом, чтобы bulk-запрос не создал индекс с динамическим маппингом; ошибка создания не роняет сервер, а переводит поиск в деградацию. Маппинг: `text` — тип `text` с анализатором `russian`; `embedding` — `knn_vector` с `dimension = EMBEDDING_DIMENSIONS`, `method: hnsw`, `engine: lucene`, `space_type: cosinesimil`; `index.knn: true`; остальные поля — `long` и `date`. `_id` документа — `message_id`.
- **Затрагиваемые слои (порядок выполнения):**
  1. `zone-domain-migrations`: миграция `000019_message_search_outbox.{up,down}.sql`, модели `internal/domain/search.go` (режимы, параметры запроса, элемент выдачи, событие outbox).
  2. `zone-storage-postgres`: `internal/storage/postgres/search.go` — outbox (выборка пачки, удаление обработанных, backoff, постановка всех сообщений компании), загрузка сообщений по ID с company scope, PostgreSQL fallback через `idx_messages_text_trgm`, аккаунты менеджера; запись события outbox в той же транзакции, что и `insertMessage`, когда поиск включён (флаг передаётся репозиторию при сборке в `cmd/app`); `internal/storage/postgres/access_log.go` — `RecordMessageSearch`, запись поиска в `access_logs` одной транзакцией с повторной проверкой прав.
  3. `zone-integrations`: `internal/ai/embeddings.go` — OpenAI-совместимый клиент `POST /embeddings` по образцу `internal/ai/`; новый пакет `internal/search/opensearch/` — HTTP-клиент OpenSearch на `net/http` (создание индекса, bulk upsert, полнотекстовый и kNN-запросы). Путь `internal/search/` относится к зоне integrations как согласованное исключение.
  4. `zone-usecase`: интерфейсы в `internal/usecase/interfaces.go` (`MessageSearchIndex`, `EmbeddingClient`, `SearchRepository`, `SearchAccessLogRepository`), `internal/usecase/search.go` — валидация, RBAC, выбор режима и деградация, слияние RRF (`k = 60`) в Go, сборка выдачи из PostgreSQL, фоновый воркер outbox, переиндексация. RRF считается в usecase, а не в search pipeline OpenSearch: не нужны плагин neural-search и настройка pipeline, логика покрывается unit-тестами.
  5. `zone-handler-api`: `internal/handler/search.go`, маршруты `GET /search/messages` и `POST /search/reindex` (`ownerOnly`) в `internal/handler/handler.go`; `api/openapi.yaml` относится к этой зоне как согласованное исключение.
- **Integration blockers (нужно явное разрешение, AGENTS.md #7):**
  - `internal/config/`: переменные `OPENSEARCH_*` и `EMBEDDING_*` с наследованием `AI_*`, маскировка секретов, тесты.
  - `cmd/app/main.go`: сборка клиентов, репозиториев, usecase и хендлера; запуск воркера outbox в общем `workers` с остановкой по `appCtx`.
  - `docker-compose.yml`: сервис `opensearch` (`opensearchproject/opensearch:3.6.0`, `discovery.type=single-node`, `OPENSEARCH_JAVA_OPTS=-Xms512m -Xmx512m`, `DISABLE_SECURITY_PLUGIN=true` и `DISABLE_INSTALL_DEMO_CONFIG=true` только для локальной разработки, порт `127.0.0.1:9200`, именованный volume) в профиле compose `search`, чтобы без профиля стек запускался как раньше; `.env.example` — новые переменные.
  - `go.mod`, `go.sum` и `Dockerfile` не меняются: OpenSearch и эмбеддинги вызываются через `net/http`, `pgvector` не используется.
- **Зависимости и интерфейсы:** usecase зависит только от своих интерфейсов; адаптеры OpenSearch и эмбеддингов реализуют их и не зависят от Gin и sqlx. Handler вызывает только usecase.
- **Ошибки:** пустой или слишком длинный `q`, невалидные `mode`, ID, даты или `limit` → `domain.ErrValidation` (`400`); отключённый или недоступный бэкенд, таймаут → `domain.ErrUnavailable` (`503`); невалидный ответ бэкенда, в том числе неверная длина вектора → `domain.ErrBadGateway` (`502`); reindex от менеджера → `domain.ErrForbidden` (`403`).
- **Транзакционность:** сообщение и событие `search_index_outbox` пишутся в одной транзакции (`INSERT ... ON CONFLICT (message_id) DO NOTHING`). Воркер забирает пачку `FOR UPDATE SKIP LOCKED` с `next_retry_at <= now()`, после успешного bulk-ответа удаляет обработанные события, при ошибке увеличивает `attempts`, пишет `last_error` и сдвигает `next_retry_at` экспоненциально, не дальше чем на 1 час.
- **Идемпотентность:** документ OpenSearch с `_id = message_id` перезаписывается. Сообщения в проекте не редактируются (`ON CONFLICT DO NOTHING`), поэтому событие ставится на вставку. `POST /search/reindex` — `INSERT ... SELECT ... ON CONFLICT (message_id) DO UPDATE SET attempts = 0, next_retry_at = now(), last_error = NULL`; повторный вызов не создаёт дубликатов.
- **Фоновые задачи:** один воркер outbox, пачка 50–100 событий, опрос раз в несколько секунд, остановка по `appCtx.Done()` в общем `WaitGroup`. Воркер запускается, только когда задан `OPENSEARCH_URL`. При отказе эмбеддингов документ индексируется без вектора (полнотекстовый поиск остаётся актуальным), а событие остаётся в очереди для повтора. Если провайдер отклоняет пачку (`ErrBadGateway`), воркер делит её и откладывает только отклонённые сообщения; число запросов на пачку ограничено. Новые события (`attempts = 0`) выбираются раньше повторов, и сбой эмбеддингов не останавливает разбор новых событий до следующего опроса.
- **Таймауты и внешние отказы:** эмбеддинг запроса — до 5 с, поиск в OpenSearch — до 5 с, bulk-индексация и эмбеддинги пачки — до 30 с. Параметр `dimensions` передаётся провайдеру только для моделей `text-embedding-3-*`: vLLM отклоняет его для моделей без Matryoshka, в том числе `bge-m3`. Длина полученного вектора всегда сверяется с `EMBEDDING_DIMENSIONS`. Ключи и пароли не попадают в логи и тексты ошибок.
- **Открытые вопросы:** нет.
- **Ожидаемые проверки:** unit-тесты RRF, выбора режима и деградации, RBAC и пустого списка аккаунтов менеджера в usecase; `httptest`-тесты адаптеров OpenSearch и эмбеддингов (фильтр компании внутри `knn`, отсутствие `dimensions` для моделей не из `text-embedding-3-*`, неверная длина вектора → `ErrBadGateway`, таймаут → `ErrUnavailable`); тесты конфига (наследование `AI_*`, `none`, валидация размерности, маскировка); интеграционные тесты PostgreSQL на миграцию `000019` (up, down, повторный up), outbox и company scope; handler-тесты статусов `200/202/400/403/502/503`; `go vet ./...`, `go test -race ./...`, `go build ./...`, `docker compose --profile search config -q`. Живой прогон с OpenSearch и реальным провайдером эмбеддингов — по возможности, иначе `SKIPPED` с причиной.

## 4. Контракты

- **Метод и путь:** `GET /search/messages`
- **Path/query-параметры:**
  - `q`: string, обязательный, 1..500 символов после trim.
  - `mode`: `"auto" | "hybrid" | "fulltext" | "vector"`, опционально, default `"auto"`.
  - `account_id`, `employee_id`, `chat_id`: опциональные положительные `int64`; сужают выдачу внутри разрешённых данных и не расширяют её.
  - `from`, `to`: опциональные `YYYY-MM-DD`, включительно, `from <= to`; трактуются так же, как фильтры дат в `GET /chats`.
  - `limit`: опционально, `1..50`, default `20`.
- **Request body:** нет.
- **Response body:** `{ "mode_used": "hybrid" | "fulltext" | "vector" | "postgres", "degraded": bool, "items": [{ "chat_id": int64, "message_id": int64, "account_id": int64, "contact_name": string, "snippet": string, "sent_at": string (RFC 3339), "score": float64 }] }`. `items` всегда массив, никогда `null`. `snippet` — до 200 символов текста сообщения из PostgreSQL. `score` сравним только внутри одного ответа.
- **Success status:** `200 OK`.
- **Ошибки:** `400` (`ErrValidation`), `401`, `403`, `500` (сбой БД или журнала доступа), `502` (`ErrBadGateway`), `503` (`ErrUnavailable`); формат ошибки — действующий для API.
- **Метод и путь:** `POST /search/reindex` — только `owner`, без тела. Ставит все сообщения своей компании в outbox. Ответ `202 Accepted` и `{ "queued": int64 }`. Ошибки: `401`, `403`, `503`, если `OPENSEARCH_URL` не задан.
- **Совместимость:** существующий `GET /chats?q=...` не меняется. Значение `mode=elastic` из черновика заменено на `fulltext`; контракт ещё не реализован, клиентов нет.

## 5. Схема БД

- **Используемые существующие таблицы:** `messages` (`id`, `chat_id`, `text`, `sent_at`), `chats` (`id`, `account_id`, `contact_id`), `accounts` (`id`, `company_id`, `employee_id`), `contacts` (`name`), `companies` (`id`), `access_logs` (журнал поиска, схема не меняется); индекс `idx_messages_text_trgm` (миграция `000010`) для PostgreSQL fallback.
- **Новые таблицы и миграции:** `migrations/000019_message_search_outbox.{up,down}.sql` — только очередь `search_index_outbox` для гарантированной асинхронной доставки сообщений в OpenSearch. Образ `postgres:16-alpine` не меняется, `pgvector` и таблица эмбеддингов не создаются. Номера `000017` и `000018` заняты в ветке `feat/registration` (`email_verification`, `account_first_imports`), поэтому поиск использует `000019`; сверить перед объединением.
- **Столбцы:** `search_index_outbox`: `id BIGSERIAL PRIMARY KEY`, `company_id BIGINT NOT NULL`, `message_id BIGINT NOT NULL`, `attempts INT NOT NULL DEFAULT 0`, `next_retry_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`, `last_error TEXT NULL`, `created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`.
- **Ключи:** `message_id → messages(id) ON DELETE CASCADE`, `company_id → companies(id) ON DELETE CASCADE`.
- **Ограничения:** `UNIQUE (message_id)`, `CHECK (attempts >= 0)`.
- **Индексы:** `idx_search_outbox_pending ON search_index_outbox ((attempts > 0), next_retry_at, id)` для выборки воркером (сначала новые события, затем повторы); `idx_search_outbox_company ON search_index_outbox (company_id)` для каскадного удаления компании.
- **Company scope и связи:** `company_id` хранится в outbox и в каждом документе OpenSearch; источник — `accounts.company_id` на момент постановки в очередь. Каждый поисковый запрос фильтрует `company_id`, для `manager` — его текущие `account_id`.
- **Up/down-стратегия:** `up` создаёт таблицу и индексы идемпотентно (`IF NOT EXISTS`); `down` удаляет `search_index_outbox` (`DROP TABLE IF EXISTS`). Индекс OpenSearch миграциями не управляется.
- **Существующие данные:** не меняются; исторические сообщения попадают в индекс через `POST /search/reindex`.
