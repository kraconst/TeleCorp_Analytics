package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/ai"
	"github.com/kraconst/GO_server/internal/config"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/mcp"
	"github.com/kraconst/GO_server/internal/search/opensearch"
	"github.com/kraconst/GO_server/internal/storage/postgres"
	"github.com/kraconst/GO_server/internal/telegram"
	"github.com/kraconst/GO_server/internal/usecase"
	"github.com/kraconst/GO_server/internal/usecase/readtools"
)

const (
	// workerStopTimeout — сколько ждать фоновые воркеры после отмены их контекста:
	// отмена сразу прерывает AI-запрос, поэтому фиксированных 5s достаточно.
	workerStopTimeout = 5 * time.Second
	// requestReserve — запас сверх самого долгого синхронного AI-запроса (RFC 02, Q4; RFC 10).
	requestReserve = 5 * time.Second
	// healthCheckTimeout — предел проверки подключения к БД в GET /health (RFC 06).
	healthCheckTimeout = 2 * time.Second
	// searchClientTimeout — http.Client.Timeout адаптеров OpenSearch и эмбеддингов (RFC 09).
	searchClientTimeout = 30 * time.Second
	// searchStartupTimeout — предел создания индекса при старте: при ошибке поиск
	// деградирует, а воркер индексации повторяет попытку.
	searchStartupTimeout = 10 * time.Second
	// searchIndexerInterval — период опроса outbox воркером индексации (RFC 09).
	searchIndexerInterval      = 5 * time.Second
	metricNotificationInterval = 15 * time.Minute
)

type metricNotificationChecker interface {
	CheckMetricNotifications(context.Context) (int, error)
}

func runMetricNotificationWorker(ctx context.Context, checker metricNotificationChecker, interval time.Duration) {
	if checker == nil || interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// Scan immediately and synchronously, so even a slow scan cannot overlap the next.
	for ctx.Err() == nil {
		checkCtx, cancel := context.WithTimeout(ctx, interval)
		created, err := checker.CheckMetricNotifications(checkCtx)
		cancel()
		if err != nil && ctx.Err() == nil {
			// Storage errors may include user data. Log only the outcome and count.
			slog.Warn("Metric notification scan incomplete", "created", created, "timeout", errors.Is(err, context.DeadlineExceeded))
		} else if created > 0 {
			slog.Info("Metric notifications created", "created", created)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type noReplyAlertChecker interface {
	CheckNoReplyAlerts(ctx context.Context) (int, error)
}

func runNoReplyAlertWorker(ctx context.Context, checker noReplyAlertChecker, interval time.Duration) {
	if checker == nil {
		return
	}
	if interval <= 0 {
		interval = config.DefaultAlertCheckInterval
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			created, err := checker.CheckNoReplyAlerts(checkCtx)
			cancel()
			if err != nil && !errors.Is(err, context.Canceled) {
				slog.Warn("No-reply alert check error", "error", err)
			} else if created > 0 {
				log.Printf("Created %d no-reply alert(s)", created)
			}
		}
	}
}

func main() {
	// JSON в stdout: новые записи пишутся через slog, а оставшиеся log.* идут через тот же обработчик.
	slog.SetDefault(newJSONLogger(os.Stdout))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		// slog, а не log: через мост log → slog ошибка получила бы уровень INFO.
		slog.Error("Server failed", "error", err)
		os.Exit(1)
	}
}

// newJSONLogger — логгер сервиса: по одной JSON-строке на запись.
func newJSONLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, nil))
}

