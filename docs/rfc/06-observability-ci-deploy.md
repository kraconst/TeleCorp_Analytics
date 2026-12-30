# RFC 06: Наблюдаемость, CI и коробочный запуск (Команда 3)

- **Status:** Implemented (части 3A и 3B)
- **Date:** 2026-11-29
- **Owner:** Команда 3 (участник 3A — наблюдаемость; участник 3B — CI, Docker, Caddy, Compose)
- **Источник требований:** `docs/archive/wave2_group3_ops_deploy.md` (промпты 3A и 3B), `docs/telecorp-spec.docx` (NFR-9, NFR-20, NFR-21, NFR-22, NFR-27)
- **Изменённые файлы (3A):** `cmd/app/main.go`, `cmd/app/main_test.go`, `internal/handler/handler.go`, `internal/handler/observability.go`, `internal/handler/observability_test.go`, `internal/storage/postgres/db.go`, `internal/usecase/chat_summary_queue.go`, `internal/usecase/chat_summary_queue_test.go`, `README.md`, `AGENTS.md`
- **Изменённые файлы (3B):** `.github/workflows/ci.yml`, `Dockerfile`, `.dockerignore`, `Caddyfile`, `docker-compose.yml`, `Makefile`, `DEPLOY.md` (плюс маппинг `413 Payload Too Large` в `internal/handler/handler.go` и `internal/handler/review_iteration3_test.go`)

## 1. Фича

Сервис сам сообщает о своём состоянии: одна страница сразу показывает, жив ли он и его база, каждый запрос находится в логах по своему номеру, а панель метрик показывает скорость ответов, число ошибок и отставание фоновых задач. Вся система проверяется в CI и запускается одной командой через Docker Compose + Caddy с быстрым сбросом демо-данных перед защитой.

## 2. Бизнес-требования

- **Пользовательские сценарии:**
  - На стенде и защите организатор открывает адрес проверки здоровья: пока база доступна, видит `ok`, после остановки базы — `degraded`, и понятно, что чинить.
  - Разработчик разбирает жалобу на ошибку: берёт номер запроса из заголовка ответа и находит по нему запись в логах.
  - Мониторинг регулярно забирает метрики и строит графики скорости ответов, ошибок, очереди саммари и отставания синхронизации.
  - При каждом `push` в `main` и каждом `pull_request` CI автоматически проверяет форматирование, статический анализ, тесты с race detector, сборку Go-пакетов, валидность Compose и сборку Docker-образа.
  - Команда и преподаватель поднимают весь стек (`postgres` + `slovnet` + `app` + `caddy`, с профилем `search` также `opensearch`) одной командой `make up` / `docker compose up -d --build` и сбрасывают демо-данные перед защитой командой `make reset-demo`.
- **Роли и права:**
  - `/health` и `/metrics` — технические эндпоинты без данных компаний, авторизация не требуется. `/metrics` содержит только агрегаты по шаблонам маршрутов (без ID чатов, контактов и поисковых строк) и ID компаний/аккаунтов для времени последней синхронизации. Caddy блокирует `/api/metrics` снаружи (`404`), оставляя `/metrics` доступным только во внутренней сети Compose (`app:8080/metrics`).
  - Контейнер Go-приложения работает от непривилегированного пользователя `appuser`, не от `root`.
  - PostgreSQL в `docker-compose.yml` слушает только `127.0.0.1:5432` и внутреннюю сеть Compose.
  - Секреты (`.env*`, `*.session*`, ключи) не попадают в Docker build context, образ и Git.
- **Разрешённые и запрещённые действия:**
  - Клиент может передать свой `X-Request-ID`. Значение из 1–64 символов `[A-Za-z0-9._-]` сохраняется, любое другое заменяется сгенерированным.
  - Метод запроса вне стандартного набора (`GET`, `HEAD`, `POST`, `PUT`, `PATCH`, `DELETE`, `CONNECT`, `OPTIONS`, `TRACE`) попадает в логи и метрики как `other`: клиент не может плодить серии метрик произвольными методами.
  - В логи не попадают query string, тела запросов и ответов, заголовок `Authorization`, секреты и сессии.
  - Паника обработчика превращается в `500` с фиксированным телом; текст паники и стек пишутся только в лог.
  - `client_ip` берётся из адреса соединения; заголовок `X-Forwarded-For` не доверяется.
  - Версия Go (`1.26.12` / `golang:1.26-alpine`) и зависимости в `go.mod`/`go.sum` не меняются.
