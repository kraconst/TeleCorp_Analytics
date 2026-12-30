# Релиз Wave 3 · инструкция для дежурного

**Область применения.** Команды обновления ниже рассчитаны на PostgreSQL 16 и переход с `c954407` (24 миграции) на Wave 3 (27 миграций). Ветка вошла в [main через PR №3](https://github.com/kraconst/TeleCorp_Analytics/pull/3). [CI коммита слияния](https://github.com/kraconst/TeleCorp_Analytics/actions/runs/52716836759) завершился успешно. Слияние не обновляет сервер автоматически. Песочница в релиз не входит.

**Если в исходной базе 13 миграций**, не применяйте команды разделов 3–8 без адаптации. [Проверка CI](../.github/ci/migrations.py) покрывает переходы 13 → 27 и 24 → 27 и восстановление дампов в отдельные базы. Обратные миграции возвращают только к 24. Для прежней схемы 13 нужна проверенная копия исходной БД и согласованный план сохранения новых записей.

| Ситуация | Действие |
|---|---|
| Первый запуск | [Настроить окружение](#env), затем [запустить с пустой БД](#first) |
| Обновление работающей установки | [Подготовка](#prepare) → [копия и пробное восстановление](#backup) → [переключение](#deploy) → [приёмка](#check) |
| Регрессия приложения при исправной БД | [Вернуть предыдущие API и UI](#rollback), сохранив новую схему |
| Нужна именно прежняя схема | [Откатить миграции](#down) после сохранения данных Wave 3 |
| База повреждена | [Восстановить копию в другую БД](#restore) и проверить её до переключения |

## Что меняется

- Чаты обновляются автоматически. Исправлены привязка Telegram, передача аккаунта, статусы ожидания, теги, адаптивность и сохранение открытой истории.
- Вкладка «Метрики» поддерживает формулы, фильтры, сравнение периодов, переходы в чаты, группировки и вклад сотрудников за периоды ответственности. Владелец может включить проверку порогов каждые 15 минут с уведомлениями в приложении. [RFC 12](rfc/12-custom-metrics-builder.md)
- Гибридный поиск использует локальную BGE-M3 по умолчанию при настроенном OpenSearch. Обновлены проверка доступа к истории помощника и обработка личных чатов. [RFC 09](rfc/09-vector-and-elastic-search.md) · [RFC 10](rfc/10-ai-assistant-and-mcp.md)
- Псевдонимизация использует локальные Slovnet и pymorphy3. Задания саммари переживают перезапуск. [RFC 13](rfc/13-ai-summary-pseudonymisation.md) · [RFC 14](rfc/14-durable-summary-queue.md)

| Миграция | Добавляет | Что удалит обратная миграция |
|---|---|---|
| `000025_custom_metrics` | `metric_widgets` | Сохранённые виджеты и их настройки |
| `000026_metric_notifications` | Уведомления, отметки прочтения, `checked_at` и индексы | Историю уведомлений, прочтения и время проверки |
| `000027_summary_jobs` | `summary_jobs` и последовательность аренды | Все оставшиеся задания, включая отложенные и ошибочные |

<a id="env"></a>
## 1. Настройка окружения

Шаблон [`.env.example`](../.env.example) находится рядом с [`docker-compose.yml`](../docker-compose.yml). Правьте закрытый файл `.env` в каталоге конкретной версии. При обновлении переносите **старый файл целиком** и меняйте только нужные параметры. Не подменяйте его шаблоном. Уберите конфликтующие экспортированные переменные из оболочки. В Compose блок `environment` переопределяет `env_file`. Обычный `go run ./cmd/app` не загружает файл.

**Только для новой установки**, из корня исходников, в Bash с отключённой трассировкой. Команда создаёт локальные секреты без вывода их значений и отказывается перезаписывать файл.

```bash
set -euo pipefail
set +x
umask 077
test ! -e .env
python3 - <<'PY'
import base64, pathlib, secrets
values = {
    "AUTH_REQUIRED": "true",
    "JWT_SECRET": secrets.token_hex(32),
    "DB_PASSWORD": secrets.token_hex(32),
    "TELEGRAM_SESSION_KEY": base64.b64encode(secrets.token_bytes(32)).decode(),
    "MCP_ENABLED": "false",
}
with open(".env", "x", encoding="utf-8") as dst:
    for line in pathlib.Path(".env.example").read_text(encoding="utf-8").splitlines():
        key = line.partition("=")[0]
        print(key + "=" + values[key] if key in values else line, file=dst)
PY
chmod 600 .env
```

| Группа | Что установить или проверить |
|---|---|
| PostgreSQL | Сохранить `DB_USER`, `DB_PASSWORD`, `DB_NAME`, текущий том и имя Compose-проекта. Замена пароля в файле не меняет пароль существующей роли. Штатный контейнер API обращается к `postgres:5432`. Если БД внешняя, адаптируйте override и команды копирования. |
| Вход | `AUTH_REQUIRED=true`, прежний `JWT_SECRET` длиной от 32 байт, `JWT_TTL=24h`. Смена секрета завершит текущие сессии. `CORS_ALLOWED_ORIGINS` — точные адреса разрешённых фронтов со схемой и портом через запятую. |
| Сайт | `CADDY_HTTP_PORT` — прежний порт хоста. Базовый [Caddyfile](../Caddyfile) обслуживает HTTP. Сохраните действующую схему HTTPS, прокси, сертификаты, их хранилище и автопродление. Не публикуйте дополнительный HTTP-вход в обход HTTPS. |
| Почта | Для новой компании и приглашений заполнить `SMTP_ADDR=smtp.example.com:587`, `SMTP_FROM=no-reply@example.com`, `SMTP_USERNAME` и `SMTP_PASSWORD` от провайдера, `SMTP_ALLOW_LOCAL_INSECURE=false`, `EMAIL_PUBLIC_BASE_URL=https://app.example.com`. Заменить примеры на свои значения. Нужен STARTTLS, порт 465 с неявным TLS не подходит. Логин и пароль задаются парой. При отключённой почте оставьте все пять строковых параметров пустыми. Существующие пользователи смогут войти, регистрация и отправка приглашений вернут 503. |
| Telegram | `TELEGRAM_API_ID`, `TELEGRAM_API_HASH` и **прежний** `TELEGRAM_SESSION_KEY` (Base64 от 32 байт). Потеря ключа лишит доступа к сохранённым сессиям. Для фонового импорта `TELEGRAM_SYNC_ENABLED=true`, `TELEGRAM_SYNC_INTERVAL=60s`, `TELEGRAM_SYNC_BATCH_LIMIT=100`, `TELEGRAM_SYNC_INITIAL_DAYS=30`. Для прокси нужны `USE_PROXY=true` и доступный из контейнера `TELEGRAM_PROXY`. Телефон и путь к файлу сессии относятся к CLI. |
| AI | `AI_API_BASE_URL`, `AI_API_KEY`, `AI_MODEL` от выбранного совместимого провайдера. Не оставляйте адрес другого провайдера при замене ключа. `ASSISTANT_MODEL` наследует основную модель, нужна поддержка вызова инструментов. Без ключа новые задания не создаются, уже записанные ждут включения. История сама не отправляется на пересчёт. |
| Локальная обработка | `NER_ENABLED=true`, `NER_TIMEOUT=15s`. В Compose оставьте `NER_URL` незаданным или используйте `http://slovnet:8091`. Адрес `127.0.0.1` внутри API ведёт в сам контейнер. При недоступности Slovnet защищённые запросы блокируются. Не отключайте NER для обхода сбоя. |
| Поиск | Пустой `OPENSEARCH_URL` оставляет поиск `auto` через PostgreSQL. Явные режимы OpenSearch и переиндексация тогда возвращают 503. Для внешнего кластера задайте адрес, `OPENSEARCH_INDEX` и учётные данные. Профиль `search` из репозитория предназначен для локальной разработки, плагин безопасности в нём отключён. |
| Эмбеддинги | `EMBEDDING_MODEL=bge-m3`, `EMBEDDING_DIMENSIONS=1024`, `EMBEDDING_API_KEY=local` для Ollama, `EMBEDDING_API_BASE_URL` — достижимый из API адрес с `/v1`. Модель заранее загрузить на узле Ollama командой `ollama pull bge-m3`. Compose не запускает Ollama. Для полнотекстового режима без векторов задайте `EMBEDDING_MODEL=none`. |
| MCP | Если внешний доступ не согласован, задайте `MCP_ENABLED=false`. При включении проверьте `MCP_ALLOWED_ORIGINS` и `API_TOKEN_MAX_TTL=2160h`. Внешний клиент получает доступные ему исходные тексты и может передать их своей модели. |

Псевдонимизация снижает риск раскрытия данных, но возможны пропуски и узнаваемый контекст. Словарь для восстановления маркеров саммари и ассистента живёт в памяти запроса. Провайдер эмбеддингов получает текст с типизированными метками. Полнотекстовый индекс содержит исходные тексты. Не используйте боевые данные для пробной проверки.

<a id="first"></a>
## 2. Первая установка

Выполняйте только для нового проекта после настройки файла и внешнего HTTPS. Потребуются Docker Compose v2 с поддержкой `env_file.required`, `up --wait`, Node.js 24.15+ (ветка 24.x, как в CI) с npm, Python 3, Git, Bash и curl. Сборка Slovnet загружает зависимости и файлы моделей. Доступ к ним нужен на этапе сборки. Сборка фронта выполняется отдельно.

```bash
set -euo pipefail
docker compose config --quiet
( cd frontend && npm ci && npm run build )
test -s frontend/dist/index.html
chmod -R a+rX frontend/dist
docker compose up -d --build --wait --wait-timeout 240 postgres slovnet app caddy
docker compose ps
```

Проверьте сайт по разделу 5. На новом томе API применит всю цепочку миграций, включая начальные записи `000007`. Не используйте сброс демо для обновления.

<a id="prepare"></a>
## 3. Подготовка обновления без остановки

Пример для Linux, Bash и одного Compose-проекта с сервисами `postgres`, `app`, `caddy`. Все блоки обновления выполняйте последовательно в отдельной оболочке из **каталога действующей версии**. Сначала проверьте имя проекта, реальные файлы Compose, расположение БД и внешнего TLS. Если они отличаются, перенесите параметры запуска в функции ниже до выполнения команд. Учитывайте также внешние воркеры, cron и балансировщик.

Ниже используется новый каталог релиза, старый остаётся на месте. Не выполняйте `git pull` в активном каталоге. На сервере должен быть доступен проверенный Git-объект. Если доставлено слияние с другим SHA, проверьте его diff и результаты CI, затем укажите фактический SHA. Каталоги релизов и резервных копий должны лежать вне обоих контекстов сборки. Убедитесь, что есть место для сборки, двух копий базы и архивов.

```bash
set -euo pipefail
set +x
umask 077
OLD=$(pwd -P)
test -f "$OLD/.env" && test -s "$OLD/frontend/dist/index.html" || exit 1
TARGET=$(git rev-parse --verify '4a41ffd71c9333b896dfef04f18e0290aa8bb602^{commit}')
STAMP=$(date -u +%Y%m%dT%H%M%SZ)
NEW="$HOME/telecorp-releases/$STAMP"
BK="$HOME/telecorp-backups/$STAMP"
mkdir -p "$HOME/telecorp-releases" "$HOME/telecorp-backups"
mkdir -m 700 "$NEW" "$BK"
docker compose ls
# Укажите фактическое имя действующего проекта.
read -r -p 'Имя действующего Compose-проекта > ' PROJECT
test -n "$PROJECT"
old() { docker compose -p "$PROJECT" --project-directory "$OLD" --env-file "$OLD/.env" -f "$OLD/docker-compose.yml" "$@"; }
next() { docker compose -p "$PROJECT" --project-directory "$NEW" --env-file "$NEW/.env" -f "$NEW/docker-compose.yml" "$@"; }
old ps
PG_ID=$(old ps -q postgres)
APP_ID=$(old ps -q app)
test -n "$PG_ID" && test -n "$APP_ID" || exit 1
docker inspect -f '{{range .Mounts}}{{println .Destination .Name .Source}}{{end}}' "$PG_ID"
# Файлы приложения внутри образа должны быть доступны непривилегированному UID.
( umask 022; git archive "$TARGET" | tar -x -C "$NEW" )
# Верхние каталоги должны оставаться закрытыми, SPA доступна Caddy через bind mount.
chmod 700 "$NEW" "$BK"
printf '%s\n' "$PROJECT" "$OLD" "$NEW" "$TARGET" "$STAMP" > "$BK/release.txt"
```

**Пауза для сверки.** Флаг `-f` исключает автоматическое подключение override. При наличии override явно добавьте в обе функции соответствующие `-f` после основного файла. Сравните и перенесите серверные настройки Caddy, портов, томов, TLS, поиска, маршрутизации и сетей в новый каталог. Не затирайте их версией из Git. При нестандартных подключениях сохраните отдельную копию этих файлов и ключей в закрытом хранилище. Убедитесь, что `old ps` показывает именно действующие контейнеры, а путь тома соответствует ожидаемому. При отличиях остановитесь до выключения сервисов.

```bash
install -m 600 "$OLD/.env" "$BK/env.before"
install -m 600 "$OLD/.env" "$NEW/.env"
cp "$OLD/Caddyfile" "$OLD/docker-compose.yml" "$BK/"
tar -C "$OLD/frontend" -czf "$BK/frontend-before.tgz" dist
OLD_IMAGE=$(docker inspect -f '{{.Image}}' "$APP_ID")
PIN="telecorp-local:before-$STAMP"
docker image tag "$OLD_IMAGE" "$PIN"
printf 'services:\n  app:\n    image: %s\n' "$PIN" > "$BK/pin.yml"
printf '%s\n' "$OLD_IMAGE" > "$BK/old-image.id"
docker image save "$PIN" | gzip > "$BK/app-before.tar.gz"
# Редактируйте только новую копию согласно разделу 1.
vi "$NEW/.env"
next config --quiet
( cd "$NEW/frontend" && npm ci && npm run build )
test -s "$NEW/frontend/dist/index.html"
chmod -R a+rX "$NEW/frontend/dist"
next build app slovnet
next run --rm --no-deps --entrypoint python slovnet -c 'import os; assert os.getuid() == 65534; open("/app/server.py").close()'
```

При ошибке сборки действующие контейнеры продолжают работать. Не публикуйте вывод `docker compose config` без `--quiet`. Он может содержать раскрытые секреты. Если меняете таймауты, проверьте `stop_grace_period` в [DEPLOY.md](../DEPLOY.md).

<a id="backup"></a>
## 4. Окно обслуживания и резервная копия

Закройте пользовательский трафик на внешнем прокси и остановите сторонние процессы записи. Убедитесь, что нет активных синхронизаций. Если доступен только встроенный Caddy, с момента остановки интерфейс будет недоступен. После остановки API до приёмки не запускайте параллельно вторую версию с теми же Telegram-сессиями. При ошибке до обновления верните прежние сервисы по разделу 6.

```bash
pg() { old exec -T postgres sh -ec 'exec psql -X -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" "$@"' sh "$@"; }
inventory() {
  cat <<'SQL'
SELECT version FROM schema_migrations ORDER BY version;
SELECT format('SELECT %L, count(*) FROM public.%I;', tablename, tablename)
FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'schema_migrations'
ORDER BY tablename
\gexec
SQL
}
dumpdb() {
  local out="$1"
  test ! -e "$out" && test ! -e "$out.part" || return 1
  old exec -T postgres sh -ec 'exec pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' > "$out.part"
  test -s "$out.part"
  old exec -T postgres pg_restore --list < "$out.part" > "$out.list"
  mv "$out.part" "$out"
  sha256sum "$out" > "$out.sha256"
}
restore_copy() {
  local src="$1" dest="$2"
  sha256sum -c "$src.sha256" || return 1
  old exec -T postgres sh -ec 'exec createdb -U "$POSTGRES_USER" -T template0 "$1"' sh "$dest" || return 1
  old exec -T postgres sh -ec 'exec pg_restore -U "$POSTGRES_USER" -d "$1" --exit-on-error --single-transaction' sh "$dest" < "$src"
}
old stop caddy app
pg -Atc 'SELECT current_database(), current_user, current_setting($$server_version$$)'
inventory | pg -qAt > "$BK/before.txt"
# Сравнить все имена применённых миграций, а не только максимальный номер.
expected() { (cd "$NEW/migrations" && printf '%s\n' *.up.sql | LC_ALL=C sort); }
expected | sed -n '1,24p' > "$BK/main.versions"
pg -Atc 'SELECT version FROM schema_migrations ORDER BY version' > "$BK/current.versions"
diff -u "$BK/main.versions" "$BK/current.versions"
dumpdb "$BK/before.dump"
PROBE="restore_check_$STAMP"
restore_copy "$BK/before.dump" "$PROBE"
inventory | old exec -T postgres sh -ec 'exec psql -X -qAt -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$1"' sh "$PROBE" > "$BK/probe.txt"
diff -u "$BK/before.txt" "$BK/probe.txt"
```

При любом отличии выясните причину до продолжения. Инвентаризация сравнивает версии и количество строк, но не значения каждого поля. Сверьте также выборочно историю назначений, ручные правки и последние сообщения. Пробная БД содержит чувствительные данные. Ограничьте доступ и удалите её по процедуре хранения резервных копий после приёмки. Перенесите архивы, контрольные суммы и закрытые конфиги в защищённое хранилище вне хоста. Дамп PostgreSQL не включает роли кластера, файлы конфигурации, сертификаты, модели и индекс OpenSearch. Для восстановления на новом сервере заранее подготовьте роли, расширения и прежние ключи. Для внешнего OpenSearch используйте принятую процедуру снимков либо запланируйте построение нового индекса.

<a id="deploy"></a>
## 5. Переключение и приёмка

Оставьте PostgreSQL работающим. Используйте сохранённое имя проекта. Для действующего внешнего OpenSearch проверьте доступность адреса из сети API. Убедитесь, что старые индексаторы остановлены. При первом обновлении с важными данными держите исходящие интеграции в согласованном режиме обслуживания до проверки подключения БД.

```bash
test "$(next ps -q postgres)" = "$PG_ID"
next up -d --no-deps --no-build --wait --wait-timeout 240 slovnet
next up -d --no-deps --no-build --force-recreate --wait --wait-timeout 180 app
next exec -T app wget -qO- http://127.0.0.1:8080/health
expected > "$BK/wave3.versions"
pg -Atc 'SELECT version FROM schema_migrations ORDER BY version' > "$BK/after.versions"
diff -u "$BK/wave3.versions" "$BK/after.versions"
inventory | pg -qAt > "$BK/after.txt"
next up -d --no-deps --force-recreate caddy
next ps
# Укажите реальный внешний адрес сайта с портом при необходимости, без завершающего слеша.
PUBLIC=https://app.example.com
curl -fsS --retry 5 "$PUBLIC/api/health"
curl -fsS "$PUBLIC/" | grep -q 'id="root"'
```

API запускает `*.up.sql` в порядке имён. Каждый файл и запись в `schema_migrations` фиксируются одной транзакцией. Если упала `000026`, `000025` уже может быть применена. Проверьте журнал, устраните причину и запустите тот же релиз повторно. Не отмечайте неудачную миграцию вручную. При недоступности нового API перейдите к разделу 6. Не пытайтесь исправить пустой интерфейс созданием новой компании, пока не сверили БД, каталог статики и ответ `/api/health`.

<a id="check"></a>
### Контроль перед открытием трафика

- [ ] `/api/health` возвращает HTTP 200 с `db=ok`. Это проверка PostgreSQL. Сверены имена миграций, контрольные количества и текущий том. Любое уменьшение числа компаний, пользователей, сообщений или саммари требует расследования. Фоновые процессы могут изменить технические таблицы.
- [ ] Сайт открывается по HTTPS, загружаются JS и CSS, версия UI соответствует API. Проверены прямой переход на `/metrics` и обновление страницы. Внутренний `/api/metrics` через штатный Caddy закрыт.
- [ ] В тестовой компании проверены вход владельца и менеджера, ограничения доступа, история и ручные правки саммари. Для регистрации проверены письмо и код, если отправка разрешена. Новое приглашение отменяет прежнюю ссылку.
- [ ] Проверены состояние Telegram, повторная синхронизация без дублей и отсутствие повторного запроса авторизации. На стенде используйте только тестовые аккаунты. В рабочей БД не инициируйте массовую синхронизацию ради проверки.
- [ ] Виджет сохраняется после перезагрузки. Порог с включёнными уведомлениями проверяется при запуске и раз в 15 минут. Прочитанное уведомление не дублируется при сохранении того же условия.
- [ ] При включённом AI контейнер Slovnet здоров. До готовности локального распознавателя очередь ждёт. После запуска контролируйте задания и ошибки по двум замерам. При отключённом AI старые задачи остаются в БД. Временная ошибка генерации допускает один повтор. После исчерпания попыток задача ждёт нового сообщения.
- [ ] Если включён OpenSearch, после перехода на Wave 3 запустите `POST /api/search/reindex` от владельца **каждой компании** в авторизованной сессии. Тело не требуется. Даже при прежних имени индекса, модели и размерности нужно пересчитать векторы рабочих сообщений из-за изменения маскирования текста. Повторите переиндексацию при последующей смене любого из этих параметров.
- [ ] Дождитесь обработки, проверьте выдачу и `mode_used`. Переиндексация не удаляет старые документы личных чатов и данные, уже переданные провайдеру. Для изоляции прежних документов используйте новый префикс индекса и ограничьте доступ к старому до конца окна отката. При отключённом OpenSearch пропустите переиндексацию и проверьте поиск в режиме `auto`. Допустимы `mode_used=postgres` и `degraded=true`.
- [ ] Если MCP включён, проверьте список инструментов и отзыв тестового токена. Для личного чата проверьте исключение из рабочих метрик, поиска и инструментов. Расширенный [сценарий приёмки](wave3-manual-test.md).

```bash
pg -c 'SELECT count(*) AS total, count(lease_id) AS leased, count(failed_at) AS failed FROM summary_jobs'
pg -c 'SELECT count(*) AS pending, count(*) FILTER (WHERE attempts > 0) AS retries FROM search_index_outbox'
next exec -T app wget -qO- http://127.0.0.1:8080/metrics | grep '^telecorp_ai_summary_queue_depth '
```

Зафиксируйте время, SHA, каталог активной версии, имя проекта, расположение резервной копии и результаты проверок. Переведите служебные скрипты и последующие команды Compose на новый каталог с теми же параметрами проекта. Откройте трафик и наблюдайте минимум один цикл проверки порогов. При росте ошибок, потере доступа к данным или неверной изоляции остановите релиз.

<a id="rollback"></a>
## 6. Быстрый откат приложения

Запуск старого API на расширенной схеме проверяли для пары `c954407` и `9f20f98`. До переключения подтвердите совместимость именно для выбранных сборок на отдельном стенде. Это предпочтительный вариант при исправной базе. Сохраните старую статику, исходные настройки, индекс и образ. Новые виджеты и очередь останутся в БД, но прежний API их не обрабатывает. Учтите отличия прежней версии в защите данных перед возобновлением AI и индексации.

Снова закройте трафик. Если открыта новая оболочка, восстановите `OLD`, `NEW`, `PROJECT`, `TARGET` и `STAMP` из `release.txt`, укажите `BK` и `PUBLIC`, повторите определения функций. Не выполняйте подготовку заново. При возврате до первого переключения вместо `next stop` достаточно убедиться, что новый API не запущен.

```bash
set -euo pipefail
set +x
umask 077
previous() { old -f "$BK/pin.yml" "$@"; }
next stop caddy app slovnet
if ! docker image inspect "telecorp-local:before-$STAMP" >/dev/null 2>&1; then
  gzip -dc "$BK/app-before.tar.gz" | docker image load
fi
previous up -d --no-deps --no-build --force-recreate --wait --wait-timeout 180 app
test "$(docker inspect -f '{{.Image}}' "$(previous ps -q app)")" = "$(cat "$BK/old-image.id")"
previous up -d --no-deps --force-recreate caddy
previous ps
curl -fsS --retry 5 "$PUBLIC/api/health"
```

Проверьте прежний UI, вход, последние сообщения и количество строк. Оставьте `pin.yml` подключённым при дальнейших запусках до выбора новой версии. Сборка могла переместить стандартный тег образа. При смене индекса восстановите прежние настройки и доиндексируйте пропущенные сообщения. Повторное обновление на той же схеме пропускает уже зафиксированные миграции.

<a id="down"></a>
## 7. Возврат схемы к 24 миграциям

**Только при явной необходимости и принятой потере данных новых таблиц.** Не выполняйте при частично обновлённой схеме. Не используйте вместе с восстановлением дампа. Остановите все экземпляры API и воркеры. По возможности дождитесь пустой очереди. Сохраните отдельную копию текущей базы. Для обычного отката достаточно раздела 6.

```bash
set -euo pipefail
set +x
umask 077
next stop caddy app slovnet
expected > "$BK/wave3.versions"
pg -Atc 'SELECT version FROM schema_migrations ORDER BY version' > "$BK/pre-down.versions"
diff -u "$BK/wave3.versions" "$BK/pre-down.versions"
dumpdb "$BK/before-down.dump"
(
  set -e
  cd "$NEW/migrations"
  for name in 000027_summary_jobs 000026_metric_notifications 000025_custom_metrics; do
    cat "$name.down.sql"
    printf "\nDELETE FROM schema_migrations WHERE version = '%s.up.sql';\n" "$name"
  done
) > "$BK/down.sql"
pg --single-transaction -f - < "$BK/down.sql"
pg -Atc 'SELECT version FROM schema_migrations ORDER BY version' > "$BK/down.versions"
diff -u "$BK/main.versions" "$BK/down.versions"
```

Запустите только предыдущую версию по разделу 6. Если запустить Wave 3, она снова создаст удалённые таблицы пустыми. При ошибке транзакции изменения откатятся целиком. Сохраните журнал ошибки и проверьте фактическую схему.

<a id="restore"></a>
## 8. Аварийное восстановление

Восстановление копии `before.dump` возвращает состояние **на момент снятия**. Все последующие изменения отсутствуют в этой копии. Сначала прекратите запись, по возможности сделайте отдельный снимок повреждённой базы, согласуйте точку восстановления. Не удаляйте рабочую БД и не восстанавливайте поверх неё.

```bash
set -euo pipefail
set +x
umask 077
next stop caddy app slovnet
RECOVERED="recovered_$(date -u +%Y%m%d%H%M%S)"
restore_copy "$BK/before.dump" "$RECOVERED"
inventory | old exec -T postgres sh -ec 'exec psql -X -qAt -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$1"' sh "$RECOVERED" > "$BK/recovered.txt"
diff -u "$BK/before.txt" "$BK/recovered.txt"
printf 'services:\n  app:\n    environment:\n      DB_NAME: "%s"\n      OPENSEARCH_URL: ""\n' "$RECOVERED" > "$BK/recovery.yml"
recovered() { old -f "$BK/pin.yml" -f "$BK/recovery.yml" "$@"; }
recovered up -d --no-deps --no-build --force-recreate --wait --wait-timeout 180 app
recovered up -d --no-deps --force-recreate caddy
recovered exec -T app printenv DB_NAME
curl -fsS --retry 5 "$PUBLIC/api/health"
```

Для запуска необходим доступный прежний образ из раздела 6. Сохраните оба override в конфигурации эксплуатации. После переключения `pg` и `dumpdb` из раздела 4 по-прежнему указывают на исходную БД. Перенастройте их и регламентные копии на `RECOVERED`, проверьте следующий бэкап и восстановление. Сверьте историю, роли и сессии, пересоздайте поисковый индекс с новым префиксом из восстановленного источника. До этого отключите обращение к несогласованному индексу. Не возвращайте трафик до контрольной проверки.

## Результаты предыдущих проверок

- На синтетической PostgreSQL 16 отрепетированы обновление `c954407 → f28df97`, повторный запуск, возврат прежнего API, обратные миграции, восстановление обоих дампов и сбой в миграции 26. Сверены 51 200 сообщений, 1 024 ручных саммари, назначения, теги и счётчики ID. Сообщение, добавленное после обновления, сохранилось после обратных миграций.
- На `9f20f98` отдельно проверены совместная работа собранных UI и API, регистрация, передача аккаунта, доступы, поиск, MCP и сохранность уведомлений после перезапусков. Использовались PostgreSQL, OpenSearch, Slovnet и локальная BGE-M3. Telegram, SMTP и ответы генеративной модели имитировались.
- Перед публикацией отдельно проверьте CI итогового SHA, действующий Compose-проект, реальные маршруты HTTPS, доставку почты и доступность разрешённых провайдеров. Эти проверки нельзя подтвердить локальной синтетикой.
