# RFC: CI, multi-stage Docker, Caddy reverse proxy и коробочный деплой (Track 3B)

- **Status:** Implemented (Track 3B: `.github/workflows/ci.yml`, `Dockerfile`, `.dockerignore`, `Caddyfile`, `docker-compose.yml`, `Makefile`, `DEPLOY.md`)
- **Date:** 2026-11-29
- **Owner:** Team 3 — Track 3B (Ops & Deploy)
- **Source brief:** `docs/wave2_group3_ops_deploy.md` (часть 3B; часть 3A — `/health` с `db.Ping()`, `log/slog`, `/metrics` — вынесена в отдельный трек и может быть дописана в этот RFC позже).

## 1. Фича

Операторы и разработчики получают автоматическую проверку кода и образа в GitHub Actions CI, безопасный multi-stage non-root Docker-образ приложения и коробочный запуск полного стека (Caddy + статика фронтенда + Go API + PostgreSQL) одной командой с быстрым сбросом демо-данных перед защитой.

## 2. Бизнес-требования

- **Пользовательские сценарии:**
  1. При каждом `push` в `main` и каждом `pull_request` CI автоматически проверяет форматирование, статический анализ, тесты с race detector, сборку Go-пакетов и сборку Docker-образа.
  2. Разработчик или преподаватель запускает стек одной командой `docker compose up -d --build` (или `make up`) и получает единую точку входа через Caddy: статика фронтенда на `/` и API на `/api/*`.
  3. Перед демонстрацией/защитой оператор одной командой `make reset-demo` пересоздаёт БД и получает чистый стенд с применёнными миграциями `000001..000010` (включая `000007_seed_initial_data.up.sql`).
  4. Оператор деплоит сервис локально или на VPS по инструкции `DEPLOY.md` со списком всех обязательных и опциональных переменных окружения.
- **Роли и права:**
  - Контейнер Go-приложения работает от непривилегированного пользователя (`appuser`), не от `root`.
  - PostgreSQL в `docker-compose.yml` слушает только локальный интерфейс `127.0.0.1:5432` и внутреннюю сеть Compose, не открывая порт 5432 наружу.
  - Секреты (`.env`, `*.session*`, ключи) никогда не попадают в Docker-образ или в Git.
- **Разрешённые и запрещённые действия:**
  - Разрешено явное изменение `Dockerfile`, `.dockerignore`, `docker-compose.yml` и создание `.github/workflows/ci.yml`, `Caddyfile`, `Makefile`, `DEPLOY.md` (по прямому поручению пользователя).
  - Запрещено менять Go-исходники (`cmd/`, `internal/`), `migrations/`, `go.mod`, `go.sum` и версию Go (`1.26.5` / `golang:1.26-alpine`).
  - Запрещено выводить или зашивать реальные секреты в `Dockerfile`, `docker-compose.yml`, `Caddyfile`, `Makefile`, `DEPLOY.md` или CI.
- **Граничные случаи:**
  - Папка `frontend/dist/` может отсутствовать в бэкенд-репозитории на момент запуска: Caddy всё равно должен стартовать и проксировать `/api/*` на `app:8080`, а раздача статики заработает сразу после сборки/помещения файлов в `frontend/dist/`.
  - Файл `.env` может отсутствовать при первом локальном запуске (`docker compose config` / `up` должны использовать безопасные дефолты для локального dev или `env_file` с `required: false`).
  - Переменные Команды 1 (`JWT_SECRET`, `AUTH_REQUIRED`) ещё не читаются текущим `internal/config/config.go` — их передача через `.env` и документирование в `DEPLOY.md` не должны ломать текущий сервер.
  - Порт `80` на локальной машине разработчика может быть занят — порт Caddy должен конфигурироваться переменной (например, `${CADDY_PORT:-8080}` или `${HTTP_PORT:-80}` с безопасным описанием в `DEPLOY.md`, при этом порт `80` внутри контейнера Caddy остаётся стандартным).
- **Non-goals:**
  - Изменение Go-кода наблюдаемости (`db.Ping()` в `/health`, `log/slog`, `/metrics`, `SetConnMaxIdleTime`, возврат ошибки при таймауте воркеров) — это зона Участника **3A**.
  - Реализация JWT/RBAC (`Команда 1`) и Telegram HTTP-подключения / OpenAPI (`Команда 2`).
  - Сборка `frontend/dist/`, переключение фронта с Dev Session на JWT и финальная приёмка `US-1..US-7` (выполняются после мержа Команд 1 и 2).