- **Граничные случаи:**
  - База недоступна или не отвечает за 2 секунды: `/health` отвечает `503` с фиксированным телом, текст ошибки — только в лог.
  - Проверка не подключена (unit-тесты): `/health` отвечает `200` без поля `db`.
  - Без очереди глубина равна `0`. Если AI отключён, сохранённые задания по-прежнему учитываются. При ошибке или таймауте чтения глубина не публикуется, доступность измерения равна `0`. Остальные метрики доступны с HTTP 200.
  - Синхронизация ещё не запускалась: счётчики запусков и время последнего успеха отсутствуют в выводе.
  - Запрос не сопоставлен ни с одним маршрутом: в логах и метриках `route="unknown"`.
  - Фоновые воркеры не остановились за 5 секунд: процесс завершается с ненулевым кодом.
  - Тело JSON-запроса превышает 1 MiB: возвращается `413 Payload Too Large` (`{"error":"request body too large"}`).
  - Папка `frontend/dist/` отсутствует при чистом клоне: `make up` / `make reset-demo` создают её до запуска Compose (`mkdir -p frontend/dist`), Caddy всё равно проксирует `/api/*` на `app:8080`.
  - Файл `.env` отсутствует при первом локальном запуске: `docker-compose.yml` использует `env_file` с `required: false` и локальные dev-дефолты; порт Caddy задаётся `${CADDY_HTTP_PORT:-80}`.
- **Non-goals:**
  - Гистограммы и перцентили latency, трейсинг, pprof, метрики рантайма Go, `client_golang`; уровень лога и список доверенных прокси через окружение; `request_id` в теле JSON-ошибок; учёт ручного запуска синхронизации (`POST /accounts/:id/sync`) в метрике запусков.
  - Реализация JWT/RBAC (Команда 1), Telegram HTTP-подключения / OpenAPI (Команда 2) и финальная сборка `frontend/dist/` + сквозная приёмка `US-1..US-7` (выполняется после мержа Команд 1 и 2).
- **Наблюдаемые критерии приёмки:**
  1. `GET /health` при доступной базе отвечает `200 {"status":"ok","db":"ok"}`.
  2. `GET /health` при остановленной базе отвечает `503 {"status":"degraded","db":"unavailable"}` без текста ошибки и DSN.
  3. Каждый ответ содержит заголовок `X-Request-ID`; валидный входной идентификатор сохраняется, невалидный заменяется новым.
  4. stdout содержит только JSON-строки. В записи запроса есть `method`, `route`, `path`, `status`, `duration_ms`, `request_id`, `client_ip`; query string в логах отсутствует. Успешные запросы к `/health` и `/metrics` пишутся только на уровне `DEBUG` и при уровне по умолчанию не выводятся; неуспешные логируются наравне с остальными.
  5. Причина ответа с ошибкой, прикреплённая обработчиком через `c.Error` (`handleUsecaseError`, `Health`), остаётся в записи запроса (поле `error`).
  6. `client_ip` не меняется заголовком `X-Forwarded-For`.
  7. Паника обработчика даёт `500 {"error":"internal server error"}` с `X-Request-ID` и запись `ERROR` со стеком в логе.
  8. `GET /metrics` отвечает `200` с `Content-Type: text/plain; version=0.0.4; charset=utf-8` и метриками из раздела 4; снаружи через Caddy `/api/metrics` возвращает `404`.
  9. При зависших воркерах процесс завершается с ненулевым кодом.
  10. `.github/workflows/ci.yml` валиден и на `push` в `main` / `pull_request` прогоняет `gofmt -l` по отслеживаемым Go-файлам, `go vet ./...`, `go test -race -count=1 -json ./...`, `go build ./...`, `docker compose config -q` и `docker build .`.
  11. `Dockerfile` двухэтапный (`golang:1.26-alpine` → `alpine:3.21`), собирает статический бинарь (`CGO_ENABLED=0`), устанавливает `ca-certificates` и `tzdata`, работает от `USER appuser` в `/app` с `/app/migrations`, содержит `HEALTHCHECK` на `127.0.0.1:8080/health` и exec-форму `CMD ["/app/server"]`.
  12. `.dockerignore` исключает `.git`, `.github/`, `var/`, `.env*`, `**/.env*`, `*.session*`, `**/*.session*`, `docs/`, агентские директории, `frontend/`, `Caddyfile`, `Makefile`, `docker-compose*.yml`, `*.exe`, `*.md`.
  13. `docker-compose.yml` проходит `docker compose config -q`, поднимает `postgres` (`127.0.0.1:5432:5432`), `slovnet`, `app` (`stop_grace_period: 75s`, healthcheck, `DB_HOST=postgres`) и `caddy` (`caddy:2-alpine`, `${CADDY_HTTP_PORT:-80}:80`, `handle_path /api/*` + SPA fallback); `Makefile` и `DEPLOY.md` покрывают локальный запуск, VPS и `reset-demo`.

