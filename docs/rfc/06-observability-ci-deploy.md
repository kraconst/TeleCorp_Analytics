# RFC 06: Наблюдаемость, CI и коробочный запуск (Команда 3)

- **Status:** Implemented (часть 3A)
- **Date:** 2026-11-29
- **Owner:** Команда 3 (участник 3A — наблюдаемость; участник 3B — CI, Docker, Caddy, Compose)
- **Источник требований:** `docs/wave2_group3_ops_deploy.md` (промпты 3A и 3B), `docs/telecorp-spec.docx` (NFR-9, NFR-20, NFR-21, NFR-22, NFR-27)
- **Изменённые файлы (3A):** `cmd/app/main.go`, `cmd/app/main_test.go`, `internal/handler/handler.go`, `internal/handler/observability.go`, `internal/handler/observability_test.go`, `internal/storage/postgres/db.go`, `internal/usecase/chat_summary.go`, `internal/usecase/chat_summary_queue_test.go`, `README.md`, `AGENTS.md`

Часть 3A (наблюдаемость) заполнена по реализации. Часть 3B обозначена пометкой «(3B)» контуром по ТЗ и дополняется участником 3B в тех же разделах.

## 1. Фича

Сервис сам сообщает о своём состоянии: одна страница сразу показывает, жив ли он и его база, каждый запрос находится в логах по своему номеру, а панель метрик показывает скорость ответов, число ошибок и отставание фоновых задач. (3B) Вся система запускается одной командой.

## 2. Бизнес-требования

- **Пользовательские сценарии:**
  - На стенде и защите организатор открывает адрес проверки здоровья: пока база доступна, видит `ok`, после остановки базы — `degraded`, и понятно, что чинить.
  - Разработчик разбирает жалобу на ошибку: берёт номер запроса из заголовка ответа и находит по нему запись в логах.
  - Мониторинг регулярно забирает метрики и строит графики скорости ответов, ошибок, очереди саммари и отставания синхронизации.
  - (3B) Команда и преподаватель поднимают весь продукт одной командой и сбрасывают демо-данные перед защитой.
- **Роли и права:** `/health` и `/metrics` — технические эндпоинты без данных компаний, авторизация не требуется. `/metrics` содержит только агрегаты по шаблонам маршрутов (без ID чатов, контактов и поисковых строк) и ID компаний и аккаунтов для времени последней синхронизации. Caddy проксирует наружу только `/api/*`, поэтому `/metrics` снаружи недоступен.
- **Разрешённые и запрещённые действия:**
  - Клиент может передать свой `X-Request-ID`. Значение из 1–64 символов `[A-Za-z0-9._-]` сохраняется, любое другое заменяется сгенерированным.
  - Метод запроса вне стандартного набора (`GET`, `HEAD`, `POST`, `PUT`, `PATCH`, `DELETE`, `CONNECT`, `OPTIONS`, `TRACE`) попадает в логи и метрики как `other`: клиент не может плодить серии метрик произвольными методами.
  - В логи не попадают query string, тела запросов и ответов, заголовок `Authorization`, секреты и сессии.
  - Паника обработчика превращается в `500` с фиксированным телом; текст паники и стек пишутся только в лог.
  - `client_ip` берётся из адреса соединения; заголовок `X-Forwarded-For` не доверяется.
- **Граничные случаи:**
  - База недоступна или не отвечает за 2 секунды: `/health` отвечает `503` с фиксированным телом, текст ошибки — только в лог.
  - Проверка не подключена (unit-тесты): `/health` отвечает `200` без поля `db`.
  - AI отключён или очередь не создана: глубина очереди саммари равна `0`.
  - Синхронизация ещё не запускалась: счётчики запусков и время последнего успеха отсутствуют в выводе.
  - Запрос не сопоставлен ни с одним маршрутом: в логах и метриках `route="unknown"`.
  - Фоновые воркеры не остановились за 5 секунд: процесс завершается с ненулевым кодом.