func run(ctx context.Context, args []string) error {
	// Ошибка конфигурации возвращается, а не завершает процесс внутри config:
	// main запишет её с уровнем ERROR (log.Fatalf вышел бы через мост log → slog как INFO).
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	var enrollment telegramImportArgs
	if len(args) > 0 {
		enrollment, err = parseTelegramImportArgs(args)
		if err != nil {
			return err
		}
		if !cfg.Telegram.Configured() {
			return usecase.ErrTelegramUnavailable
		}
	}

	db, err := postgres.New(cfg.DB.DSN())
	if err != nil {
		return fmt.Errorf("PostgreSQL connection failed: %w (run 'docker compose up -d' to start database)", err)
	}
	defer db.Close()
	log.Println("Connected to PostgreSQL successfully")

	// Run pending migrations automatically with advisory lock before CLI import or HTTP server startup.
	migCtx, migCancel := context.WithTimeout(ctx, 2*time.Minute)
	err = postgres.RunMigrations(migCtx, db, "migrations")
	migCancel()
	if err != nil {
		return fmt.Errorf("database migrations failed: %w", err)
	}
	log.Println("Database migrations applied successfully")

	accountRepo := postgres.NewAccountStorage(db)
	if len(args) > 0 {
		return runTelegramImport(ctx, cfg.Telegram, accountRepo, enrollment)
	}

	recognizer, err := newRecognizer(cfg.NER)
	if err != nil {
		return fmt.Errorf("NER configuration failed: %w", err)
	}
	summarizer, err := newSummarizer(cfg.AI, recognizer)
	if err != nil {
		return fmt.Errorf("AI client configuration failed: %w", err)
	}
	searchIndex, searchEmbedder, err := newSearchBackends(cfg.Search, cfg.Embedding, recognizer)
	if err != nil {
		return fmt.Errorf("search configuration failed: %w", err)
	}

	employeeRepo := postgres.NewEmployeeStorage(db)
	messageRepo := postgres.NewMessageStorage(db)
	contactRepo := postgres.NewContactStorage(db)
	chatRepo := postgres.NewChatStorage(db)
	summaryRepo := postgres.NewChatSummaryStorage(db)
	accountDailyStatsRepo := postgres.NewAccountDailyStatsStorage(db)
	alertRepo := postgres.NewAlertStorage(db)
	companyRepo := postgres.NewCompanyStorage(db)
	userRepo := postgres.NewUserStorage(db)

	accountUsecase := usecase.NewAccountUsecase(accountRepo, employeeRepo)
	accountUsecase.SetStatsRepository(accountDailyStatsRepo)
	employeeUsecase := usecase.NewEmployeeUsecase(employeeRepo)
	messageUsecase := usecase.NewMessageUsecase(messageRepo, chatRepo, accountRepo)
	messageUsecase.SetAccessLogRepository(postgres.NewAccessLogStorage(db))
	contactUsecase := usecase.NewContactUsecase(contactRepo)
	chatUsecase := usecase.NewChatUsecase(chatRepo, contactRepo, summaryRepo, accountRepo)
	accountDailyStatsUsecase := usecase.NewAccountDailyStatsUsecase(accountDailyStatsRepo, accountRepo)
	alertUsecase := usecase.NewAlertUsecase(alertRepo, chatRepo, accountRepo)
	companyUsecase := usecase.NewCompanyUsecase(companyRepo)
	summaryUsecase := usecase.NewChatSummaryUsecaseWithAI(
		summaryRepo, chatRepo, accountRepo, messageRepo, summarizer,
		usecase.AIAnalysisHandler(alertUsecase.ApplyAIAnalysis), cfg.AI.MaxMessages,
	)
	userUsecase := usecase.NewUserUsecase(userRepo, employeeRepo)
	// Поиск собирается всегда: без OpenSearch режим auto отвечает через PostgreSQL (RFC 09, критерий 4).
	searchUsecase := usecase.NewSearchUsecase(postgres.NewSearchStorage(db), accountRepo, searchIndex, searchEmbedder)
	searchUsecase.SetAccessLogRepository(postgres.NewAccessLogStorage(db))
	var authUsecase *usecase.AuthUsecase
	if cfg.Auth.JWTSecret != "" {
		authTokens, err := usecase.NewJWT(cfg.Auth.JWTSecret, cfg.Auth.JWTTTL)
		if err != nil {
			return err
		}
		authUsecase = usecase.NewAuthUsecase(userRepo, companyRepo, authTokens)
	}

	h := handler.New(
		accountUsecase,
		employeeUsecase,
		messageUsecase,
		contactUsecase,
		chatUsecase,
		accountDailyStatsUsecase,
		alertUsecase,
		companyUsecase,
		summaryUsecase,
		userUsecase,
	)
	h.SetAuth(authUsecase, cfg.Auth.Required, cfg.Auth.CORSAllowedOrigins)
	if authUsecase != nil {
		h.SetEmailVerification(usecase.NewEmailVerificationUsecase(authUsecase, userRepo, newSMTPEmailSender(cfg.Email)))
	}
	h.SetHealthChecker(healthChecker(db, healthCheckTimeout))
	h.SetSearch(searchUsecase)
	// Одни и те же инструменты и пределы у ассистента и MCP (RFC 10).
	tools := readtools.Dependencies{
		Chats:           chatUsecase,
		Messages:        messageUsecase,
		Search:          searchUsecase,
		Alerts:          alertUsecase,
		Dashboard:       accountDailyStatsUsecase,
		MaxContentChars: cfg.AI.MaxChars,
	}
	assistant, err := newAssistant(cfg.AI, cfg.Assistant, tools, contactRepo, recognizer)
	if err != nil {
		return fmt.Errorf("assistant configuration failed: %w", err)
	}
	h.SetAssistant(assistant)
	// requestBudget — WriteTimeout и время graceful shutdown: синхронные generate и
	// запрос к ассистенту успевают завершиться.
	summaryBudget := cfg.AI.Timeout
	if cfg.NER.Enabled {
		summaryBudget += cfg.NER.Timeout
	}
	requestBudget := httpRequestBudget(summaryBudget, cfg.Assistant.Timeout)
	// /tokens работает и при выключенном MCP: ранее выпущенные токены можно посмотреть и отозвать.
	apiTokens := usecase.NewAPITokenUsecase(postgres.NewAPITokenStorage(db), usecase.APITokenOptions{MaxTTL: cfg.MCP.TokenMaxTTL})
	h.SetAPITokens(apiTokens)
	mountMCP(h, cfg.MCP, tools, apiTokens, requestBudget)
	// appCtx отделён от сигнального ctx, чтобы srv.Shutdown успел завершить in-flight HTTP-запросы
	// в пределах requestBudget, и только потом cancelApp() останавливал фоновые воркеры.
	appCtx, cancelApp := context.WithCancel(context.Background())
	defer cancelApp()
	var workers sync.WaitGroup
	// Одни AccountLocks на sync и connect: активация и отключение не гонятся с синхронизацией (RFC 05, D17).
	locks := usecase.NewAccountLocks()
	// connector остаётся nil-интерфейсом без Telegram: connect → 503, disconnect работает.
	var connector usecase.TelegramConnector
	if cfg.Telegram.Configured() {
		manager, err := telegram.NewConnectManager(appCtx, cfg.Telegram, accountRepo, accountRepo, locks)
		if err != nil {
			slog.Warn("Telegram connect disabled", "error", err)
		} else {
			connector = manager
			workers.Go(func() {
				<-appCtx.Done()
				manager.Close()
			})
		}
	}
	h.SetAccountConnect(usecase.NewAccountConnectUsecase(accountRepo, connector, locks))
	client, err := telegram.NewSyncClient(cfg.Telegram, accountRepo)
	// Настраиваем очереди до запуска воркеров, даже если Telegram недоступен.
	syncStorage := postgres.NewTelegramSyncStorage(db)
	jobTimeout := summaryBudget + requestReserve
	if cfg.NER.Enabled {
		// После распознавания и генерации возможна вторая фаза NER — склонение.
		jobTimeout += cfg.NER.Timeout
	}
	configureSummaryQueue(summaryUsecase, summaryRepo, syncStorage, summarizer, jobTimeout)
	if searchIndex != nil {
		// До запуска sync-воркеров: каждое новое сообщение попадает в outbox индексации
		// в той же транзакции, что и вставка (RFC 09, «Транзакционность»).
		syncStorage.EnableSearchOutbox()
	}
	syncer := usecase.NewSyncUsecase(syncStorage, client, usecase.SyncOptions{Locks: locks})
	h.SetAccountSync(syncer)
	if err != nil {
		slog.Warn("Telegram sync disabled", "error", err)
	} else {
		workers.Go(func() {
			syncer.RunFirstImports(appCtx, func(account usecase.SyncAccountRef, result usecase.SyncResult, err error) {
				reportTelegramSync(h.Metrics(), account, result, err)
			})
		})
		if cfg.Telegram.SyncEnabled {
			workers.Go(func() {
				syncer.RunWorker(appCtx, cfg.Telegram.SyncInterval, func(account usecase.SyncAccountRef, result usecase.SyncResult, err error) {
					reportTelegramSync(h.Metrics(), account, result, err)
				})
			})
		} else {
			log.Print("Telegram scheduled sync disabled; manual sync is available")
		}
	}

	// В release-режиме gin не печатает таблицу маршрутов текстом, и stdout остаётся чистым JSON.
	gin.SetMode(gin.ReleaseMode)
	srv := &http.Server{
		Addr:         cfg.Addr,
		Handler:      h.InitRoutes(),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: requestBudget,
		IdleTimeout:  60 * time.Second,
		BaseContext:  func(net.Listener) context.Context { return appCtx },
	}

	// Без AI Run завершается, оставляя сохранённые задания до следующего запуска с AI.
	workers.Go(func() { summaryUsecase.Run(appCtx) })
	workers.Go(func() {
		runMetricNotificationWorker(appCtx, accountDailyStatsUsecase, metricNotificationInterval)
	})
	workers.Go(func() {
		log.Printf("No-reply alert worker started (interval=%s)", cfg.Alerts.CheckInterval)
		runNoReplyAlertWorker(appCtx, alertUsecase, cfg.Alerts.CheckInterval)
		log.Println("No-reply alert worker stopped")
	})
	// Воркер индексации запускается, только когда задан OPENSEARCH_URL (RFC 09, «Фоновые задачи»).
	if searchIndex != nil {
		ensureSearchIndex(ctx, searchUsecase, searchStartupTimeout)
		workers.Go(func() { searchUsecase.RunIndexer(appCtx, searchIndexerInterval) })
	}

	serveDone := make(chan error, 1)
	go func() {
		log.Printf("Server listening on %s", cfg.Addr)
		serveDone <- srv.ListenAndServe()
	}()

	var serveErr error
	select {
	case <-ctx.Done():
	case serveErr = <-serveDone:
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
	}
	log.Print("Shutting down server and background workers")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), requestBudget)
	defer cancel()

	shutdownErr := srv.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		shutdownErr = errors.Join(shutdownErr, srv.Close())
	}
	return finishShutdown(cancelApp, &workers, workerStopTimeout, serveErr, shutdownErr)
}

