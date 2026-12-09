# RFC sandbox-03: Фейковый MTProto-клиент для песочницы

- **Status:** Implemented
- **Date:** 2026-12-09
- **Owner:** TeleCorp Analytics (трек 4 песочницы, `docs/test_sandbox.md`)
- **Changed files:** `internal/sim/client.go`, `internal/sim/client_test.go`

## 1. Фича

Разработчик и тестировщик могут проверить загрузку переписок, метрики и алерты «нет ответа» на заранее подготовленных диалогах без живых Telegram-аккаунтов. Песочница получает подменённый источник переписок, который ведёт себя как настоящий Telegram, включая догрузку только новых сообщений при повторной загрузке.

## 2. Бизнес-требования

- **Пользовательские сценарии:**
  - Раннер песочницы (трек 4, `internal/sim/runner.go`, вне этого RFC) заполняет фейковый клиент диалогами пяти аккаунтов и вызывает реальный `SyncUsecase.SyncAccount` для каждого аккаунта. В БД появляются контакты, чаты, сообщения и дневная статистика, как после настоящей синхронизации.
  - Разработчик дописывает в уже синхронизированный диалог новые сообщения и повторно запускает синхронизацию, чтобы проверить инкрементальный импорт и пересчёт `awaiting_reply_since`.
  - Разработчик пишет unit-тесты, которые используют фейковый клиент вместо ручных стабов `TelegramSyncClient`.
- **Роли и права:**
  - Фейковый клиент не проверяет роли: права проверяет `SyncUsecase` (`requireOwner`) до обращения к клиенту. Контекст без auth claims даёт права owner (`domain.ManagerEmployee` возвращает `nil, nil`).
  - Данные клиента разделены по паре (`companyID`, `accountID`). Тот же `accountID` в другой компании считается незарегистрированным аккаунтом.
- **Разрешённые и запрещённые действия:**
  - Клиент только отдаёт заранее переданные данные; он не пишет в БД, не меняет статус аккаунта и не хранит сессии.
  - Клиент не импортирует генератор персон и сценариев (`internal/sim/personas.go`) и ничего не знает о сценариях.
  - Некорректные данные при заполнении отвергаются целиком и не сортируются молча; состояние аккаунта при ошибке не меняется частично.
  - Код вне `internal/sim/client.go` и `internal/sim/client_test.go` не меняется.
- **Граничные случаи:**
  - Аккаунт без диалогов: `ListDialogs` возвращает пустой не-nil срез, синхронизация завершается с 0 чатов.
  - Диалог без сообщений: `ListHistory` возвращает пустой не-nil срез; `SyncUsecase` пропускает такой диалог при нулевом checkpoint.
  - `afterID` больше либо равен последнему ID: пустой не-nil срез.
  - Аккаунт не зарегистрирован в клиенте: синхронизация аккаунта прерывается ошибкой `usecase.ErrTelegramSessionInvalid`, статус аккаунта в БД не меняется.
  - Отменённый контекст: клиент возвращает `ctx.Err()`, не вызывая колбэк и не читая данные.
  - Reader использован после возврата колбэка `WithAccount`: ошибка.