## 3. Технические требования

- **Идентификаторы и источники:** `request_id` приходит в заголовке `X-Request-ID` или генерируется (16 байтов `crypto/rand` в hex, 32 символа). `company_id` и `account_id` метрики синхронизации берутся из отчёта планового воркера, а не из запроса клиента. Конфигурация контейнеров поступает из переменных окружения / `.env` через Docker Compose (сам Go-бинарь `.env` не загружает).
- **Company scope:** эндпоинты наблюдаемости не читают данные компаний. `company_id` встречается только как метка времени последней успешной синхронизации аккаунта. В HTTP-метриках реальных ID нет: метка `route` содержит шаблон маршрута из `c.FullPath()`.
- **Затрагиваемые слои (Zone Impact Map):**
  - **In-Scope Zones (3A):**
    1. `zone-usecase` — `internal/usecase/chat_summary_queue.go` (`QueueLenContext`), `internal/usecase/chat_summary_queue_test.go`.
    2. `zone-storage-postgres` — `internal/storage/postgres/db.go` (`SetConnMaxIdleTime(5 * time.Minute)`).
    3. `zone-handler-api` — `internal/handler/observability.go`, `internal/handler/observability_test.go`, `internal/handler/handler.go`, `internal/handler/review_iteration3_test.go`.
    4. Composition root (`cmd/app/`) — `cmd/app/main.go`, `cmd/app/main_test.go`.
  - **In-Scope Infra / Ops (3B, с явного разрешения пользователя):**
    - `.github/workflows/ci.yml`, `Dockerfile`, `.dockerignore`, `Caddyfile`, `docker-compose.yml`, `Makefile`, `DEPLOY.md`.
  - **Out of Scope (Do Not Touch):** `zone-domain-migrations`, `zone-integrations`, `internal/config/`, `go.mod`, `go.sum`.
- **Зависимости и интерфейсы:** `handler → usecase` (только `ChatSummaryUsecase.QueueLenContext`), `cmd/app → handler` (`HealthChecker`, `SetHealthChecker`, `Metrics`; `SetLogger` нужен только тестам). `cmd/app` читает конфигурацию через `config.Load` и возвращает ошибку конфигурации из `run()`, чтобы `main` записал её с уровнем `ERROR`. Используется только стандартная библиотека (`log/slog`, `crypto/rand`, `sync`, `sync/atomic`); `client_golang` не добавляется. В runtime-образе `alpine:3.21` для `HEALTHCHECK` используется встроенный BusyBox `wget`.
- **Ошибки:** ошибка или таймаут ping — не доменная ошибка: `/health` отвечает `503` с фиксированным телом, текст ошибки пишется в access-log (`ERROR`, с `request_id`). Паника обработчика даёт `500 {"error":"internal server error"}`; значение паники и стек ограничены по размеру. Разрыв соединения и `http.ErrAbortHandler` не считаются ошибкой сервера. Превышение `MaxBytesReader` (1 MiB) в JSON-запросах возвращает `413 Payload Too Large`.
- **Транзакционность:** не требуется (`PingContext` без обращения к данным; авто-миграции при старте `app` используют `pg_advisory_lock`).
- **Сброс демо.** `make reset-demo` выполняет `docker compose down -v` и пересоздаёт сервисы. Удаляются тома проекта с данными PostgreSQL и, при включённом поиске, OpenSearch. Только для одноразового демостенда.
- **Фоновые задачи:** после `srv.Shutdown` контекст приложения отменяется, воркеры ждут до `workerStopTimeout` (5s). При таймауте `run()` возвращает ошибку, и процесс завершается с кодом 1. Счётчики синхронизации обновляются в отчёте планового воркера (`SyncUsecase.RunWorker`). Exec-форма `CMD ["/app/server"]` в `Dockerfile` гарантирует доставку `SIGTERM` процессу Go (PID 1).
- **Таймауты.** Проверка БД ограничена 2 секундами. `httpRequestBudget` выбирает максимум из бюджета саммари (`AI_TIMEOUT` плюс `NER_TIMEOUT` при активном NER) и `ASSISTANT_TIMEOUT`, затем добавляет 5 секунд. После остановки HTTP приложение ждёт воркеры до 5 секунд. У `app` в Compose задан `stop_grace_period: 75s`. При увеличении таймаутов этот срок может оказаться короче времени завершения работы.
- **Открытые вопросы (стыковка с Командой 1):**
  - Тело `503 /health`: принято `"unavailable"`; при необходимости обновить формулировку в `docs/archive/wave2_group3_ops_deploy.md`.
  - Открытые пути auth: при внедрении JWT Командой 1 добавить `/metrics` к открытым путям (или оставить доступным внутри сети), иначе при `AUTH_REQUIRED=true` метрики ответят `401`.
  - Метрика `telecorp_telegram_sync_last_success_timestamp_seconds` закрывает «отставание синхронизации» из NFR-22.
  - Порядок middleware с Командой 1: `RequestID → ObserveRequest → RecoverPanics → ограничение тела → CORS и auth`.
