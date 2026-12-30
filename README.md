# TeleCorp Analytics

Менеджер корпоративных Telegram-аккаунтов для малого и среднего бизнеса: контроль переписок и активности сотрудников без ручного просмотра чатов.

[Документация](docs/README.md) · [Установка, обновление, резервная копия и откат](docs/wave3-release.md) · [Параметры сервера](DEPLOY.md) · [Ручная приёмка](docs/wave3-manual-test.md)

**Первый запуск агентов.** Codex открывайте из корня проекта. Для Claude Code, Kimi Code CLI, OpenCode и Antigravity сначала [подключите адаптер своего клиента](docs/agents/adapters/README.md). [Руководство по работе с агентами](docs/agents-guide.md).

## Структура

```
frontend/                     React + TypeScript SPA кабинета аналитики
cmd/app/main.go               точка входа: читает конфиг, подключает БД и запускает сервер
docs/                         RFC, инструкции, дизайн и архив проекта
api/openapi.yaml              контракт HTTP API
services/slovnet/             локальная обработка текста перед отправкой в AI
internal/ai/                  клиенты моделей и псевдонимизация
internal/telegram/            интеграция с Telegram
internal/search/opensearch/   полнотекстовый и векторный поиск
internal/mcp/                 сервер MCP
migrations/                   SQL-миграции схемы базы данных
internal/config/              настройки из переменных окружения
internal/domain/              сущности и ошибки предметной области
internal/handler/             HTTP-слой: роуты, разбор запросов, ответы
internal/usecase/             бизнес-логика и интерфейсы хранилищ
internal/storage/postgres/    реализация работы с базой данных (PostgreSQL + sqlx)
```

## Как запустить

### Docker Compose

Для нового локального проекта настройте [`.env`](docs/wave3-release.md#env) и выполните команды из корня. Нужны Docker Compose v2, Node.js 24.15+ (ветка 24.x, как в CI) и npm. Для регистрации компании понадобится почтовый приёмник. Не используйте локальные настройки авторизации на публичном сервере.

```bash
( cd frontend && npm ci && npm run build )
docker compose up -d --build --wait --wait-timeout 240
curl -fsS http://localhost/api/health
```

Caddy раздаёт `frontend/dist` и передаёт `/api/*` в Go. При изменённом `CADDY_HTTP_PORT` добавьте порт к адресу. Для действующего проекта используйте [инструкцию обновления](docs/wave3-release.md#prepare).

### Go на хосте

Нужны Go версии не ниже указанной в [go.mod](go.mod) и PostgreSQL 16. Передайте параметры из `.env` через окружение процесса. Сервер сам файл не загружает. Запускайте из корня, чтобы были доступны SQL-файлы. Для AI и эмбеддингов отдельно запустите [Slovnet](#псевдонимизация-перед-обращением-к-моделям).

```bash
docker compose up -d --wait postgres
go run ./cmd/app
```

### Frontend

Основная версия для разработки и CI — Node.js 24.x от 24.15.0. Также поддерживается Node.js 26.x. При использовании nvm выполните `nvm install` и `nvm use` в `frontend/` по файлу `.nvmrc`. После смены версии Node.js или обновления lock-файла повторите `npm ci`.

API по умолчанию проксируется на `http://localhost:8080`. Другой адрес можно задать через `API_PROXY_TARGET` в `frontend/.env.local` (шаблон — `frontend/.env.example`).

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

При обновлении пересоберите API и Slovnet из одного коммита по [инструкции релиза](docs/wave3-release.md#prepare).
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

Аналитика отдельного чата: `GET /chats/:id/analytics` — счётчики сообщений, время ответа и активность по дням. [Описание API и правил расчёта](docs/chat-analytics.md).

| Метод | Путь             | Ответ                                         |
|-------|------------------|-----------------------------------------------|
| GET   | `/health`        | `200` — сервис и база доступны, `503` — база недоступна |
| GET   | `/metrics`       | `200` — метрики в текстовом формате Prometheus    |
| GET   | `/accounts`      | `200` — список аккаунтов                      |
| GET   | `/accounts/:id`  | `200` — аккаунт, `404` — нет такого, `400` — id не число |
| POST  | `/accounts`      | `201` — аккаунт создан, `400` — не хватает полей |

[Спецификация HTTP API](api/openapi.yaml). На сервере с `AUTH_REQUIRED=true` используйте JWT своей учётной записи. Для проверки готовности достаточно `GET /health` без авторизации.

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

Алерты чатов включают `no_reply`, `complaint`, `refusal`, `negative`, `urgent`, `custom` и `personal_chat`. Доступ ограничен компанией и ролью пользователя. После обработки алерт остаётся в архиве. Интервал проверки ожидания задаёт `NO_REPLY_CHECK_INTERVAL`.

Уведомления по порогам сохранённых виджетов доступны владельцам отдельно через `GET /analytics/metrics/notifications`. Включённые правила проверяются при старте и каждые 15 минут. [Конструктор метрик](docs/rfc/12-custom-metrics-builder.md)

При включённом AI новые сообщения рабочего чата и задание на саммари сохраняются вместе в PostgreSQL. После перезапуска очередь продолжает работу. [Повторы и восстановление](docs/rfc/14-durable-summary-queue.md)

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

## Проверки CI

[GitHub Actions](.github/workflows/ci.yml) запускает проверки для pull request и при push в `main`. CI проверяет Go с детектором гонок, PostgreSQL и OpenSearch, собирает и тестирует фронтенд, ищет секреты и известные уязвимости зависимостей Go, npm и Python. Автоматического деплоя нет. Тесты не обращаются к боевым сервисам Telegram и AI.

Для локального запуска используйте чистую копию репозитория без `.env` и рабочих ключей. Выполняйте команды из корня в Bash с Python 3, Docker Compose и Node.js. Для Go-тестов сначала задайте `TEST_POSTGRES_DSN` и `TEST_OPENSEARCH_URL` для одноразовых сервисов из workflow. Скрипт проверит, что обязательные тесты прошли и в обоих пакетах нет пропусков.

```bash
set -eo pipefail
go test -race -count=1 -json ./... | tee go-test.json
python3 .github/ci/check-go.py
```

Проверки миграций, восстановления из резервной копии и отката используют временный PostgreSQL. Отдельный проект Compose запускает приложение, Slovnet и Caddy для проверки распознавания сущностей и входа через браузер.

```bash
docker build -t telecorp-ci:local .
python3 .github/ci/migrations.py
( cd frontend && npm ci && npm run build && npx playwright install --with-deps chromium )
python3 .github/ci/stack.py
```

## Как вносить изменения

[Как добавить сущность и проверить изменения](CONTRIBUTING.md) · [Правила проекта](AGENTS.md) · [Шаблон RFC](docs/rfc/TEMPLATE.md)

Перед публикацией проверьте diff и тесты. Отправьте рабочую ветку в origin, откройте pull request в `main` и запросите ревью у команды.
