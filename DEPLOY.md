# Развёртывание TeleCorp Analytics (`DEPLOY.md`)

Инструкция по локальному запуску, деплою на VPS и сбросу демо-стенда для стека **Caddy + Frontend (`frontend/dist`) + Go API (`app`) + PostgreSQL (`postgres`)**.

## 1. Предварительные требования

- **Обязательно:** Docker Engine и Docker Compose v2 (`docker compose version`).
- **Опционально (для локальной разработки и целей `Makefile`):** Go `1.26.5` и `make`.

## 2. Локальный запуск

1. Создайте файл `.env` из шаблона (шаг опциональный — без `.env` Docker Compose использует локальные дефолты для dev):
   ```bash
   cp .env.example .env
   ```
   > Сам Go-бинарь не читает `.env` автоматически: в контейнерах переменные подставляет Docker Compose (`env_file` + `environment`). При запуске Go напрямую на хосте (`go run ./cmd/app`) экспортируйте переменные в окружение вручную.

2. Подготовьте каталог для статики фронтенда перед первым запуском (на Linux это предотвращает создание каталога `frontend/dist` от имени `root` демоном Docker):
   ```bash
   mkdir -p frontend/dist
   ```
   Даже если `frontend/dist` пуст, Caddy стартует и проксирует `/api/*` в Go API; раздача SPA заработает сразу после копирования собранного фронтенда в `frontend/dist`.

3. Если порт `80` на локальной машине занят, задайте альтернативный порт Caddy (в `.env` или в окружении):
   ```bash
   CADDY_HTTP_PORT=8080 docker compose up -d --build
   ```

4. Поднимите стек:
   ```bash
   make up
   # или без make (в т.ч. на Windows):
   docker compose up -d --build
   ```
   При старте сервис `app` дождётся готовности PostgreSQL и автоматически применит миграции `migrations/000001..000010` (включая начальные демо-данные `000007_seed_initial_data.up.sql`).

5. Проверьте работоспособность:
   ```bash
   curl -i http://localhost/api/health
   # при CADDY_HTTP_PORT=8080:
   curl -i http://localhost:8080/api/health
   ```
   Caddy срезает префикс `/api`, поэтому запрос `GET /api/health` попадает на `GET http://app:8080/health` и возвращает `200 OK`.

6. Просмотр логов и остановка:
   ```bash
   make logs   # или: docker compose logs -f
   make down   # или: docker compose down
   ```

## 3. Деплой на VPS

1. **Подготовьте `.env` на сервере** (не коммитьте `.env` в Git и не передавайте в Docker-образ):
   - Задайте надёжный `DB_PASSWORD` (не оставляйте дефолт `telecorp_secret`).
   - При использовании серверной синхронизации Telegram задайте `TELEGRAM_API_ID`, `TELEGRAM_API_HASH` и 32-байтный ключ в Base64 `TELEGRAM_SESSION_KEY` (например, `openssl rand -base64 32`).
   - При использовании AI-саммари задайте `AI_API_KEY` и `AI_MODEL`.
   - После включения аутентификации (Волна 2, Team 1A) задайте длинный случайный `JWT_SECRET` (например, `openssl rand -hex 32`) и `AUTH_REQUIRED=true`.

2. **Включите автоматический HTTPS в `Caddyfile`:**
   - Замените `:80` в `Caddyfile` на ваш домен (например, `app.example.com`), направленный A/AAAA-записью на IP сервера.
   - Пробросьте порт `443:443` и подключите постоянные тома Caddy для хранения TLS-сертификатов (в `docker-compose.yml` или через отдельный `docker-compose.override.yml`):
     ```yaml
     services:
       caddy:
         ports:
           - "80:80"
           - "443:443"
         volumes:
           - ./Caddyfile:/etc/caddy/Caddyfile:ro
           - ./frontend/dist:/srv/frontend:ro
           - caddy_data:/data
           - caddy_config:/config

     volumes:
       caddy_data:
       caddy_config:
     ```