- **Non-goals:** гистограммы и перцентили latency, трейсинг, pprof, метрики рантайма Go, `client_golang`; уровень лога и список доверенных прокси через окружение; `request_id` в теле JSON-ошибок; учёт ручного запуска синхронизации (`POST /accounts/:id/sync`) в метрике запусков.
- **Наблюдаемые критерии приёмки:**
  1. `GET /health` при доступной базе отвечает `200 {"status":"ok","db":"ok"}`.
  2. `GET /health` при остановленной базе отвечает `503 {"status":"degraded","db":"unavailable"}` без текста ошибки и DSN.
  3. Каждый ответ содержит заголовок `X-Request-ID`; валидный входной идентификатор сохраняется, невалидный заменяется новым.
  4. stdout содержит только JSON-строки. В записи запроса есть `method`, `route`, `path`, `status`, `duration_ms`, `request_id`, `client_ip`; query string в логах отсутствует. Успешные запросы к `/health` и `/metrics` пишутся только на уровне `DEBUG` и при уровне по умолчанию не выводятся; неуспешные логируются наравне с остальными.
  5. Причина ответа с ошибкой, прикреплённая обработчиком через `c.Error` (`handleUsecaseError`, `Health`), остаётся в записи запроса (поле `error`).
  6. `client_ip` не меняется заголовком `X-Forwarded-For`.
  7. Паника обработчика даёт `500 {"error":"internal server error"}` с `X-Request-ID` и запись `ERROR` со стеком в логе.
  8. `GET /metrics` отвечает `200` с `Content-Type: text/plain; version=0.0.4; charset=utf-8` и метриками из раздела 4.
  9. При зависших воркерах процесс завершается с ненулевым кодом.
  10. Существующие тесты остаются зелёными; `gofmt -l`, `go vet ./...`, `go test -race -count=1 ./...`, `go build ./...` проходят.
  11. (3B) `docker compose up -d --build` поднимает связку `postgres` + `app` + `caddy`; CI прогоняет `gofmt`, `go vet`, `go test -race` и `docker build`.

## 3. Технические требования

- **Идентификаторы и источники:** `request_id` приходит в заголовке `X-Request-ID` или генерируется (16 байтов `crypto/rand` в hex, 32 символа). `company_id` и `account_id` метрики синхронизации берутся из отчёта планового воркера, а не из запроса клиента.
- **Company scope:** эндпоинты не читают данные компаний. `company_id` встречается только как метка времени последней успешной синхронизации аккаунта. В HTTP-метриках реальных ID нет: метка `route` содержит шаблон маршрута из `c.FullPath()`.
- **Затрагиваемые слои (Zone Impact Map):**
  - **In-Scope Zones (порядок выполнения):**
    1. `zone-usecase` — `internal/usecase/chat_summary.go` (read-only геттер `QueueLen`), `internal/usecase/chat_summary_queue_test.go`.
    2. `zone-storage-postgres` — `internal/storage/postgres/db.go` (`SetConnMaxIdleTime(5 * time.Minute)`).
    3. `zone-handler-api` — `internal/handler/observability.go`, `internal/handler/observability_test.go`, `internal/handler/handler.go` (поля `Handler`, `New`, начало `InitRoutes`, `Health`).
  - **Integration blocker (вне зон, выполняется человеком):** `cmd/app/main.go` (подключение `slog`, проверяющего здоровья и метрик синхронизации, ожидание воркеров), `cmd/app/main_test.go`.
  - **Out of Scope (Do Not Touch):** `zone-domain-migrations`, `zone-integrations`, `internal/config/`, `go.mod`, `go.sum`, `Dockerfile`, `docker-compose.yml` для части 3A.
  - (3B) `.github/workflows/ci.yml`, `Dockerfile`, `Caddyfile`, `docker-compose.yml`, `Makefile`, `DEPLOY.md`.
- **Зависимости и интерфейсы:** `handler → usecase` (только `ChatSummaryUsecase.QueueLen`), `cmd/app → handler` (`HealthChecker`, `SetHealthChecker`, `Metrics`; `SetLogger` нужен только тестам). `cmd/app` читает конфигурацию через `config.Load` и возвращает ошибку конфигурации из `run()`, чтобы `main` записал её с уровнем `ERROR`. Используется только стандартная библиотека (`log/slog`, `crypto/rand`, `sync`, `sync/atomic`); `client_golang` не добавляется.
- **Ошибки:** ошибка или таймаут ping — не доменная ошибка: `/health` отвечает `503` с фиксированным телом, текст ошибки пишется в access-log (`ERROR`, с `request_id`). Паника обработчика даёт `500 {"error":"internal server error"}` — тот же формат, что у внутренних ошибок API; значение паники и стек ограничены по размеру. Разрыв соединения и `http.ErrAbortHandler` не считаются ошибкой сервера, как в штатном Recovery gin.
- **Транзакционность:** не требуется (`PingContext` без обращения к данным).
- **Идемпотентность:** `GET /health` и `GET /metrics` идемпотентны; счётчики метрик изменяются, состояние бизнеса — нет.
- **Фоновые задачи:** после `srv.Shutdown` контекст приложения отменяется, воркеры ждут до `workerStopTimeout` (5s). При таймауте `run()` возвращает ошибку, и процесс завершается с кодом 1. Счётчики синхронизации обновляются в отчёте планового воркера (`SyncUsecase.RunWorker`): по одному на аккаунт за проход и один раз с нулевым аккаунтом, если список аккаунтов не получен.
- **Таймауты и внешние отказы:** ping ограничен 2 секундами (`healthCheckTimeout`). Бюджет остановки HTTP (`AI_TIMEOUT + 5s`) и ожидание воркеров (5s) не меняются, поэтому `stop_grace_period` в Compose должен быть не меньше 45 секунд (3B).
- **Открытые вопросы:**
  - Тело `503 /health`: в ТЗ встречаются `"db":"error"` и `"db":"unavailable"`. Принято `"unavailable"`; ТЗ требует правки.
  - Открытые пути auth: по ТЗ Команды 1 (`docs/wave2_group1_auth_rbac.md`) открыты `/health`, `/auth/register`, `/auth/login`. Нужно добавить `/metrics`, иначе при `AUTH_REQUIRED=true` метрики ответят `401`.
  - Метрика `telecorp_telegram_sync_last_success_timestamp_seconds` закрывает «отставание синхронизации» из NFR-22 и ожидает подтверждения тимлида.
  - Порядок middleware с Командой 1: `RequestID → ObserveRequest → RecoverPanics → ограничение тела → CORS и auth`.
