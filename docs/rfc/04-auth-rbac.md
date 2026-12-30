# RFC 04: Аутентификация и роли

- **Статус**: Implemented (1A, 1B)
- **Дата**: 2026-11-29
- **Владелец**: Команда 1, участники 1A и 1B
- **Файлы 1A**: `.env.example`, `cmd/app/main.go`, `internal/config/{config,auth,auth_test}.go`, `internal/domain/auth.go`, `internal/handler/{auth,auth_test,email_verification,handler,middleware,observability_test,review_iteration3_test}.go`, `internal/storage/postgres/{auth,auth_test,user}.go`, `internal/usecase/{auth,auth_test,auth_token,company,interfaces,user}.go`, `migrations/000011_auth_and_access_logs.{up,down}.sql` и этот RFC.
- **Файлы 1B**: `cmd/app/main.go`, `internal/domain/auth.go`, `internal/handler/{account,account_sync,alert,chat,chat_analytics,chat_summary,chat_summary_generate_test,company,contact,employee,handler,handler_test,message,middleware,user,rbac_test,review_iteration3_test}.go`, `internal/storage/postgres/{access_log,account,account_daily_stats,alert,alert_test,chat,chat_contact_test,chat_summary,contact,message,rbac,rbac_test}.go`, `internal/usecase/{account,account_daily_stats,alert,alert_test,chat,chat_access,chat_access_test,chat_adversarial_test,chat_analytics,chat_analytics_test,chat_summary,chat_summary_generate,chat_summary_test,chat_test,company,contact,employee,interfaces,message,review_iteration3_test,user}.go` и этот RFC.

## 1. Фича

Владелец регистрирует компанию, входит в неё и выдаёт доступ менеджерам. Пользователи входят по электронной почте и паролю и могут получить данные своей учётной записи.

## 2. Бизнес-требования

- Регистрация создаёт компанию, активного сотрудника с должностью «Владелец» и пользователя с ролью `owner`. Один email может принадлежать только одному пользователю независимо от регистра букв.
- Приглашение доступно владельцу. Созданный пользователь получает роль `manager` и связывается с активным сотрудником компании владельца.
- Владелец работает с данными своей компании. Менеджер видит только назначенные ему аккаунты и их чаты, контакты, сообщения, аналитику диалога, саммари и алерты. Просмотр сотрудников, пользователей, общей аналитики и административные операции доступны владельцу.
- Менеджер получает доступ по текущим назначениям, пока связанный сотрудник его компании активен. Деактивация сохраняет назначения и историю. После неё вход менеджера и следующие запросы с его ранее выданным JWT возвращают `401`.

## 3. Технические требования

- Порядок изменений: domain/migrations → storage → usecase → handler/API → конфигурация и composition root. Интеграции Telegram/AI, зависимости и развёртывание в составе 1A не меняются.
- `AuthUsecase` использует `AuthRepository` и `CompanyRepository`. PostgreSQL выполняет регистрацию одной транзакцией. Приглашение проверяет сотрудника по `company_id` и `id` под блокировкой в той же транзакции, где создаётся пользователь.
- Для новых паролей требуется минимум 8 символов при пределе bcrypt в 72 байта. Хэши не сериализуются. Неверный пароль и неизвестный email дают одинаковый ответ. Email нормализуется в нижний регистр с удалением крайних пробелов.
- JWT использует HS256. Поля `sub` (ID пользователя в виде десятичной строки), `company_id`, `role`, `employee_id` (число или `null`), `exp` и `iat` проверяются при разборе. Верифицированные claims доступны в Gin и Go context.
- `JWT_SECRET` задаётся одинаковым на экземплярах приложения и содержит не менее 32 байт. Секрет обязателен при `AUTH_REQUIRED=true`. `JWT_TTL` по умолчанию `24h`. Без ключа регистрация и вход возвращают `503`. В режиме `AUTH_REQUIRED=false` отсутствие заголовка сохраняет локальный Dev Session. Переданный заголовок проверяется в обоих режимах.
- CORS использует точный список `CORS_ALLOWED_ORIGINS` через запятую, по умолчанию `http://localhost:5173`. Проверки включают JWT и bcrypt, транзакционный откат регистрации, активность и принадлежность сотрудника, HTTP-контракты, CORS, `go vet`, тесты с `-race` и сборку.
- В строгом режиме исключения для анонимного доступа ограничены `GET /health`, `GET /metrics` (закрыт снаружи через Caddy `404` на `/api/metrics*`, доступен только во внутренней сети Docker), `POST /auth/register`, `POST /auth/register/confirm`, `POST /auth/register/resend`, `POST /auth/invite/accept`, `POST /auth/login` и CORS preflight; на этих публичных маршрутах middleware пропускает запрос независимо от наличия устаревшего заголовка `Authorization`. У MCP отдельная проверка API-токена. Перед включением JWT на существующей базе следует проверить учётные записи и сбросить или удалить неподтверждённые: прежняя версия `POST /users` позволяла указать роль и хэш с клиента.
- 1B затрагивает модели контекста, usecase, PostgreSQL, HTTP и подключение журнала в composition root. JWT всегда задаёт компанию и роль, включая необязательный режим. Списки и записи SQL ограничиваются компанией и, где применимо, назначением менеджера. Фоновые задачи работают со своей явно заданной компанией. Отсутствие обязательного репозитория завершает операцию ошибкой.
- После успешного чтения сообщений с JWT приложение записывает `read_messages` синхронно перед отправкой ответа, включая пустые страницы. При отказе журнала выдача сообщений завершается с `500`. Отклонённые чтения и анонимный Dev Session не записываются.
- При входе и проверке JWT менеджера приложение сверяет роль, компанию, связь с сотрудником и его активность с PostgreSQL. Отсутствие действующей связи даёт `401`; ошибка БД завершает запрос с `500`. Записи по чатам и аудит дополнительно проверяют активность под блокировкой сотрудника.