3. **Настройте firewall (UFW / Security Group):**
   - Откройте наружу только `22/tcp` (SSH), `80/tcp` (HTTP / ACME-проверка) и `443/tcp` (HTTPS).
   - Порт PostgreSQL уже привязан к `127.0.0.1:5432` в `docker-compose.yml` и недоступен из внешней сети.
   - Сервис `app` не публикует порт `8080` наружу — весь внешний трафик идёт через Caddy.

4. **Выложите статику фронтенда** в `./frontend/dist` и запустите/обновите стек:
   ```bash
   docker compose up -d --build
   docker compose ps
   ```

## 4. Переменные окружения

> **Безопасность:** никогда не храните реальные пароли, токены, API-ключи и файлы `*.session` в Git или образе. В таблице ниже приведены только имена переменных и безопасные значения по умолчанию.

### HTTP и Reverse Proxy

| Переменная | Обязательна | По умолчанию | Описание |
| :--- | :---: | :--- | :--- |
| `HTTP_ADDR` | Нет | `:8080` | Адрес прослушивания Go-сервера (в `docker-compose.yml` зафиксирован как `:8080`). |
| `CADDY_HTTP_PORT` | Нет | `80` | Внешний порт хоста, на который пробрасывается HTTP-порт `80` контейнера Caddy. |

### PostgreSQL (`DB_*`)

| Переменная | Обязательна | По умолчанию | Описание |
| :--- | :---: | :--- | :--- |
| `DB_HOST` | Нет | `localhost` | Хост PostgreSQL (в `docker-compose.yml` для контейнера `app` автоматически переопределяется на `postgres`). |
| `DB_PORT` | Нет | `5432` | Порт PostgreSQL (в контейнере `app` зафиксирован как `5432`). |
| `DB_USER` | На VPS — да | `telecorp` | Пользователь PostgreSQL (используется одновременно сервисами `postgres` и `app`). |
| `DB_PASSWORD` | **На VPS — да** | `telecorp_secret` | Пароль PostgreSQL. **Обязательно замените на VPS.** |
| `DB_NAME` | Нет | `telecorp_db` | Имя базы данных PostgreSQL. |
| `DB_SSLMODE` | Нет | `disable` | Режим SSL для подключения к PostgreSQL (`disable` внутри локальной сети Compose; `require`/`verify-full` для внешней БД). |

### Аутентификация и CORS (`AUTH_*`, `JWT_*`, `CORS_*`)

> Переменные передаются в контейнер `app` через `env_file: .env` (в блоке `environment:` не дублируются). Перед включением `AUTH_REQUIRED=true` на сервере убедитесь, что в `.env` заданы `JWT_SECRET` (минимум 32 байта) и актуальный `CORS_ALLOWED_ORIGINS`.

| Переменная | Обязательна | По умолчанию | Описание |
| :--- | :---: | :--- | :--- |
| `JWT_SECRET` | **При `AUTH_REQUIRED=true` — да** | — | Секретный ключ подписи JWT-токенов (минимум 32 байта, одинаковый на всех экземплярах). |
| `JWT_TTL` | Нет | `24h` | Время жизни выдаваемых JWT-токенов (формат Go `time.Duration`). |
| `AUTH_REQUIRED` | На VPS — `true` | `false` (dev) | Включает обязательную JWT-аутентификацию для защищённых API-маршрутов. |
| `CORS_ALLOWED_ORIGINS` | Нет | `http://localhost:5173` | Список разрешённых Origin через запятую (при работе через Caddy на одном домене `/api/*` CORS не требуется). |

### Подтверждение email и приглашения (`SMTP_*`, `EMAIL_PUBLIC_BASE_URL`)

Для регистрации компании и приглашений сотрудников настройте SMTP и адрес frontend. Без SMTP приложение продолжает работать. Новая регистрация и отправка приглашений возвращают `503`, а существующие пользователи могут входить в систему.

| Переменная | Описание |
| :--- | :--- |
| `SMTP_ADDR` | Адрес SMTP-сервера в формате `host:port`. В обычном режиме соединение требует STARTTLS. |
| `SMTP_FROM` | Почтовый адрес отправителя на подтверждённом домене проекта. |
| `SMTP_USERNAME`, `SMTP_PASSWORD` | Учётные данные SMTP, если провайдер требует аутентификацию. Указывайте обе переменные вместе. |
| `EMAIL_PUBLIC_BASE_URL` | Публичный HTTPS-адрес frontend для ссылок приглашения. |
| `SMTP_ALLOW_LOCAL_INSECURE` | `true` разрешает SMTP без STARTTLS только для локального loopback-приёмника тестовых писем. По умолчанию `false`. |

