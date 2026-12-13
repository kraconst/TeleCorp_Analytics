package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/kraconst/GO_server/internal/ai"
	"github.com/kraconst/GO_server/internal/config"
	"github.com/kraconst/GO_server/internal/sim"
	"github.com/kraconst/GO_server/internal/storage/postgres"
	"github.com/kraconst/GO_server/internal/usecase"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out, stderr io.Writer) error {
	var opts sim.RunOptions
	flags := flag.NewFlagSet("sim", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Песочница TeleCorp. Укажите отдельную PostgreSQL через переменные DB_*.")
		fmt.Fprintln(stderr, "Команда применяет миграции и создаёт демо-компанию с тестовыми учётными записями.")
		flags.PrintDefaults()
	}
	mode := flags.String("mode", "script", "Режим генерации диалогов (script или llm)")
	llmModel := flags.String("llm-model", "", "Модель для реплик менеджеров (по умолчанию AI_MODEL)")
	flags.IntVar(&opts.Days, "days", 5, "Глубина истории в днях")
	flags.BoolVar(&opts.SkipAI, "skip-ai", false, "Пропустить генерацию AI-саммари")
	flags.StringVar(&opts.CompanyName, "company-name", "Demo Sandbox Corp", "Название демо-компании")
	flags.StringVar(&opts.EmailSuffix, "reset-email-suffix", "", "Суффикс логинов новой компании (по умолчанию создаётся автоматически)")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		// FlagSet already wrote the error and usage.
		return errors.New("не удалось разобрать параметры запуска")
	}
	if flags.NArg() != 0 {
		return errors.New("позиционные аргументы не поддерживаются")
	}
	if *mode != "script" && *mode != "llm" {
		return fmt.Errorf("неизвестный режим %q, используйте --mode=script или --mode=llm", *mode)
	}
	if opts.Days < 1 || int64(opts.Days) > int64((1<<63-1)/(24*time.Hour)) {
		return errors.New("--days должен задавать положительный интервал, представимый в time.Duration")
	}

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("загрузить конфигурацию: %w", err)
	}
	if *mode == "llm" {
		model := strings.TrimSpace(*llmModel)
		if model == "" {
			model = cfg.AI.Model
		}
		opts.ReplyGenerator, err = sim.NewLLMGenerator(cfg.AI.BaseURL, cfg.AI.APIKey, model, cfg.AI.Timeout)
		if err != nil {
			return fmt.Errorf("настроить режим llm: %w", err)
		}
	}
	if cfg.Auth.JWTSecret != "" {
		opts.Tokens, err = usecase.NewJWT(cfg.Auth.JWTSecret, cfg.Auth.JWTTTL)
		if err != nil {
			return fmt.Errorf("настроить JWT: %w", err)
		}
	}
	if !opts.SkipAI && cfg.AI.Enabled() {
		if cfg.AI.Model == "" {
			fmt.Fprintln(stderr, "AI-саммари отключены: не задан AI_MODEL.")
		} else {
			client, err := ai.NewClient(cfg.AI.BaseURL, cfg.AI.APIKey, cfg.AI.Model, cfg.AI.Timeout, cfg.AI.MaxChars)
			if err != nil {
				return fmt.Errorf("настроить AI-саммари: %w", err)
			}
			opts.Summarizer = client
			opts.MaxSummaryMessages = cfg.AI.MaxMessages
		}
	}

	db, err := postgres.New(cfg.DB.DSN())
	if err != nil {
		// The driver may include connection parameters in diagnostics.
		return errors.New("подключиться к PostgreSQL не удалось, проверьте переменные DB_* и доступность базы")
	}
	defer db.Close()
	migrationCtx, cancel := context.WithTimeout(ctx, time.Minute)
	err = postgres.RunMigrations(migrationCtx, db, "migrations")
	cancel()
	if err != nil {
		return fmt.Errorf("применить миграции: %w", err)
	}
	result, err := sim.RunScript(ctx, db, opts)
	if err != nil {
		err = fmt.Errorf("запустить песочницу: %w", err)
	}
	if result.CompanyID > 0 {
		err = errors.Join(err, writeReport(out, result, err != nil))
	}
	return err
}

func writeReport(out io.Writer, result sim.RunResult, partial bool) error {
	var report strings.Builder
	if partial {
		fmt.Fprintln(&report, "Песочница создана частично.")
	}
	fmt.Fprintf(&report, "company_id=%d, аккаунтов=%d, чатов=%d\n", result.CompanyID, len(result.AccountIDs), result.ChatsImported)
	if result.Owner.Email != "" {
		fmt.Fprintf(&report, "owner %s  пароль %s\n", result.Owner.Email, result.Owner.Password)
	}
	for _, login := range result.Managers {
		fmt.Fprintf(&report, "manager %s  пароль %s  employee_id=%d\n", login.Email, login.Password, login.EmployeeID)
	}
	if stats := result.Dashboard; stats != nil {
		fmt.Fprintf(&report, "Дашборд: входящих %d, исходящих %d, активных чатов %d, новых контактов %d, без ответа %d, среднее время ответа %s\n",
			stats.MessagesIn, stats.MessagesOut, stats.ActiveChats, stats.NewContacts, stats.UnansweredChats, stats.AvgResponseTime)
	}
	for _, rating := range result.Ratings {
		fmt.Fprintf(&report, "Рейтинг %s (@%s, account_id=%d): сообщений %d (%d входящих, %d исходящих), чатов %d, контактов %d, среднее время ответа %s\n",
			rating.EmployeeName, rating.Username, rating.AccountID, rating.TotalMessages, rating.MessagesIn, rating.MessagesOut,
			rating.ActiveChats, rating.NewContacts, rating.AvgResponseTime)
	}
	if !partial || len(result.Alerts) > 0 {
		fmt.Fprintf(&report, "Алерты (%d)\n", len(result.Alerts))
		for _, alert := range result.Alerts {
			fmt.Fprintf(&report, "  %s  chat_id=%d  alert_id=%d\n", alert.Type, alert.ChatID, alert.ID)
		}
	}
	fmt.Fprintf(&report, "Саммари (%d)\n", len(result.Summaries))
	for _, summary := range result.Summaries {
		fmt.Fprintf(&report, "  chat_id=%d  тема=%q  договорённости=%q  следующий шаг=%q  открытые вопросы=%q  риск=%s\n",
			summary.ChatID, summary.Topic, summary.Agreements, summary.NextStep, summary.OpenQuestions, summary.Risk)
	}
	if _, err := io.WriteString(out, report.String()); err != nil {
		return fmt.Errorf("вывести сводку: %w", err)
	}
	return nil
}
