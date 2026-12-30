# Руководство разработчика: добавление сущностей

Этот документ описывает, как устроена архитектура проекта, как добавить сущность и проверить её. [Первоначальные задания команды](docs/archive/initial-tasks.md) сохранены в архиве.

---

## 1. Архитектура проекта

В проекте используется трёхслойная чистая архитектура (Clean Architecture):

```text
HTTP Handler  ──►  Usecase (Бизнес-логика)  ──►  Storage (PostgreSQL)
(Gin роуты)        (Валидация, правила)          (SQL-запросы sqlx)
       ▲                    ▲                             ▲
       └────────────────────┴─────────────────────────────┘
                                  │
                                domain
                    (структуры и ошибки без зависимостей)
```

1. **`internal/domain/`**: Чистые структуры Go (`Account`, `Employee`, `Chat` и т.д.) и ошибки (`internal/domain/errors.go`). Слой ни от кого не зависит.
2. **`internal/usecase/interfaces.go`**: Контракты интерфейсов репозиториев (хранилищ).
3. **`internal/storage/postgres/`**: Реализация интерфейсов хранилищ через библиотеку `sqlx` и чистый SQL.
4. **`internal/usecase/`**: Бизнес-правила (проверка входных данных, привязка к компании).
5. **`internal/handler/`**: Разбор HTTP-запросов (Gin), вызов usecase и возврат JSON.
6. **`cmd/app/main.go`**: Единая точка сборки: читает конфиг, подключает БД, связывает `storage -> usecase -> handler` и стартует сервер.

> **Эталоны в коде**: в качестве шпаргалки используйте уже готовые сущности:
> * [`Account`](internal/storage/postgres/account.go) — сложная сущность с внешними связями и историей.
> * [`Employee`](internal/storage/postgres/employee.go) — классический справочник/CRUD.

---

## 2. Пошаговый чек-лист: как реализовать свою сущность (6 шагов)

Когда вы берёте сущность (например, `Contact` или `Message`), выполните следующие шаги:

### Шаг 1. Ветка в Git
```bash
git fetch origin main
git switch --no-track -c feature/contact-example origin/main
```

### Шаг 2. Миграция базы данных (DDL)
В папке `migrations/` создайте следующий порядковый номер миграции:
* `migrations/00000X_create_<имя>.up.sql` (создание таблицы и индексов)
* `migrations/00000X_create_<имя>.down.sql` (удаление таблицы)

Пример:
```sql
CREATE TABLE IF NOT EXISTS contacts (
    id BIGSERIAL PRIMARY KEY,
    company_id BIGINT NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    telegram_user_id BIGINT NOT NULL,
    name VARCHAR(255) NOT NULL,
    username VARCHAR(255) NOT NULL DEFAULT '',
    UNIQUE (company_id, telegram_user_id)
);
CREATE INDEX IF NOT EXISTS idx_contacts_company_id ON contacts(company_id);
```

### Шаг 3. Добавление `db` тегов в Domain
Откройте файл в `internal/domain/<имя>.go` и добавьте struct-теги `db:"..."`, совпадающие с колонками в таблице:
```go
type Contact struct {
    ID             int64  `json:"id" db:"id"`
    CompanyID      int64  `json:"company_id" db:"company_id"`
    TelegramUserID int64  `json:"telegram_user_id" db:"telegram_user_id"`
    Name           string `json:"name" db:"name"`
    Username       string `json:"username" db:"username"`
}
```

### Шаг 4. Интерфейс в Usecase
В файле `internal/usecase/interfaces.go` добавьте контракт:
```go
type ContactRepository interface {
    Create(ctx context.Context, c domain.Contact) (int64, error)
    GetByID(ctx context.Context, id int64) (*domain.Contact, error)
    GetByTelegramID(ctx context.Context, companyID, tgUserID int64) (*domain.Contact, error)
    ListByCompany(ctx context.Context, companyID int64) ([]domain.Contact, error)
}
```

### Шаг 5. Реализация Storage и Usecase
1. Создайте `internal/storage/postgres/<имя>.go`: реализуйте методы интерфейса, используя `s.db.QueryRowContext`, `s.db.GetContext` или `s.db.SelectContext` (как в [employee.go](internal/storage/postgres/employee.go)).
2. Создайте `internal/usecase/<имя>.go`: реализуйте структуру `*<Name>Usecase`, добавьте валидацию (например, имя не должно быть пустым, ID > 0).

### Шаг 6. Роуты в Handler и подключение в Main
1. Добавьте методы обработки HTTP-запросов в `internal/handler/`.
2. В конструктор `handler.New(...)` передайте новый usecase.
3. В `cmd/app/main.go` проинициализируйте репозиторий и usecase и передайте в handler.
4. Сверьте маршруты с [OpenAPI](api/openapi.yaml). Проверьте доступ к данным другой компании и ограничения роли. Для интеграционных тестов подготовьте [одноразовые сервисы](README.md#проверки-ci).
   ```bash
   go fmt ./...
   go vet ./...
   go test -race -count=1 ./...
   go build ./...
   ```

---

## 3. Локальный запуск БД для разработки

База данных запускается одной командой:
```bash
docker compose up -d postgres
```
Контейнер создаёт базу. Неприменённые миграции запускает API при старте. Используйте изолированную БД и [параметры локального запуска](README.md#как-запустить).