- **Ожидаемые проверки:**
  - `gofmt -l <изменённые Go-файлы>`, `go vet ./...`, `go test -race -count=1 ./...`, `go build ./...`.
  - Тесты `internal/handler/observability_test.go`, `internal/usecase/chat_summary_queue_test.go`, `cmd/app/main_test.go`.
  - Ручная проверка с локальной базой: `docker compose up -d postgres`, `go run ./cmd/app`, затем `curl -i localhost:8080/health` (200), `curl -i 'localhost:8080/chats?q=secret'` (нет `secret` в stdout), `curl -i localhost:8080/metrics`; после `docker compose stop postgres` — `curl -i localhost:8080/health` (503).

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

- **Метод и путь:** `GET /metrics`.
- **Path/query-параметры:** нет.
- **Request body:** нет.
- **Response body:** текстовый формат Prometheus (`text/plain; version=0.0.4; charset=utf-8`). Семейства выводятся в порядке таблицы, серии — по возрастанию меток.

| Метрика | Тип | Метки | Смысл |
|---|---|---|---|
| `telecorp_http_requests_total` | counter | `method`, `route`, `status` | число HTTP-запросов |
| `telecorp_http_request_duration_seconds` | summary (`_sum`, `_count`) | `method`, `route` | сумма и число замеров длительности |
| `telecorp_http_errors_total` | counter | `status_class` (`4xx`, `5xx`) | ответы с ошибками |
| `telecorp_ai_summary_queue_depth` | gauge | нет | задачи саммари, ожидающие обработки |
| `telecorp_telegram_sync_runs_total` | counter | `result` (`ok`, `error`) | запуски плановой синхронизации по аккаунту |
| `telecorp_telegram_sync_last_success_timestamp_seconds` | gauge | `company_id`, `account_id` | Unix time последнего успешного запуска; отставание — `time() − значение` |

- **Success status:** `200`.
- **Ошибки:** не предусмотрены. Серии с нулевым числом наблюдений не выводятся; строки `# HELP` и `# TYPE` есть у каждого семейства.
- **Совместимость:** для ненайденных маршрутов `route="unknown"`, для нестандартных методов `method="other"`. В метках нет реальных ID чатов и контактов и нет поисковых строк.

### Внутренние контракты Go

| Контракт | Изменение |
|---|---|
| `handler.Handler` | поля `health`, `logger`, `metrics`; сигнатура `New` не меняется |
| `handler.HealthChecker` | `func(ctx context.Context) error`; подключается через `SetHealthChecker` |
| `handler.Metrics` | `NewMetrics`, `ObserveRequest`, `ObserveSyncRun`, `Render`; доступ из composition root через `Handler.Metrics()` |
| `usecase.ChatSummaryUsecase` | read-only метод `QueueLen() int` |
| `cmd/app` | `newJSONLogger`, `healthCheckTimeout`, `pinger`, `healthChecker`, `waitWorkers`, `finishShutdown`, `errWorkersStuck`; `reportTelegramSync` получает регистр метрик; `config.Load` вместо `config.Must` |

(3B) HTTP-контракты не меняются: Caddy проксирует `/api/*` на бэкенд со срезом префикса.

## 5. Схема БД

- **Используемые существующие таблицы:** не используются. `GET /health` выполняет только `PingContext` и не обращается к данным.
- **Новые таблицы и миграции:** новая миграция не требуется.
- **Столбцы, ключи, ограничения, индексы:** без изменений.
- **Company scope и связи:** без изменений.
- **Up/down-стратегия:** неприменимо.
- **Существующие данные:** не затрагиваются. В пуле соединений добавлен `SetConnMaxIdleTime(5 * time.Minute)`: соединения, простоявшие дольше 5 минут, закрываются, и запрос после паузы не получает устаревшее соединение.