#### Локальная проверка писем

[Mailpit](https://mailpit.axllent.org/docs/install/) принимает тестовые письма и показывает их в браузере. Запустите его отдельным процессом. [Параметры Mailpit](https://mailpit.axllent.org/docs/configuration/runtime-options/)

```bash
mailpit --smtp 127.0.0.1:1025 --listen 127.0.0.1:8025
```

При работающей локальной PostgreSQL запустите Go API из корня проекта. При необходимости укажите параметры этой БД через `DB_*`.

```bash
SMTP_ADDR=127.0.0.1:1025 \
SMTP_FROM=no-reply@example.test \
SMTP_ALLOW_LOCAL_INSECURE=true \
EMAIL_PUBLIC_BASE_URL=http://127.0.0.1:5173 \
CORS_ALLOWED_ORIGINS=http://127.0.0.1:5173 \
AUTH_REQUIRED=true JWT_SECRET="$(openssl rand -hex 32)" \
go run ./cmd/app
```

Запустите `npm run dev` из `frontend/` и откройте `http://127.0.0.1:5173`. При регистрации введите тестовый адрес, например `owner@example.test`. Код подтверждения и ссылки приглашений появятся в `http://127.0.0.1:8025`. На экране кода можно исправить адрес и через 60 секунд отправить новый код. Чтобы сохранить действующие сессии при перезапуске, используйте тот же локальный `JWT_SECRET`.

### Telegram-интеграция (`TELEGRAM_*`)

| Переменная | Обязательна | По умолчанию | Описание |
| :--- | :---: | :--- | :--- |
| `TELEGRAM_API_ID` | Для синка | — | Numeric API ID приложения Telegram (`my.telegram.org`). |
| `TELEGRAM_API_HASH` | Для синка | — | API Hash приложения Telegram. |
| `TELEGRAM_SESSION_KEY` | Для синка | — | Ключ шифрования сессий в БД: Base64 от ровно 32 случайных байт. |
| `TELEGRAM_SYNC_ENABLED` | Нет | `false` | Включает плановую фоновую синхронизацию. Первый импорт нового назначенного аккаунта запускается при доступной интеграции Telegram независимо от этого параметра. |
| `TELEGRAM_SYNC_INTERVAL` | Нет | `60s` | Интервал фоновой синхронизации (Go duration). |
| `TELEGRAM_SYNC_BATCH_LIMIT` | Нет | `100` | Максимальное число сообщений за один проход (`1..100`). |
| `TELEGRAM_SYNC_INITIAL_DAYS` | Нет | `30` | Глубина первичной загрузки истории в днях. |
| `TELEGRAM_PROXY` | Нет | — | URL прокси (`socks5://...` или `http://...`). |
| `USE_PROXY` | Нет | `false` | При явном `false` отключает использование `TELEGRAM_PROXY`. |
| `TELEGRAM_NO_PROXY` | Нет | `false` | При `true` принудительно отключает `TELEGRAM_PROXY`. |

### AI-саммари (`AI_*`)

| Переменная | Обязательна | По умолчанию | Описание |
| :--- | :---: | :--- | :--- |
| `AI_API_BASE_URL` | Нет | `https://api.openai.com/v1` | Базовый URL OpenAI-совместимого API. |
| `AI_API_KEY` | Для AI | — | API-ключ провайдера. При пустом значении AI отключён (эндпоинт генерации возвращает `503`), сервер продолжает работу. |
| `AI_MODEL` | Для AI | — | Имя модели OpenAI-совместимого провайдера (без дефолта). |
| `AI_TIMEOUT` | Нет | `30s` | Таймаут одного AI-запроса (Go duration, максимум `5m`). |
| `AI_MAX_MESSAGES` | Нет | `50` | Максимум сообщений, передаваемых в AI-саммари. |
| `AI_MAX_CHARS` | Нет | `12000` | Максимум символов контекста для AI-саммари и результата одного инструмента ассистента или MCP (для инструмента не меньше 2000). |

### AI-ассистент (`ASSISTANT_*`)

Адрес и ключ берутся из `AI_*`. Без `AI_API_KEY` или модели `POST /assistant/query` возвращает `503`, сервер продолжает работу.

| Переменная | Обязательна | По умолчанию | Описание |
| :--- | :---: | :--- | :--- |
| `ASSISTANT_MODEL` | Нет | `AI_MODEL` | Модель ассистента, должна поддерживать function calling. |
| `ASSISTANT_TIMEOUT` | Нет | `60s` | Предел на весь вопрос (Go duration, максимум `5m`). Одно обращение к LLM дополнительно ограничено `AI_TIMEOUT`. |
| `ASSISTANT_MAX_STEPS` | Нет | `5` | Максимум шагов с инструментами на вопрос (`1..10`). |
| `ASSISTANT_MAX_HISTORY_MESSAGES` | Нет | `10` | Сколько последних реплик истории учитывается. |
| `ASSISTANT_MAX_HISTORY_CHARS` | Нет | `8000` | Максимум символов истории. |

При остановке сервер ждёт текущие запросы до `max(AI_TIMEOUT, ASSISTANT_TIMEOUT) + 5s` и ещё до 5s фоновые воркеры, по умолчанию до 70s. В `docker-compose.yml` задан `stop_grace_period: 75s`; если увеличиваете эти таймауты, увеличьте и его, иначе Docker может оборвать долгий ответ ассистента.

### MCP-сервер и API-токены (`MCP_*`, `API_TOKEN_MAX_TTL`)

Внешние AI-клиенты подключаются к `/mcp` с персональным API-токеном со страницы «API-токены». Через штатный Caddy адрес — `https://<домен>/api/mcp`. Ключ `AI_API_KEY` для этого не нужен, но без `JWT_SECRET` нельзя войти и выпустить токен. Инструкция для клиентов: [docs/skills/telecorp-mcp/SKILL.md](docs/skills/telecorp-mcp/SKILL.md).

> **Внимание:** MCP отдаёт имена и тексты сообщений без псевдонимизации, и клиент передаёт их своей LLM. Если это недопустимо, задайте `MCP_ENABLED=false`.

| Переменная | Обязательна | По умолчанию | Описание |
| :--- | :---: | :--- | :--- |
| `MCP_ENABLED` | Нет | `true` | При `false` `/mcp` отвечает `404`; выпущенные токены по-прежнему можно посмотреть и отозвать. |
| `MCP_ALLOWED_ORIGINS` | Нет | — | Допустимые значения `Origin` через запятую, без `/` в конце. Пусто — любой запрос с `Origin` отклоняется; обычные MCP-клиенты этот заголовок не шлют. |
| `API_TOKEN_MAX_TTL` | Нет | `2160h` | Наибольший срок API-токена (Go duration, не меньше `24h`; `2160h` = 90 дней). |

Если прокси работает на том же хосте и обращается к API по `127.0.0.1`, он должен передавать локальный `Host` (например, `localhost`), иначе `/mcp` ответит `403`. Штатной схемы с Caddy в Docker Compose это не касается.

### Фоновые алерты

| Переменная | Обязательна | По умолчанию | Описание |
| :--- | :---: | :--- | :--- |
| `NO_REPLY_CHECK_INTERVAL` | Нет | `1m` | Интервал проверки неотвеченных чатов (Go duration). Поддерживается запасное имя `ALERT_CHECK_INTERVAL`. |

## 5. Сброс демо-стенда перед защитой

> **ВНИМАНИЕ:** команда полностью удаляет том `postgres_data` и все данные в локальной базе PostgreSQL. **НИКОГДА не запускайте её на production-сервере или боевой БД!**

На Linux / macOS (с `make`):
```bash
make reset-demo
```

На Windows (PowerShell / CMD) или без `make`:
```bash
docker compose down -v && docker compose up -d --build
```

Команда остановит контейнеры, удалит локальный volume `postgres_data`, пересоберёт и поднимет стек заново; при старте `app` автоматически прогонит все миграции и загрузит исходные демо-данные (`000007_seed_initial_data.up.sql`).