## 4. Контракты

При настроенном JWT `cmd/app/main.go` подключает проверку email. Регистрация и приглашение завершаются после подтверждения адреса. Исходный одношаговый сценарий 1A сохранён в обработчиках без `SetEmailVerification`.

Пути указаны от корня. Тело ошибки сохраняет вид `{"error":"текст"}`. Объекты `user` и `company` используют текущие JSON-поля моделей. `no_reply_threshold` указывается целым числом наносекунд.

| Запрос | Вход | Успех | Ошибки |
|---|---|---|---|
| `POST /auth/register` | `{company_name, owner_name, email, password, timezone?, no_reply_threshold?}`. По умолчанию `Europe/Moscow` и 2 часа | `202 {verification_token, masked_email, expires_at, resend_at, delivery_failed?}` | `400` при неверных данных, `409` при занятом email, `429` при лимите отправок, `503` при недоступности сервиса |
| `POST /auth/register/resend` | `{verification_token, email?}` | `202` с обновлёнными данными подтверждения | `400`, `409`, `429`, `503` |
| `POST /auth/register/confirm` | `{verification_token, code}` | `201 {token, user, company}` | `400`, `409`, `503` |
| `POST /auth/login` | `{email, password}` | `200 {token, user}` | `400` при некорректном JSON, `401` с `invalid email or password`, `503` без JWT |
| `GET /me` | JWT | `200 {user, company}` | `401` при недействительном токене или отсутствии пользователя |
| `POST /users/invite` | JWT владельца, `{email, employee_id}`. Компания берётся из claims | `202 {"sent":true}` | `400` при неверных данных или неактивном сотруднике, `401` без JWT, `403` для менеджера, `404` для сотрудника вне компании, `409` при занятом email, `429`, `503` |
| `POST /auth/invite/accept` | `{token, password}` | `200 {token, user}` | `400`, `404`, `409`, `503` |

При подключённой проверке email `POST /users` возвращает владельцу `403` и направляет к `POST /users/invite`. В локальном Dev Session без ключа подписи доступно прямое создание пользователя (`201 {id, email}`).

На существующих маршрутах переданные клиентом ID компании игнорируются при наличии JWT. Для менеджера фильтр `employee_id` списка чатов определяется назначением из JWT. Чужое назначение внутри компании возвращает `403`, отсутствующие или чужие данные могут возвращать `404`. При локальном Dev Session с явно заданным нулевым или отрицательным ID в JSON возвращается `400`; прежние значения по умолчанию используются для отсутствующих полей.

## 5. Схема БД

- `000011_auth_and_access_logs.up.sql` добавляет уникальный индекс `users(LOWER(email))` поверх существующего `UNIQUE(email)` и таблицу `access_logs`.
- `access_logs` содержит `id BIGSERIAL PRIMARY KEY`, обязательные `company_id BIGINT` и `user_id BIGINT` с внешними ключами на `companies` и `users` и каскадным удалением. Опциональный `chat_id BIGINT` ссылается на `chats` с `ON DELETE SET NULL`. `action VARCHAR(64) NOT NULL` и `created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()` описывают событие. Индекс `(company_id, created_at DESC)` поддерживает просмотр событий компании.
- При существующих конфликтах регистра миграция останавливается целиком до ручного разрешения дубликатов. Данные пользователей сохраняются. Down-миграция удаляет новый индекс и таблицу журнала в обратном порядке.
- 1B использует схему `000011`. Запись журнала связывает пользователя и чат с компанией через пользователя и аккаунт чата. Журнал содержит идентификаторы, действие и время.
