# Первоначальное распределение задач

Ниже рекомендуемое разбиение оставшихся сущностей на независимые задачи:

### Задача 1. Клиенты и Диалоги (`Contact` + `Chat`)
* **Файлы домена**: `internal/domain/contact.go`, `internal/domain/chat.go`
* **Что сделать**:
  * Миграция создания таблиц `contacts` и `chats`.
  * Репозитории `ContactStorage` и `ChatStorage`:
    - Поиск/создание контакта по Telegram User ID;
    - Список диалогов компании с фильтрами по статусу и ответственному;
    - Ручная смена статуса диалога (`status_source = manual`).
  * Роуты: `GET /chats`, `GET /chats/:id`, `POST /chats/:id/status`.

### Задача 2. Сообщения переписки (`Message`)
* **Файлы домена**: `internal/domain/message.go`
* **Что сделать**:
  * Миграция создания таблицы `messages` с составным уникальным индексом `(chat_id, telegram_message_id)`.
  * Репозиторий `MessageStorage`:
    - Вставка сообщения с защитой от дубликатов (`ON CONFLICT (chat_id, telegram_message_id) DO NOTHING`);
    - Получение истории сообщений диалога с пагинацией (LIMIT / OFFSET) и сортировкой по `sent_at ASC`.
  * Роуты: `GET /chats/:id/messages`.

### Задача 3. Сигналы и Уведомления (`Alert`)
* **Файлы домена**: `internal/domain/alert.go`
* **Что сделать**:
  * Миграция создания таблицы `alerts` (типы: `no_reply`, `complaint`, `refusal`, `negative`, `urgent`).
  * Репозиторий `AlertStorage`:
    - Создание алерта;
    - Список активных алертов компании (`resolved_at IS NULL`);
    - Закрытие алерта (простановка `resolved_at = NOW()`).
  * Роуты: `GET /alerts`, `POST /alerts/:id/resolve`.

### Задача 4. Дневная аналитика (`AccountDailyStats`)
* **Файлы домена**: `internal/domain/account_daily_stats.go`
* **Что сделать**:
  * Миграция таблицы `account_daily_stats` (составной первичный ключ `account_id + day`).
  * Репозиторий `AccountDailyStatsStorage`:
    - Инкремент счётчиков (`messages_in`, `messages_out`, `new_contacts`);
    - Выборка метрик за диапазон дат для построения дашборда.
  * Роуты: `GET /analytics/dashboard`, `GET /analytics/accounts`.

### Задача 5. AI-Саммари диалога (`ChatSummary`)
* **Файлы домена**: `internal/domain/chat_summary.go`
* **Что сделать**:
  * Миграция таблицы `chat_summaries` (связь 1:1 к `chat_id`).
  * Репозиторий `ChatSummaryStorage`:
    - Сохранение/перезапись саммари (`UPSERT`);
    - Чтение текущего саммари для карточки чата.
  * Включение объекта саммари в ответ `GET /chats/:id`.
