# TeleCorp Analytics

Аналитика отдельного чата: `GET /chats/:id/analytics` — счётчики сообщений, время ответа и активность по дням. [Описание API и правил расчёта](docs/chat-analytics.md).

Менеджер корпоративных Telegram-аккаунтов для малого и среднего бизнеса: контроль переписок и активности сотрудников без ручного просмотра чатов.

## Структура

```
frontend/                     React + TypeScript SPA кабинета аналитики
cmd/app/main.go               точка входа: читает конфиг, подключает БД и запускает сервер
docs/                         требования и техническое задание проекта
migrations/                   SQL-миграции схемы базы данных
internal/config/              настройки из переменных окружения
internal/domain/              сущности и ошибки предметной области
internal/handler/             HTTP-слой: роуты, разбор запросов, ответы
internal/usecase/             бизнес-логика и интерфейсы хранилищ
internal/storage/postgres/    реализация работы с базой данных (PostgreSQL + sqlx)
```

## Как запустить

Понадобятся [Go 1.26+](https://go.dev/dl/) и [Docker](https://www.docker.com/products/docker-desktop/) для запуска в контейнере.

### Локально

```bash
go run ./cmd/app
```

### В Docker

```bash
docker build -t go-server:1 .
docker run --rm -p 8080:8080 go-server:1
```

Готовый образ без сборки:

```bash
docker run --rm -p 8080:8080 ghcr.io/kraconst/go-server:1
```

### Frontend

Требуются Node.js 22 LTS и npm. API по умолчанию проксируется на `http://localhost:8080`; другой адрес можно задать через `API_PROXY_TARGET` в `frontend/.env.local` (шаблон — `frontend/.env.example`).

```bash
cd frontend
npm ci
npm run dev
```

Vite открывает кабинет на `http://127.0.0.1:5173`. Проверки frontend:

```bash
npm run typecheck
npm run lint
npm run test -- --run
npm run build
npx playwright install chromium
npm run e2e
```

Для проверки ролей войдите под владельцем или менеджером через серверную JWT-авторизацию. Подключение Telegram по QR или телефону, подтверждение 2FA и синхронизация используют API. Настройки сервера описаны в [DEPLOY.md](DEPLOY.md).

### Настройки

| Переменная    | По умолчанию       | Назначение                    |
|---------------|--------------------|-------------------------------|
| `HTTP_ADDR`   | `:8080`            | адрес, который слушает сервер |
| `DB_HOST`     | `localhost`        | хост PostgreSQL               |
| `DB_PORT`     | `5432`             | порт PostgreSQL               |
| `DB_USER`     | `telecorp`         | пользователь базы данных      |
| `DB_PASSWORD` | `telecorp_secret`  | пароль базы данных            |
| `DB_NAME`     | `telecorp_db`      | имя базы данных               |
| `DB_SSLMODE`  | `disable`          | режим SSL для подключения к БД|
| `AI_API_BASE_URL` | `https://api.openai.com/v1` | base URL OpenAI-совместимого API |
| `AI_API_KEY`  | пусто              | ключ AI; пусто — AI отключён, generate отвечает `503` |
| `AI_MODEL`    | —                  | модель AI-саммари; без неё саммари отключено, а ассистенту нужна `ASSISTANT_MODEL` |
| `AI_TIMEOUT`  | `30s`              | таймаут запроса к AI (Go duration, не больше `5m`). При включённом Slovnet бюджет HTTP равен `max(AI_TIMEOUT + NER_TIMEOUT, ASSISTANT_TIMEOUT) + 5s`, иначе слагаемое `NER_TIMEOUT` равно нулю |
| `NER_ENABLED` | `true` | локальное распознавание имён, организаций и мест. Явное `false` оставляет только правила и снижает защиту |
| `NER_URL` | `http://127.0.0.1:8091` | в Compose автоматически используется `http://slovnet:8091` |
| `NER_TIMEOUT` | `15s` | таймаут локального распознавания, от значения выше нуля до `5m` включительно |
| `AI_MAX_MESSAGES` | `50`           | максимум сообщений в контексте AI |
| `AI_MAX_CHARS` | `12000`           | максимум символов текста сообщений в контексте AI и в результате одного инструмента ассистента или MCP (для инструмента не меньше 2000) |
| `ASSISTANT_MODEL` | `AI_MODEL`     | модель AI-ассистента с поддержкой function calling; адрес и ключ — из `AI_*`, без ключа или модели `POST /assistant/query` отвечает `503` |
| `ASSISTANT_TIMEOUT` | `60s`        | предел на весь вопрос к ассистенту (Go duration, не больше `5m`) |
| `ASSISTANT_MAX_STEPS` | `5`        | максимум шагов с инструментами на вопрос (`1..10`) |
| `ASSISTANT_MAX_HISTORY_MESSAGES` | `10` | сколько последних реплик истории учитывается |
| `ASSISTANT_MAX_HISTORY_CHARS` | `8000` | максимум символов истории |
| `MCP_ENABLED` | `true`             | MCP-сервер `/mcp` для внешних AI-клиентов, работает без `AI_API_KEY`; `false` — `/mcp` отвечает `404` |
| `MCP_ALLOWED_ORIGINS` | пусто      | допустимые значения `Origin` на `/mcp` через запятую; пусто — запросы с `Origin` отклоняются (обычные MCP-клиенты его не шлют) |
| `API_TOKEN_MAX_TTL` | `2160h`      | наибольший срок API-токена (Go duration, не меньше `24h`; `2160h` = 90 дней) |

Как выпустить API-токен и подключить Claude Code, Codex CLI, Cursor или Antigravity, описано в [docs/skills/telecorp-mcp/SKILL.md](docs/skills/telecorp-mcp/SKILL.md).

### Псевдонимизация перед обращением к моделям

Для обновления пересоберите оба сервиса командой `docker compose up -d --build slovnet app`.
Slovnet работает в закрытой сети без публикации порта. В его образ входят pymorphy3 и русский словарь.
При первом запуске сборка загружает модели Slovnet и Navec. Для запуска Go на хосте
запустите сервис отдельно, оставив `NER_URL` незаданным.

```bash
docker build -t telecorp-slovnet ./services/slovnet
docker run --rm -d --name telecorp-slovnet -p 127.0.0.1:8091:8091 telecorp-slovnet
curl http://127.0.0.1:8091/health
```

Локальный сервис получает исходные фрагменты текста. При его недоступности API продолжает
работать, но блокирует отправку этих запросов к моделям. В саммари, автотегах, алертах
и ассистенте распознанные значения заменяются типизированными маркерами. Соответствия
для восстановления хранятся только в памяти запроса. Для эмбеддингов остаются только типы
без обратного словаря. После обновления или смены режима владелец каждой компании
с векторным поиском запускает [переиндексацию](docs/rfc/09-vector-and-elastic-search.md)
через `POST /search/reindex`.

В саммари и итоговых ответах ассистента модель указывает падежи отдельно от текста.
При восстановлении маркеров pymorphy3 локально склоняет только имена людей (`PERSON`)
и географические названия (`LOCATION`). Если код падежа отсутствует или некорректен,
разбор неоднозначен или склонение недоступно, приложение сохраняет исходную форму.
Если не работает само распознавание, отправка запроса к модели по-прежнему блокируется.

Slovnet может пропустить сущность или ошибиться в её границах. Передаваемый контекст
может раскрыть личность. Защита не распространяется на внешние клиенты MCP, исходные
сообщения в БД и текстовом индексе или данные, уже отправленные провайдеру.

### База данных (PostgreSQL)

Запуск базы через Docker Compose:

```bash
docker compose up -d postgres
```

## API

| Метод | Путь             | Ответ                                         |
|-------|------------------|-----------------------------------------------|
| GET   | `/health`        | `200` — сервис и база доступны, `503` — база недоступна |
| GET   | `/metrics`       | `200` — метрики в текстовом формате Prometheus    |
| GET   | `/accounts`      | `200` — список аккаунтов                      |
| GET   | `/accounts/:id`  | `200` — аккаунт, `404` — нет такого, `400` — id не число |
| POST  | `/accounts`      | `201` — аккаунт создан, `400` — не хватает полей |

Пример запроса на создание:

```bash
curl -X POST http://localhost:8080/accounts \
  -H "Content-Type: application/json" \
  -d '{"phone":"+79990000000","username":"@new","employee_name":"Ира"}'
```

В PowerShell вместо `curl` пишите `curl.exe`, а для POST удобнее `Invoke-RestMethod`:

```powershell
Invoke-RestMethod -Method Post -Uri http://localhost:8080/accounts -ContentType "application/json" -Body '{"phone":"+79990000000","username":"@new","employee_name":"Ира"}'
```

## Наблюдаемость

- `GET /health` проверяет подключение к PostgreSQL (до 2 секунд) и отвечает `200 {"status":"ok","db":"ok"}`. Если база недоступна — `503 {"status":"degraded","db":"unavailable"}`; текст ошибки пишется только в лог. Адрес рассчитан на `HEALTHCHECK` образа и проверку Caddy (задача 3B).
- Логи пишутся в stdout одной JSON-строкой на запись (`log/slog`). У каждого запроса есть `request_id`: он приходит в заголовке `X-Request-ID` (1–64 символа `[A-Za-z0-9._-]`) или генерируется сервером и возвращается в ответе. В access-log попадают `method`, `route`, `path`, `status`, `duration_ms`, `request_id`, `client_ip` и причина ошибки, если обработчик её прикрепил (ответы `404`, `409`, `500`, `502`, `503` и неуспешный `/health`). Query string, тела запросов и заголовки не логируются. Успешные запросы к `/health` и `/metrics` не логируются (уровень `DEBUG`).
- `GET /metrics` отдаёт текстовый формат Prometheus:

| Метрика | Смысл |
|---------|-------|
| `telecorp_http_requests_total{method,route,status}` | число HTTP-запросов; `route` — шаблон маршрута (для ненайденных — `unknown`), `method` — стандартный метод (для остальных — `other`) |
| `telecorp_http_request_duration_seconds_sum`, `_count{method,route}` | сумма и число замеров длительности |
| `telecorp_http_errors_total{status_class}` | ответы `4xx` и `5xx` |
| `telecorp_ai_summary_queue_depth` | задачи генерации саммари, ожидающие обработки |
| `telecorp_telegram_sync_runs_total{result}` | запуски плановой синхронизации Telegram по аккаунту |
| `telecorp_telegram_sync_last_success_timestamp_seconds{company_id,account_id}` | время последнего успешного запуска; отставание — `time() − значение` |

Заголовок `X-Forwarded-For` не доверяется: `client_ip` — это адрес соединения. За обратным прокси (Caddy) там будет адрес прокси.

## Уведомления

| Метод | Путь | Ответ |
|-------|------|-------|
| GET | `/alerts` | `200` — активные уведомления компании, новые первыми; пустой список — `[]` |
| POST | `/alerts/:id/resolve` | `200` — обработано, `404` — уведомление не найдено в компании, `400` — некорректный ID |

Типы: `no_reply`, `complaint`, `refusal`, `negative`, `urgent`. Закрытие сохраняет
`resolved_at`; повторный POST успешен и не изменяет время первого закрытия.
После обработки уведомление исчезает из активной ленты, запись остаётся в БД.
Как и остальные текущие ручки, API пока использует компанию с ID 1; JWT и роли
будут добавлены отдельно. Чтение и закрытие в хранилище ограничены `company_id`.

Создание предусмотрено через `AlertUsecase.Create` для будущих обработчиков
событий Telegram и AI. Автоматическое обнаружение проблем и отправка во внешние
каналы в этой реализации не запускаются. Пока таблица `chats` разрабатывается
в другой ветке, `chat_id` хранится как положительный ID без внешнего ключа —
аналогично текущей таблице `messages`.

При первом запуске PostgreSQL с новым томом Compose применяет up-миграции
`000001`, `000002` и `000005`. Номера `000003` и `000004` заняты отдельными
ветками контактов/чатов и статистики. Для существующего тома выполните из корня
проекта (PowerShell):

```powershell
Get-Content -Raw migrations/000005_create_alerts.up.sql | docker compose exec -T postgres psql -U telecorp -d telecorp_db -v ON_ERROR_STOP=1
```

Если PostgreSQL недоступен, демонстрационная лента работает в памяти процесса:
уведомления можно закрыть, а при перезапуске сервера демонстрационные данные
восстанавливаются.

Проверки уведомлений:

```powershell
go test ./internal/usecase ./internal/handler
$env:TEST_POSTGRES_DSN = "postgres://telecorp:telecorp_secret@localhost:5432/telecorp_db?sslmode=disable"
go test ./internal/storage/postgres -run TestAlertPostgresLifecycle -v
```

Интеграционный тест создаёт отдельную временную схему и удаляет её после проверки;
нужны права на создание схем. Без `TEST_POSTGRES_DSN` он пропускается.

## Тестовое подключение Telegram

Отдельная команда `cmd/telegram-dev` подключает существующий аккаунт через
MTProto (`gotd/td`). HTTP-сервер и база данных для неё не нужны.
Ключи приложения получают в [API development tools](https://my.telegram.org).

Утилита автоматически загружает переменные из файла `.env` (если он есть), либо их можно задать вручную в интерактивном PowerShell:

```powershell
$env:TELEGRAM_API_ID = "123456"
$env:TELEGRAM_API_HASH = "ваш_api_hash"
$env:TELEGRAM_PHONE = "+79991234567"
$env:TELEGRAM_SESSION_PATH = "./var/telegram/account-a.session"
go run ./cmd/telegram-dev -limit 20
```

Пример переменных есть в `.env.example`. Переменные окружения процесса имеют приоритет над `.env`.
Для входа по QR-коду используйте флаг `-qr`:
```powershell
go run ./cmd/telegram-dev -qr
```
Если нужно отключить прокси и работать напрямую (например, через системный VPN), используйте флаг `-no-proxy` или переменную `USE_PROXY=false`.
`TELEGRAM_SESSION_PATH` необязательна: по умолчанию используется
`./var/telegram/<номер без плюса>.session` (или `account-a.session` для `-qr`). Для каждого аккаунта нужен свой файл.
`-limit` принимает значения от 1 до 100 (по умолчанию 20).

## Как вносить изменения

Подробная инструкция по архитектуре, пошаговый чек-лист создания сущностей и распределение задач между участниками команды описаны в [CONTRIBUTING.md](CONTRIBUTING.md).

1. Заберите свежий `main`: `git switch main && git pull`.
2. Создайте ветку под задачу: `git switch -c feature/<что-делаете>`.
3. Коммитьте и пушьте ветку: `git push -u origin feature/<что-делаете>`.
4. Откройте Pull Request в `main` и попросите кого-нибудь из команды посмотреть.

Перед коммитом прогоните `gofmt -w .` и `go vet ./...`.