- **Наблюдаемые критерии приёмки:**
  1. `.github/workflows/ci.yml` валиден, запускается на `push` в `main` и `pull_request`, использует версию Go из `go.mod` и выполняет `gofmt -l .`, `go vet ./...`, `go test -race ./...`, `go build ./...`, `docker build .`.
  2. `Dockerfile` — двухэтапный (`golang:1.26-alpine` → `alpine:3.21`), собирает статический бинарь (`CGO_ENABLED=0`), устанавливает `ca-certificates` и `tzdata`, запускает `/app/server` от непривилегированного `USER appuser`, содержит `migrations/` в `/app/migrations` и `HEALTHCHECK` на `http://127.0.0.1:8080/health`.
  3. `.dockerignore` исключает `.git`, `var/`, `*.session*`, `.env*` (кроме `!.env.example` либо включая `.env*` целиком), `docs/`, `.agents/`, `.agent/`, `.claude/`, `.codex/`, `.kimi-code/`, `.opencode/`, `*.exe`, `frontend/` (если не нужен при сборке Go-образа).
  4. `Caddyfile` направляет `/api/*` через `handle_path /api/*` на `reverse_proxy app:8080` (срезая префикс `/api`) и отдаёт SPA-статику из `/srv/frontend` (`try_files {path} /index.html`, `file_server`).
  5. `docker-compose.yml` проходит `docker compose config`, поднимает `postgres` (`127.0.0.1:5432:5432`, healthcheck), `app` (`depends_on: postgres: service_healthy`, `HTTP_ADDR=:8080`, `DB_HOST=postgres`, healthcheck) и `caddy` (`caddy:2-alpine`, монтирование `./Caddyfile` и `./frontend/dist:/srv/frontend:ro`, `depends_on: app`).
  6. `Makefile` содержит цели `test`, `vet`, `build`, `up`, `down`, `logs`, `reset-demo`.
  7. `DEPLOY.md` содержит пошаговые инструкции для локального запуска, деплоя на VPS, таблицу переменных окружения (`DB_*`, `JWT_SECRET`, `AUTH_REQUIRED`, `TELEGRAM_*`, `AI_*`, `NO_REPLY_CHECK_INTERVAL`) и сброс демо-стенда.

## 3. Технические требования

- **Идентификаторы и источники:** не применимо к доменным сущностям; конфигурация сервисов поступает из переменных окружения / `.env` (читается Docker Compose; сам Go-бинарь `.env` не загружает, что описано в `AGENTS.md`).
- **Company scope:** не меняется; HTTP-контракты и tenant-изоляция остаются без изменений.
- **Затрагиваемые слои и Zone Impact Map:**
  - **In-Scope (infra / ops — явное исключение с разрешения пользователя):**
    1. `.github/workflows/ci.yml`
    2. `Dockerfile`
    3. `.dockerignore`
    4. `Caddyfile`
    5. `docker-compose.yml`
    6. `Makefile`
    7. `DEPLOY.md`
  - **Out of Scope (Do Not Touch):**
    - `zone-domain-migrations` (`internal/domain/`, `migrations/`)
    - `zone-storage-postgres` (`internal/storage/postgres/`)
    - `zone-usecase` (`internal/usecase/`)
    - `zone-handler-api` (`internal/handler/`)
    - `zone-integrations` (`internal/telegram/`, `internal/ai/`)
    - `cmd/`, `internal/config/`, `go.mod`, `go.sum`
- **Зависимости и интерфейсы:** Go-зависимости в `go.mod`/`go.sum` не меняются (`go 1.26.5`). В runtime-образе `alpine:3.21` используется встроенный `wget` (BusyBox) для `HEALTHCHECK` (`wget -qO- http://127.0.0.1:8080/health >/dev/null 2>&1 || exit 1`), чтобы не ставить лишние пакеты вроде `curl`.
- **Ошибки:**
  - При недоступности PostgreSQL `app` завершает старт с ненулевым кодом (текущее поведение `cmd/app/main.go`); `depends_on: postgres: condition: service_healthy` гарантирует порядок старта.
  - При падении `/health` Docker помечает контейнер `app` как `unhealthy`.