- **Non-goals:** групповые чаты и каналы; медиа-файлы (передаётся только `MediaType`); имитация FLOOD_WAIT/429 и сетевых сбоев (возможен отдельный RFC); изменение статуса аккаунта и сохранение сессий; лимит пачки `SyncBatchLimit` и отсечка начальной глубины `TELEGRAM_SYNC_INITIAL_DAYS`; раннер, CLI, персоны, LLM-генератор и цель Makefile (другие треки); HTTP-контракты.
- **Наблюдаемые критерии приёмки:**
  1. `*sim.Client` проходит compile-time проверку `usecase.TelegramSyncClient`, reader проходит проверку `usecase.TelegramAccountReader`.
  2. `ListHistory(dialog, 0)` возвращает все сообщения диалога по возрастанию `TelegramMessageID`.
  3. `ListHistory(dialog, N)` возвращает только сообщения с ID строго больше `N`; при `N` не меньше последнего ID возвращает пустой не-nil срез.
  4. `ListHistory` с `afterID < 0` или `afterID > math.MaxInt32` возвращает ошибку, для которой `errors.Is(err, domain.ErrValidation)`.
  5. `ListHistory` для диалога, не полученного через `ListDialogs` этого же reader, возвращает ошибку `domain.ErrValidation`.
  6. `ListDialogs` возвращает диалоги по убыванию `LastMessageAt`, при равенстве по возрастанию `TelegramUserID`; нулевой `LastMessageAt` заменяется на `SentAt` последнего сообщения.
  7. Отдаваемые сообщения имеют `ID == 0` и `ChatID == 0`; изменение возвращённых срезов и `MediaType` не меняет данные клиента, и наоборот.
  8. `SetAccount` и `AppendMessages` отвергают с `domain.ErrValidation`: неположительные `companyID`/`accountID`/`TelegramUserID`, повтор `TelegramUserID` в аккаунте, отрицательный `UnreadCount`, ID вне `1..math.MaxInt32`, не строго возрастающие ID или `SentAt` внутри диалога, нулевой `SentAt`, `Direction` кроме `in`/`out`, первый новый ID в `AppendMessages`, не больший последнего существующего. После ошибки данные аккаунта прежние.
  9. `AppendMessages` для неизвестного аккаунта или диалога возвращает `domain.ErrNotFound`.
  10. `WithAccount` с `fn == nil` или неположительными ID возвращает `domain.ErrValidation`; с отменённым контекстом возвращает `ctx.Err()` без вызова `fn`; для незарегистрированной пары (`companyID`, `accountID`), включая чужую компанию, возвращает ошибку с `errors.Is(err, usecase.ErrTelegramSessionInvalid)`; ошибку `fn` возвращает без изменений.
  11. Вызов методов reader после возврата `fn` возвращает ошибку.
  12. С настоящим `usecase.NewSyncUsecase` и in-memory стабом `SyncRepository`: первая синхронизация импортирует все сообщения, повторная импортирует 0, после `AppendMessages` следующая импортирует ровно добавленные.
  13. `gofmt -l internal/sim` пуст, `go vet ./...`, `go test -race ./internal/sim/...` и `go build ./...` проходят; `git diff` не содержит изменений вне `internal/sim/client.go` и `internal/sim/client_test.go`.

## 3. Технические требования

- **Идентификаторы и источники:** `companyID` и `accountID` приходят от `SyncUsecase` (из `ListSyncAccounts` или из handler с проверкой owner); раннер получает их при создании компании и аккаунтов в БД и передаёт в `SetAccount`. `TelegramUserID` и `TelegramMessageID` задаёт генератор сценариев. Внутренние `Message.ID` и `Message.ChatID` клиент всегда отдаёт нулевыми: их назначает storage в `ImportDialog`.
- **Company scope:** ключ хранилища клиента — пара (`companyID`, `accountID`); `WithAccount` ищет данные только по этой паре. Изоляцию в БД обеспечивает существующий `TelegramSyncStorage` (`lockSyncAccount` по `company_id` и `id`), клиент её не дублирует.
- **Затрагиваемые слои:** новый пакет `internal/sim` (только `client.go` и `client_test.go`). Прод-слои не меняются. `cmd/` и `internal/config/` не требуются.
- **Zone Impact Map:**
  - **In-Scope Zones (execution order):** одноразовое расширение для `internal/sim/`, который не входит ни в одну из пяти зон. Coder загружает `zone-integrations` (фейк — адаптер интеграции Telegram); owned files строго `internal/sim/client.go` и `internal/sim/client_test.go`. Расширение подтверждено человеком (const, 2026-12-09) и действует только для этих двух файлов.
  - **Out of Scope (Do Not Touch):** `zone-domain-migrations`, `zone-storage-postgres`, `zone-usecase`, `zone-handler-api`, а также `internal/telegram/` и `internal/ai/` внутри `zone-integrations`; `cmd/`, `internal/config/`, остальные файлы `internal/sim/` (раннер, персоны, LLM другие треки); `go.mod`, `go.sum`, `Dockerfile`, Docker-окружение заблокированы.
- **Зависимости и интерфейсы:** `internal/sim` → `internal/usecase` (`TelegramSyncClient`, `TelegramAccountReader`, `TelegramDialog`, `ErrTelegramSessionInvalid`) и `internal/domain` (`Message`, `MessageDirection`, `MediaType`, sentinel errors); только стандартная библиотека, без новых модулей. Контракты `internal/usecase/interfaces.go` не меняются. Поведение повторяет `internal/telegram/sync_client.go` и `internal/telegram/sync_reader.go` в части ошибок валидации `afterID` и диалога вне `ListDialogs`.
- **Ошибки:**
  - `domain.ErrValidation`: некорректные аргументы `WithAccount`, `afterID` вне диапазона, диалог не из `ListDialogs`, некорректные данные в `SetAccount`/`AppendMessages`.
  - `domain.ErrNotFound`: `AppendMessages` в неизвестный аккаунт или диалог.
  - `usecase.ErrTelegramSessionInvalid`: `WithAccount` для незарегистрированной пары; `SyncUsecase` прерывает синхронизацию аккаунта.
  - `context.Canceled`/`DeadlineExceeded`: отменённый контекст на входе в любой метод.
  - Ошибки оборачиваются через `fmt.Errorf("%w: ...")`, не проглатываются.
  - `domain.ErrForbidden` и `domain.ErrConflict` клиент не порождает.