- **Ожидаемые проверки:**
  - `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `go build ./...`.
  - `docker compose config --quiet`, `docker build .` (проверка `USER appuser` и отсутствия `.env`/`.git`/`.agents` в `/app`), `caddy validate`.
  - Ручная проверка с локальной базой: `GET /health` (200 и 503 при остановленном Postgres), `GET /chats?q=secret` (нет `secret` в stdout), `GET /metrics`.

## 4. Контракты

### `GET /health`

- **Метод и путь:** `GET /health`.
- **Path/query-параметры:** нет.
- **Request body:** нет.
- **Response body:** `status` — `ok` или `degraded`; `db` — `ok`, только если проверка подключена и успешна.
- **Success status:** `200`.
- **Ошибки:** проверка подключена и вернула ошибку или не уложилась в 2 секунды — `503 {"status":"degraded","db":"unavailable"}`. Текст ошибки и DSN в ответ не попадают.

| Случай | Статус | Тело |
|---|---|---|
| Проверка не подключена (unit-тесты) | `200` | `{"status":"ok"}` |
| Ping успешен | `200` | `{"status":"ok","db":"ok"}` |
| Ping вернул ошибку или таймаут | `503` | `{"status":"degraded","db":"unavailable"}` |

### Заголовок `X-Request-ID`

Присутствует во всех ответах, включая `404` и `500`. Валидное входящее значение возвращается без изменений, невалидное или отсутствующее заменяется 32 hex-символами. Формат ошибок `{"error": "..."}` не меняется.

Access-log: одна JSON-строка на запрос с `method`, `route`, `path` (без query string), `status`, `duration_ms`, `request_id`, `client_ip` и `error` (если обработчик прикрепил причину). Уровни: `5xx` — `ERROR`, `4xx` — `WARN`, остальные — `INFO`; успешные `/health` и `/metrics` — `DEBUG`.

### `GET /metrics`

- **Метод и путь:** `GET /metrics` (только внутренняя сеть; через Caddy `/api/metrics` возвращает `404`).
- **Path/query-параметры:** нет.
- **Request body:** нет.
- **Response body:** текстовый формат Prometheus (`text/plain; version=0.0.4; charset=utf-8`). Семейства выводятся в порядке таблицы, серии — по возрастанию меток.

| Метрика | Тип | Метки | Смысл |
|---|---|---|---|
| `telecorp_http_requests_total` | counter | `method`, `route`, `status` | число HTTP-запросов |
| `telecorp_http_request_duration_seconds` | summary (`_sum`, `_count`) | `method`, `route` | сумма и число замеров длительности |
| `telecorp_http_errors_total` | counter | `status_class` (`4xx`, `5xx`) | ответы с ошибками |
| `telecorp_ai_summary_queue_depth` | gauge | нет | задачи саммари, ожидающие обработки |
| `telecorp_ai_summary_queue_depth_available` | gauge | нет | `1`, если глубина известна, иначе `0` |
| `telecorp_telegram_sync_runs_total` | counter | `result` (`ok`, `error`) | запуски плановой синхронизации по аккаунту |
| `telecorp_telegram_sync_last_success_timestamp_seconds` | gauge | `company_id`, `account_id` | Unix time последнего успешного запуска; отставание — `time() − значение` |

- **Success status:** `200`.
- **Ошибки:** не предусмотрены. Серии с нулевым числом наблюдений не выводятся; строки `# HELP` и `# TYPE` есть у каждого семейства.
- **Совместимость:** для ненайденных маршрутов `route="unknown"`, для нестандартных методов `method="other"`. В метках нет реальных ID чатов и контактов и нет поисковых строк.

