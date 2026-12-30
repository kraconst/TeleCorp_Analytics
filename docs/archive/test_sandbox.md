# Исходное задание для внутренней песочницы

> Исторический документ. Ветка `sandbox` ведётся отдельно от выпуска приложения.

Изучи cmd/app/main.go, internal/config/config.go, internal/usecase/interfaces.go, internal/usecase/sync.go, internal/usecase/chat_summary.go, internal/usecase/alert.go и internal/storage/postgres/telegram_sync.go.

Реализуй изолированную CLI-песочницу для тестирования метрик, алертов, RBAC и AI-саммари без живых Telegram-аккаунтов в новых пакетах cmd/sim и internal/sim. НЕ изменяй существующий прод-код (internal/domain, internal/usecase, internal/storage, internal/handler, internal/telegram, internal/ai) и НЕ добавляй внешние зависимости в go.mod.

Требования:
1. CLI cmd/sim/main.go:
   - Загружает конфиг через config.Load(), подключается к PostgreSQL через postgres.New и запускает postgres.RunMigrations.
   - Флаги:
     * --mode=script|llm (по умолчанию script)
     * --days=5 (на сколько дней назад растягивать симулированную историю)
     * --skip-ai (пропустить генерацию AI-саммари, даже если AI_API_KEY задан)
     * --company-name="Demo Sandbox Corp"
     * --reset-email-suffix="" (опционально, чтобы можно было создавать несколько независимых песочниц в одной БД; по умолчанию использовать короткий timestamp-суффикс)
     * --llm-model="" (опционально: отдельная модель для LLM-менеджеров, по умолчанию брать cfg.AI.Model)
   - Выводит в stdout понятную сводку: company_id, логины/пароли owner и manager (для входа в веб-интерфейс), итоги GetDashboard, GetAccountRatings, список созданных алертов по типам и саммари по чатам.

2. Персоны и сценарии (internal/sim/personas.go):
   - Опиши 5 профилей менеджеров: fast_pro (2–5 мин, вежливый), slow_burner (90–240 мин, тянет время), ghoster (оставляет последние входящие без ответа > 3 часов), rude_conflict (грубит, клиент жалуется), urgent_refusal (срочный возврат/отказ).
   - У каждой персоны: имя, должность, телефон, username, system-промпт для режима llm, диапазон задержек ответа и 2–3 клиентских сценария (с готовыми репликами для режима script и клиентскими заготовками для режима llm).
   - Таймштампы sent_at должны быть строго возрастающими внутри диалога, с уникальными монотонно растущими TelegramMessageID, распределёнными по последним --days дням (в UTC), а у ghoster последнее сообщение в одном из чатов должно быть входящим с давностью > company.NoReplyThreshold.

3. LLM-генератор реплик менеджера (internal/sim/llm.go):
   - На стандартной библиотеке net/http (OpenAI-совместимый POST {AI_API_BASE_URL}/chat/completions, используя AI_API_BASE_URL и AI_API_KEY из конфига).
   - При генерации ответа менеджера передавать system-промпт персоны и всю предыдущую историю текущего диалога (до 20 последних сообщений с ролями user для клиента и assistant для менеджера), чтобы сохранялась память внутри чата.
   - Таймаут на запрос, без логирования API-ключа; если --mode=llm запущен без AI_API_KEY/модели — возвращать понятную ошибку.

4. Фейковый MTProto-клиент и раннер (internal/sim/client.go, internal/sim/runner.go):
   - Реализуй usecase.TelegramSyncClient и usecase.TelegramAccountReader (WithAccount, ListDialogs, ListHistory), отдающие сгенерированные диалоги и сообщения (с учётом afterID).
   - Создай компанию (через AuthUsecase.Register, если настроен JWT_SECRET, либо через CompanyUsecase + EmployeeUsecase + UserUsecase), 5 сотрудников, 5 аккаунтов (переведённых в domain.StatusActive) и manager-учётки для проверки RBAC.
   - Прогони синхронизацию всех 5 аккаунтов через реальный usecase.NewSyncUsecase(postgres.NewTelegramSyncStorage(db), simClient, ...), чтобы отработал реальный ImportDialog, пересчёт account_daily_stats и awaiting_reply_since.
   - Запусти alertUsecase.CheckNoReplyAlerts(ctx).
   - Если AI включён и не задан --skip-ai, вызови summaryUsecase.Generate(ctx, companyID, chatID, true) для каждого созданного чата (с ограничением/последовательно, чтобы не упереться в rate limit провайдера), чтобы реально проверились AI-саммари, автостатус и AI-алерты.

5. Тесты и проверки:
   - Добавь unit-тесты в internal/sim/runner_test.go (проверка монотонности sent_at и TelegramMessageID, корректность сборки истории сообщений для LLM-памяти через httptest.Server, работа simTelegramClient с afterID).
   - Добавь цель `sim` в Makefile (запуск `go run ./cmd/sim`).
   - Прогони gofmt -w ., go vet ./..., go test -race ./... и go build ./....