- **Транзакционность:** не применима: данные в памяти. Клиент потокобезопасен (`sync.RWMutex`); `SetAccount` и `AppendMessages` применяются атомарно (сначала валидация копии, затем подмена). Reader работает со снимком данных аккаунта на момент входа в `WithAccount`. Сериализацию синхронизации одного аккаунта обеспечивает `SyncUsecase` (`AccountLocks`), клиент её не дублирует.
- **Идемпотентность:** повторный `SyncAccount` без новых данных импортирует 0 сообщений: `DialogCheckpoint` равен последнему ID, клиент отдаёт только ID > `afterID`. После `AppendMessages` следующая синхронизация импортирует ровно добавленные сообщения. Повторный `SetAccount` полностью заменяет набор диалогов аккаунта.
- **Фоновые задачи:** не требуются; клиент не запускает горутин.
- **Таймауты и внешние отказы:** сети нет, собственные таймауты не нужны; клиент проверяет `ctx.Err()` на входе в `WithAccount`, `ListDialogs` и `ListHistory` и соблюдает дедлайн вызывающего. Клиент ничего не логирует. Имитация сбоев — non-goal.
- **Межтрековые договорённости** (обязательны для всех треков, пишущих в пакет `internal/sim`):
  - Тип `sim.Dialog` принадлежит треку клиента и объявляется только в `internal/sim/client.go`. Персоны и раннер используют его и не объявляют собственных аналогов для передачи данных клиенту.
  - Сценарии персон в `[]sim.Dialog` преобразует раннер (`internal/sim/runner.go`). Клиент не импортирует и не вызывает код персон.
  - Генератор сценариев и раннер выдают данные, удовлетворяющие правилам валидации из критерия 8: строго возрастающие внутри диалога `TelegramMessageID` (в `1..math.MaxInt32`) и `SentAt`, `Direction` только `in`/`out`, уникальный положительный `TelegramUserID` в аккаунте.
  - Раннер вызывает `SetAccount` для каждого аккаунта до `SyncAccount`; иначе синхронизация аккаунта завершится `usecase.ErrTelegramSessionInvalid`.
  - Тесты клиента, включая проверку `afterID` из `docs/test_sandbox.md` (п. 5), находятся только в `internal/sim/client_test.go` и не дублируются в `internal/sim/runner_test.go`.
  - Зарезервированные идентификаторы пакета `sim`, которые объявляются только в `client.go`: `Client`, `NewClient`, `Dialog`, `accountReader`. Другие файлы пакета не объявляют эти имена; новые вспомогательные идентификаторы `client.go` начинает с префикса `client`/`reader`, чтобы избежать коллизий.
- **Открытые вопросы:**
  - Доведение межтрековых договорённостей до авторов треков персон, раннера и тестов.
- **Ожидаемые проверки:** table-driven unit-тесты в `internal/sim/client_test.go` по критериям 1–11; тест с реальным `usecase.NewSyncUsecase` и in-memory стабом `SyncRepository` по критерию 12 (контекст без claims). Команды PASS: `gofmt -l internal/sim` (пусто), `go vet ./...`, `go test -race ./internal/sim/...`, `go build ./...`. PostgreSQL и сетевые ключи не нужны.

## 4. Контракты

HTTP-контракт не меняется. Вводится внутренний Go-контракт пакета `sim` (имена неэкспортируемых типов на усмотрение Coder):