// Глубина очереди доступна и без AI. Импорт создаёт задания только при наличии модели.
func configureSummaryQueue(summaryUsecase *usecase.ChatSummaryUsecase, summaryRepo usecase.SummaryQueueRepository,
	syncStorage interface{ EnableSummaryQueue() }, summarizer usecase.ChatSummarizer, jobTimeout time.Duration) {
	summaryUsecase.SetSummaryQueue(summaryRepo, jobTimeout)
	if summarizer != nil {
		syncStorage.EnableSummaryQueue()
	}
}

// finishShutdown останавливает фоновые воркеры и собирает итог остановки сервера.
// Ошибка ожидания входит в итог и делает код выхода ненулевым: процесс не завершится
// «успешно» с зависшими воркерами.
func finishShutdown(cancelApp context.CancelFunc, workers *sync.WaitGroup, timeout time.Duration, serveErr, shutdownErr error) error {
	cancelApp()
	if err := waitWorkers(workers, timeout); err != nil {
		return errors.Join(serveErr, shutdownErr, err)
	}
	slog.Info("Background workers stopped")
	return errors.Join(serveErr, shutdownErr)
}

// errWorkersStuck возвращается, когда фоновые воркеры не остановились за отведённое время.
var errWorkersStuck = errors.New("background workers did not stop in time")

