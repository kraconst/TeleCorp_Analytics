package config

import (
	"encoding/base64"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

type TelegramConfig struct {
	APIID           int
	APIHash         string
	Proxy           string
	SessionKey      []byte
	SyncEnabled     bool
	SyncInterval    time.Duration
	SyncBatchLimit  int
	SyncInitialDays int
}

// Configured reports whether a manual sync can use the server credentials.
func (c TelegramConfig) Configured() bool {
	return c.APIID > 0 && c.APIID <= math.MaxInt32 && strings.TrimSpace(c.APIHash) != "" && len(c.SessionKey) == 32
}

func (c TelegramConfig) String() string {
	return fmt.Sprintf("{APIID:%d APIHash:%s Proxy:%s SessionKey:%s SyncEnabled:%t SyncInterval:%s SyncBatchLimit:%d SyncInitialDays:%d}",
		c.APIID, maskSecret(c.APIHash), maskProxyURL(c.Proxy), maskBytes(c.SessionKey), c.SyncEnabled, c.SyncInterval, c.SyncBatchLimit, c.SyncInitialDays)
}

func (c TelegramConfig) GoString() string {
	return fmt.Sprintf("config.TelegramConfig{APIID:%d, APIHash:%q, Proxy:%q, SessionKey:%q, SyncEnabled:%t, SyncInterval:%d, SyncBatchLimit:%d, SyncInitialDays:%d}",
		c.APIID, maskSecret(c.APIHash), maskProxyURL(c.Proxy), maskBytes(c.SessionKey), c.SyncEnabled, int64(c.SyncInterval), c.SyncBatchLimit, c.SyncInitialDays)
}

func loadTelegram() TelegramConfig {
	apiID, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("TELEGRAM_API_ID")), 10, 32)
	if err != nil || apiID <= 0 {
		apiID = 0
	}
	interval := time.Minute
	if value, err := time.ParseDuration(strings.TrimSpace(os.Getenv("TELEGRAM_SYNC_INTERVAL"))); err == nil && value > 0 {
		interval = value
	}
	batchLimit := 100
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("TELEGRAM_SYNC_BATCH_LIMIT"))); err == nil && value >= 1 && value <= 100 {
		batchLimit = value
	}
	initialDays := DefaultTelegramSyncInitialDays
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("TELEGRAM_SYNC_INITIAL_DAYS"))); err == nil && value > 0 {
		initialDays = value
	}

	proxy := strings.TrimSpace(os.Getenv("TELEGRAM_PROXY"))
	useProxy, useProxyErr := strconv.ParseBool(strings.TrimSpace(os.Getenv("USE_PROXY")))
	noProxy, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv("TELEGRAM_NO_PROXY")))
	if noProxy || (useProxyErr == nil && !useProxy) {
		proxy = ""
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv("TELEGRAM_SESSION_KEY")))
	if err != nil || len(key) != 32 {
		key = nil
	}
	cfg := TelegramConfig{
		APIID:           int(apiID),
		APIHash:         strings.TrimSpace(os.Getenv("TELEGRAM_API_HASH")),
		Proxy:           proxy,
		SessionKey:      key,
		SyncInterval:    interval,
		SyncBatchLimit:  batchLimit,
		SyncInitialDays: initialDays,
	}
	enabled, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv("TELEGRAM_SYNC_ENABLED")))
	cfg.SyncEnabled = enabled && cfg.Configured()
	return cfg
}