```go
package sim

// Dialog — заранее сгенерированный диалог аккаунта.
type Dialog struct {
	Meta     usecase.TelegramDialog
	Messages []domain.Message
}

func NewClient() *Client

// SetAccount заменяет весь набор диалогов аккаунта.
func (c *Client) SetAccount(companyID, accountID int64, dialogs []Dialog) error

// AppendMessages дописывает новые сообщения в существующий диалог.
func (c *Client) AppendMessages(companyID, accountID, telegramUserID int64, messages []domain.Message) error

// WithAccount реализует usecase.TelegramSyncClient.
func (c *Client) WithAccount(ctx context.Context, companyID, accountID int64,
	fn func(context.Context, usecase.TelegramAccountReader) error) error

var _ usecase.TelegramSyncClient = (*Client)(nil)
var _ usecase.TelegramAccountReader = (*accountReader)(nil)
```

- **Вход `SetAccount`:** `companyID > 0`, `accountID > 0`; для каждого диалога `Meta.TelegramUserID > 0` и уникален в аккаунте, `Meta.UnreadCount >= 0`, `Meta.Name`/`Meta.Username` произвольные; сообщения с `TelegramMessageID` в `1..math.MaxInt32`, строго возрастающими ID и `SentAt` (ненулевым) внутри диалога, `Direction` `in` или `out`, `Text` произвольный, `MediaType` опционален. Пустой срез диалогов допустим. Нарушение → `domain.ErrValidation`, данные аккаунта не меняются.
- **Вход `AppendMessages`:** те же правила для сообщений; первый ID больше последнего существующего ID диалога. Неизвестный аккаунт или диалог → `domain.ErrNotFound`. Если `Meta.LastMessageAt` был вычислен клиентом, он пересчитывается по новому последнему сообщению.
- **`ListDialogs(ctx)`:** копии `TelegramDialog`; `LastMessageAt` равен заданному или `SentAt` последнего сообщения; порядок по `LastMessageAt` убыванию, затем `TelegramUserID` возрастанию; пустой аккаунт → `[]` (не nil).
- **`ListHistory(ctx, dialog, afterID)`:** глубокие копии сообщений с `TelegramMessageID > afterID` по возрастанию ID, `ID = 0`, `ChatID = 0`; без лимита пачки и без отсечки по дате; нет новых → `[]` (не nil). Ошибки: `afterID` вне `0..math.MaxInt32` или диалог не из `ListDialogs` этого reader → `domain.ErrValidation`; reader после возврата `fn` → ошибка; отменённый контекст → `ctx.Err()`.
- **`WithAccount`:** ошибки описаны в критерии приёмки 10; ошибка `fn` возвращается без изменений.
- **Идемпотентность:** чтение не меняет состояние клиента; повторные `ListDialogs`/`ListHistory` дают одинаковый результат в пределах снимка.
- **Совместимость:** новый пакет, существующие клиенты и контракты не затрагиваются. Раннер подключает клиент как `usecase.NewSyncUsecase(postgres.NewTelegramSyncStorage(db), simClient, usecase.SyncOptions{...})`.

## 5. Схема БД

- **Используемые существующие таблицы:** клиент к БД не обращается. Когда раннер использует его вместе с реальным `TelegramSyncStorage.ImportDialog`, косвенно заполняются и обновляются `contacts` (`company_id`, `telegram_user_id`, `name`, `username`), `chats` (`account_id`, `contact_id`, `unread_count`, `last_message_at`, `awaiting_reply_since`), `messages` (`chat_id`, `telegram_message_id`, `direction`, `text`, `media_type`, `sent_at`), `account_daily_stats` (дневные метрики аккаунта), `accounts` (`last_activity_at`, блокировка и проверка `status` и `company_id`), а также чтение часового пояса компании из `companies`.
- **Новые таблицы и миграции:** новая миграция не требуется (последняя существующая — `000012_alerts_archive_index`).
- **Столбцы:** не меняются.
- **Ключи:** не меняются; уникальность `(company_id, telegram_user_id)` для контактов и `(account_id, contact_id)` для чатов используется существующим `ON CONFLICT DO NOTHING`.
- **Ограничения:** не меняются; валидация клиента согласована с `messages`: `CHECK (direction IN ('in', 'out'))` и `UNIQUE (chat_id, telegram_message_id)` (миграция `000002_create_messages`). Диапазон ID `1..math.MaxInt32` повторяет ограничение настоящего MTProto-клиента, а не схемы (`telegram_message_id BIGINT`).
- **Индексы:** не меняются.
- **Company scope и связи:** обеспечиваются существующей схемой и `TelegramSyncStorage`; клиент передаёт только `companyID`/`accountID`, полученные от `SyncUsecase`.
- **Up/down-стратегия:** не применима.
- **Существующие данные:** не затрагиваются. Раннер должен работать на отдельной компании песочницы и не на production/личной БД.