// waitWorkers ждёт завершения фоновых воркеров не дольше timeout.
func waitWorkers(workers *sync.WaitGroup, timeout time.Duration) error {
	done := make(chan struct{})
	go func() {
		workers.Wait()
		close(done)
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		return fmt.Errorf("%w: waited %s", errWorkersStuck, timeout)
	}
}

// reportTelegramSync учитывает запуск плановой синхронизации в метриках и пишет его результат в лог.
func reportTelegramSync(metrics *handler.Metrics, account usecase.SyncAccountRef, result usecase.SyncResult, err error) {
	metrics.ObserveSyncRun(account.CompanyID, account.AccountID, err)
	switch {
	case err != nil && account.AccountID == 0:
		slog.Warn("Telegram sync could not list accounts", "error", err)
	case err != nil:
		slog.Warn("Telegram sync failed",
			"company_id", account.CompanyID,
			"account_id", account.AccountID,
			"chats_processed", result.ChatsProcessed,
			"new_messages", result.NewMessages,
			"error", err,
		)
	}
	if result.NotificationsDropped > 0 {
		slog.Warn("Telegram sync dropped chat notifications",
			"company_id", account.CompanyID,
			"account_id", account.AccountID,
			"notifications_dropped", result.NotificationsDropped,
		)
	}
}