### Внутренние контракты Go (3A)

| Контракт | Изменение |
|---|---|
| `handler.Handler` | поля `health`, `logger`, `metrics`; сигнатура `New` не меняется |
| `handler.HealthChecker` | `func(ctx context.Context) error`; подключается через `SetHealthChecker` |
| `handler.Metrics` | `NewMetrics`, `ObserveRequest`, `ObserveSyncRun`, `Render`; доступ из composition root через `Handler.Metrics()` |
| `usecase.ChatSummaryUsecase` | read-only метод `QueueLenContext(ctx context.Context) int` возвращает глубину или `-1` при ошибке |
| `cmd/app` | `newJSONLogger`, `healthCheckTimeout`, `pinger`, `healthChecker`, `waitWorkers`, `finishShutdown`, `errWorkersStuck`; `reportTelegramSync` получает регистр метрик; `config.Load` вместо `config.Must` |

### Инфраструктурные и CLI-контракты (3B)

- **Reverse-proxy (`Caddyfile`):**
  - `ANY /api/metrics` → `404` (метрики не публикуются наружу).
  - `ANY /api/*` → префикс `/api` удаляется (`handle_path /api/*`), запрос проксируется на `app:8080`.
  - `GET /*` → раздача статики из `/srv/frontend` с SPA fallback на `/index.html` (`try_files {path} /index.html` + `file_server`).
- **Docker-образ (`Dockerfile`):** `/app/server` + `/app/migrations`, `USER appuser`, exec-форма `CMD ["/app/server"]`, `EXPOSE 8080`, `HEALTHCHECK` на `http://127.0.0.1:8080/health`.
- **Docker Compose (`docker-compose.yml`):** сервисы `postgres` (`127.0.0.1:5432:5432`, volume `postgres_data`), `slovnet`, `opensearch` (профиль `search`), `app` (`stop_grace_period: 75s`, `HTTP_ADDR=:8080`, `DB_HOST=postgres`, `DB_PORT=5432`, опциональный `env_file: .env`, healthcheck), `caddy` (`caddy:2-alpine`, `${CADDY_HTTP_PORT:-80}:80`, read-only монтирование `./Caddyfile` и `./frontend/dist`).
- **`Makefile`:** `test`, `vet`, `build`, `up`, `down`, `logs`, `reset-demo` (с `mkdir -p frontend/dist` перед `docker compose up`).
- **CI (`.github/workflows/ci.yml`).** На `push` в `main` и `pull_request` Go-тесты выполняются с PostgreSQL и OpenSearch. В `.github/ci/` файл `check-go.py` проверяет JSON-отчёт тестов, `migrations.py` проверяет миграции, `stack.py` тестирует Slovnet и запускает браузерную проверку Compose. Отдельные задания проверяют фронтенд (lint, тесты, сборка, e2e), запускают Gitleaks, `npm audit`, `pip-audit` и `govulncheck`.

## 5. Схема БД

- **Используемые существующие таблицы:** не используются новыми эндпоинтами (`GET /health` выполняет только `PingContext`). При старте `app` автоматически применяет существующие миграции `migrations/000001_init_schema.up.sql` .. `migrations/000010_chat_search_trgm_indexes.up.sql` (включая `000007_seed_initial_data.up.sql`).
- **Новые таблицы и миграции:** новая миграция не требуется.
- **Столбцы, ключи, ограничения, индексы:** без изменений.
- **Company scope и связи:** без изменений.
- **Up/down-стратегия** не меняется. `make reset-demo` удаляет тома демостенда и не применяется для отката миграций.
- **Существующие данные:** не затрагиваются. В пуле соединений добавлен `SetConnMaxIdleTime(5 * time.Minute)`: соединения, простоявшие дольше 5 минут, закрываются, и запрос после паузы не получает устаревшее соединение.