- **Транзакционность:** не требуется на уровне инфраструктуры; авто-миграции в `cmd/app/main.go` используют `pg_advisory_lock` и транзакции на каждую миграцию.
- **Идемпотентность:** `docker compose up -d --build` и повторный `docker build .` идемпотентны; `make reset-demo` намеренно деструктивно пересоздаёт локальный volume `postgres_data` (в `DEPLOY.md` и `Makefile` должно быть явное предупреждение не запускать на production БД).
- **Фоновые задачи:** не добавляются; существующие воркеры корректно завершаются по `SIGTERM`, который Docker отправляет PID 1 (`CMD ["/app/server"]` в exec-форме!).
- **Таймауты и внешние отказы:** `HEALTHCHECK` в `Dockerfile` и `docker-compose.yml` задаёт `interval`, `timeout`, `start_period`, `retries`; `postgres` имеет `pg_isready` healthcheck.
- **Открытые вопросы:** нет (все решения согласованы с `docs/wave2_group3_ops_deploy.md` и проверены на живом репозитории).
- **Ожидаемые проверки:**
  - `gofmt -l cmd internal` (exit 0, пустой вывод)
  - `go vet ./...` (exit 0)
  - `go test -race -count=1 ./...` (exit 0)
  - `go build ./...` (exit 0)
  - `docker compose config` (валидация синтаксиса и интерполяции `docker-compose.yml`)
  - `docker build -t telecorp-app:3b-test .` (успешная multi-stage сборка, проверка `USER appuser` и отсутствия `.env`/`.git`/`.agents` внутри образа)
  - Валидация `Caddyfile` через `caddy validate` (если доступен Docker daemon)

## 4. Контракты

HTTP-контракт Go-сервера не меняется. Определяются инфраструктурные и CLI-контракты:

- **Внешний reverse-proxy контракт (`Caddyfile`):**
  - `ANY /api/*` → префикс `/api` удаляется (`handle_path /api/*`), запрос проксируется на `app:8080` (например, `GET /api/health` → `GET http://app:8080/health`, `POST /api/auth/login` → `POST http://app:8080/auth/login`).
  - `GET /*` (все остальные пути) → раздача статических файлов из `/srv/frontend` с SPA fallback на `/index.html` (`try_files {path} /index.html` + `file_server`).
- **Контракт Docker-образа (`Dockerfile`):**
  - Рабочая директория `/app`, бинарь `/app/server`, миграции `/app/migrations`.
  - Запуск в exec-форме (`ENTRYPOINT` / `CMD ["/app/server"]`) от непривилегированного пользователя `appuser`, порт `8080`.
  - `HEALTHCHECK` опрашивает `http://127.0.0.1:8080/health`.
- **Контракт `docker-compose.yml`:**
  - Сервисы: `postgres` (`127.0.0.1:5432:5432`, volume `postgres_data`), `app` (`HTTP_ADDR=:8080`, `DB_HOST=postgres`, `DB_PORT=5432`, опциональный `env_file: .env`), `caddy` (`caddy:2-alpine`, порты `${CADDY_HTTP_PORT:-80}:80`, монтирование `./Caddyfile:/etc/caddy/Caddyfile:ro` и `./frontend/dist:/srv/frontend:ro`).
- **Контракт `Makefile`:**
  - `make test` → `go test -race ./...`
  - `make vet` → `go vet ./...`
  - `make build` → `go build ./...`
  - `make up` → `docker compose up -d --build`
  - `make down` → `docker compose down`
  - `make logs` → `docker compose logs -f`
  - `make reset-demo` → полная переинициализация локального демо-стенда (`docker compose down -v && docker compose up -d --build`)
- **Контракт CI (`.github/workflows/ci.yml`):**
  - Триггеры: `push` (`branches: [main]`), `pull_request`.
  - Проверки: `gofmt`, `go vet ./...`, `go test -race ./...`, `go build ./...`, `docker build .`.

## 5. Схема БД

- **Используемые существующие таблицы:** без изменений; при старте `app` автоматически применяет существующие миграции `migrations/000001_init_schema.up.sql` .. `migrations/000010_chat_search_trgm_indexes.up.sql` (включая `000007_seed_initial_data.up.sql`) через `postgres.RunMigrations`.
- **Новые таблицы и миграции:** новая миграция не требуется.
- **Столбцы / Ключи / Ограничения / Индексы:** без изменений.
- **Company scope и связи:** без изменений.
- **Up/down-стратегия:** без изменений; `make reset-demo` пересоздаёт только локальный Docker volume `postgres_data`, никогда не запускается на production БД.
- **Существующие данные:** не затрагиваются.