// pinger — минимальный контракт *sqlx.DB, нужный для проверки здоровья.
type pinger interface {
	PingContext(ctx context.Context) error
}

// healthChecker возвращает проверку БД для GET /health с ограничением по времени.
func healthChecker(p pinger, timeout time.Duration) handler.HealthChecker {
	return func(ctx context.Context) error {
		checkCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return p.PingContext(checkCtx)
	}
}

// Проверяем адрес без сети. Недоступность Slovnet блокирует отправку при обработке запроса.
func newRecognizer(cfg config.NERConfig) (ai.Recognizer, error) {
	if !cfg.Enabled {
		slog.Warn("Slovnet disabled, only rule-based pseudonymisation is active")
		return nil, nil
	}
	return ai.NewSlovnet(cfg.URL, cfg.Timeout)
}

// newSummarizer собирает AI-клиент. Без ключа или модели возвращает литеральный nil
// (AI отключён, generate → 503). Ни ключ, ни его фрагменты не логируются.
func newSummarizer(cfg config.AIConfig, recognizer ai.Recognizer) (usecase.ChatSummarizer, error) {
	if !cfg.Enabled() {
		log.Println("AI отключён: AI_API_KEY не задан")
		return nil, nil
	}
	if strings.TrimSpace(cfg.Model) == "" {
		log.Println("AI отключён: не задан AI_MODEL")
		return nil, nil
	}
	client, err := ai.NewClient(cfg.BaseURL, cfg.APIKey, cfg.Model, cfg.Timeout, cfg.MaxChars)
	if err != nil {
		return nil, err
	}
	client.SetRecognizer(recognizer)
	log.Printf("AI включён: model=%s, base=%s", cfg.Model, baseHost(cfg.BaseURL))
	return client, nil
}

// httpRequestBudget — время на самый долгий синхронный HTTP-запрос: генерацию саммари или
// ответ ассистента. Каждый из таймаутов NER, AI и ассистента ограничен 5m в config.
func httpRequestBudget(aiTimeout, assistantTimeout time.Duration) time.Duration {
	return max(aiTimeout, assistantTimeout) + requestReserve
}

// newAssistant собирает AI-ассистента (RFC 10). Без AI_API_KEY или модели возвращает nil:
// маршрут отвечает 503, сервер работает. AI_TIMEOUT ограничивает одно обращение к LLM,
// AI_MAX_CHARS — размер результата одного инструмента. Ключ не логируется.
func newAssistant(aiCfg config.AIConfig, cfg config.AssistantConfig, deps readtools.Dependencies, names usecase.AssistantContactNames, recognizer ai.Recognizer) (*usecase.AssistantUsecase, error) {
	if !aiCfg.Enabled() {
		log.Println("AI-ассистент отключён: AI_API_KEY не задан")
		return nil, nil
	}
	if strings.TrimSpace(cfg.Model) == "" {
		log.Println("AI-ассистент отключён: не заданы ASSISTANT_MODEL и AI_MODEL")
		return nil, nil
	}
	client, err := ai.NewClient(aiCfg.BaseURL, aiCfg.APIKey, cfg.Model, aiCfg.Timeout, aiCfg.MaxChars)
	if err != nil {
		return nil, err
	}
	client.SetRecognizer(recognizer)
	deps.MaxContentChars = aiCfg.MaxChars
	sessions := func() (usecase.AssistantLLMSession, error) {
		session, err := client.NewAssistantSession()
		if err != nil {
			return nil, err
		}
		return session, nil
	}
	assistant := usecase.NewAssistantUsecase(readtools.NewCatalog(deps), sessions, usecase.AssistantOptions{
		Timeout:            cfg.Timeout,
		MaxSteps:           cfg.MaxSteps,
		MaxHistoryMessages: cfg.MaxHistoryMessages,
		MaxHistoryChars:    cfg.MaxHistoryChars,
	})
	assistant.SetContactNames(names)
	log.Printf("AI-ассистент включён: model=%s, base=%s", cfg.Model, baseHost(aiCfg.BaseURL))
	return assistant, nil
}

// mountMCP подключает MCP-сервер к /mcp (RFC 10, этап B). AI-ключ для него не нужен. При
// MCP_ENABLED=false маршрут отвечает 404.
func mountMCP(h *handler.Handler, cfg config.MCPConfig, tools readtools.Dependencies, tokens handler.APITokenAuthenticator, requestBudget time.Duration) {
	if !cfg.Enabled {
		log.Println("MCP отключён: MCP_ENABLED=false")
		return
	}
	server := mcp.NewHandler(readtools.NewCatalog(tools), mcp.Options{ToolTimeout: mcpToolTimeout(requestBudget)})
	h.SetMCP(server, tokens, cfg.AllowedOrigins)
	log.Println("MCP включён: /mcp")
}

// mcpToolTimeout оставляет запас до WriteTimeout, чтобы клиент получил ответ о таймауте инструмента.
func mcpToolTimeout(requestBudget time.Duration) time.Duration {
	return min(mcp.DefaultToolTimeout, requestBudget-requestReserve)
}

// newSearchBackends собирает адаптеры поиска (RFC 09). Без OPENSEARCH_URL оба результата —
// литеральный nil: поиск идёт через PostgreSQL, эмбеддер не создаётся, даже если ключ задан.
// Эмбеддер создаётся только при включённых эмбеддингах, и только тогда модель и размерность
// передаются OpenSearch (иначе индекс "<prefix>-text" без векторов). Ошибка конфигурации
// адаптера возвращается, как у ai.NewClient. В лог попадают только host и имя индекса.
func newSearchBackends(search config.SearchConfig, emb config.EmbeddingConfig, recognizer ai.Recognizer) (usecase.MessageSearchIndex, usecase.EmbeddingClient, error) {
	if !search.Enabled() {
		log.Println("search: OpenSearch disabled, PostgreSQL fallback")
		return nil, nil, nil
	}
	indexCfg := opensearch.Config{
		URL:         search.URL,
		Username:    search.Username,
		Password:    search.Password,
		IndexPrefix: search.Index,
		Timeout:     searchClientTimeout,
	}
	var embedder usecase.EmbeddingClient
	if emb.Enabled() {
		client, err := ai.NewEmbeddingClient(emb.BaseURL, emb.APIKey, emb.Model, emb.Dimensions, searchClientTimeout)
		if err != nil {
			return nil, nil, fmt.Errorf("embedding client: %w", err)
		}
		client.SetRecognizer(recognizer)
		embedder = client
		indexCfg.EmbeddingModel = emb.Model
		indexCfg.Dimensions = emb.Dimensions
	}
	index, err := opensearch.New(indexCfg)
	if err != nil {
		return nil, nil, fmt.Errorf("OpenSearch client: %w", err)
	}
	slog.Info("search: OpenSearch enabled",
		"host", baseHost(search.URL),
		"index", index.IndexName(),
		"vectors", index.VectorsEnabled(),
	)
	if embedder != nil {
		slog.Info("search: embeddings enabled",
			"model", emb.Model,
			"dimensions", emb.Dimensions,
			"host", baseHost(emb.BaseURL),
		)
	} else {
		log.Println("search: embeddings disabled (empty EMBEDDING_API_KEY/AI_API_KEY or EMBEDDING_MODEL=none), vector search unavailable")
	}
	return index, embedder, nil
}

// searchIndexEnsurer — узкий контракт *usecase.SearchUsecase для создания индекса при старте.
type searchIndexEnsurer interface {
	EnsureIndex(ctx context.Context) error
}

// ensureSearchIndex создаёт индекс при старте не дольше timeout. Ошибка не останавливает
// сервер: поиск в auto деградирует, а воркер индексации повторяет создание индекса.
func ensureSearchIndex(ctx context.Context, s searchIndexEnsurer, timeout time.Duration) {
	ensureCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := s.EnsureIndex(ensureCtx); err != nil {
		slog.Warn("search: OpenSearch index is not ready, search degrades until the indexer retries", "error", err)
		return
	}
	slog.Info("search: OpenSearch index ready")
}

// baseHost возвращает только host base URL (без пути и учётных данных); URL уже
// проверен конструктором клиента (ai.NewClient, ai.NewEmbeddingClient, opensearch.New).
func baseHost(raw string) string {
	if raw == "" {
		raw = ai.DefaultBaseURL
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "invalid"
	}
	return u.Host
}
