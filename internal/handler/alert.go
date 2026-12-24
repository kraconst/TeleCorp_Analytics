package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

// The existing API uses company 1 until authentication supplies a company ID.
const alertCompanyID int64 = 1

func (h *Handler) alerts(c *gin.Context) *usecase.AlertUsecase {
	if h.alertUsecase != nil {
		return h.alertUsecase
	}
	if !h.allowDemo(c) {
		return nil
	}
	return usecase.NewAlertUsecase(h.demoAlerts, nil, nil)
}

func (h *Handler) ListAlerts(c *gin.Context) {
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}

	filter := domain.AlertFilter{
		Resolved: domain.AlertResolvedFalse,
	}
	if r := c.Query("resolved"); r != "" {
		switch domain.AlertResolvedFilter(r) {
		case domain.AlertResolvedFalse, domain.AlertResolvedTrue, domain.AlertResolvedAll:
			filter.Resolved = domain.AlertResolvedFilter(r)
		default:
			handleUsecaseError(c, fmt.Errorf("%w: resolved must be true, false, or all", domain.ErrValidation), "")
			return
		}
	}
	if t := c.Query("type"); t != "" {
		alertType := domain.AlertType(t)
		switch alertType {
		case domain.AlertTypeNoReply,
			domain.AlertTypeComplaint,
			domain.AlertTypeRefusal,
			domain.AlertTypeNegative,
			domain.AlertTypeUrgent,
			domain.AlertTypeCustom,
			domain.AlertTypePersonalChat:
			filter.Type = &alertType
		default:
			handleUsecaseError(c, fmt.Errorf("%w: invalid alert type", domain.ErrValidation), "")
			return
		}
	}
	if values, present := c.GetQueryArray("rule_id"); present {
		var raw string
		if len(values) == 1 {
			raw = values[0]
		}
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			handleUsecaseError(c, fmt.Errorf("%w: rule_id must be a positive number", domain.ErrValidation), "")
			return
		}
		filter.RuleID = &id
	}

	service := h.alerts(c)
	if service == nil {
		return
	}
	alerts, err := service.ListByCompany(c.Request.Context(), companyID, filter)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	if alerts == nil {
		alerts = make([]domain.Alert, 0)
	}
	c.JSON(http.StatusOK, alerts)
}

func (h *Handler) ResolveAlert(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(400, gin.H{"error": "id must be a positive number"})
		return
	}
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}

	service := h.alerts(c)
	if service == nil {
		return
	}
	if err := service.Resolve(c.Request.Context(), companyID, id); err != nil {
		handleUsecaseError(c, err, "alert not found")
		return
	}
	c.JSON(200, gin.H{"status": "resolved"})
}

// Each handler owns its demonstration state; concurrent reads and updates are safe.
type demoAlertStore struct {
	mu     sync.RWMutex
	alerts []domain.Alert
}

func newDemoAlertStore() *demoAlertStore {
	return &demoAlertStore{alerts: []domain.Alert{
		{ID: 2, CompanyID: alertCompanyID, ChatID: 2, Type: domain.AlertTypeComplaint, CreatedAt: time.Date(2026, 9, 15, 15, 0, 0, 0, time.UTC)},
		{ID: 1, CompanyID: alertCompanyID, ChatID: 1, Type: domain.AlertTypeNoReply, CreatedAt: time.Date(2026, 9, 1, 12, 5, 0, 0, time.UTC)},
	}}
}

func (s *demoAlertStore) Create(context.Context, domain.Alert) (int64, error) {
	return 0, errors.New("demo alerts are read-only except for resolution")
}

func (s *demoAlertStore) ExistsActive(_ context.Context, companyID, chatID int64, alertType domain.AlertType) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, alert := range s.alerts {
		if alert.CompanyID == companyID && alert.ChatID == chatID && alert.Type == alertType && alert.ResolvedAt == nil {
			return true, nil
		}
	}
	return false, nil
}

func (s *demoAlertStore) FindExpiredNoReplyChats(context.Context) ([]domain.NoReplyChat, error) {
	return []domain.NoReplyChat{}, nil
}

func (s *demoAlertStore) CreateExpiredNoReply(context.Context, int64, int64, time.Time) (int64, error) {
	return 0, domain.ErrUnavailable
}

func (s *demoAlertStore) CloseClientReplyWait(context.Context, int64, int64, int64) error {
	return domain.ErrUnavailable
}

func (s *demoAlertStore) ListActiveByCompany(ctx context.Context, companyID int64) ([]domain.Alert, error) {
	return s.ListByCompany(ctx, companyID, domain.AlertFilter{Resolved: domain.AlertResolvedFalse})
}

func (s *demoAlertStore) ListByCompany(_ context.Context, companyID int64, filter domain.AlertFilter) ([]domain.Alert, error) {
	s.mu.RLock()
	alerts := make([]domain.Alert, 0)
	for _, alert := range s.alerts {
		if alert.CompanyID != companyID {
			continue
		}
		switch filter.Resolved {
		case "", domain.AlertResolvedFalse:
			if alert.ResolvedAt != nil {
				continue
			}
		case domain.AlertResolvedTrue:
			if alert.ResolvedAt == nil {
				continue
			}
		case domain.AlertResolvedAll:
		default:
			s.mu.RUnlock()
			return nil, fmt.Errorf("%w: resolved must be true, false, or all", domain.ErrValidation)
		}
		if filter.Type != nil && alert.Type != *filter.Type {
			continue
		}
		if filter.RuleID != nil && (alert.RuleID == nil || *alert.RuleID != *filter.RuleID) {
			continue
		}
		alerts = append(alerts, alert)
	}
	s.mu.RUnlock()

	sort.Slice(alerts, func(i, j int) bool {
		if filter.Resolved == domain.AlertResolvedTrue {
			ri, rj := alerts[i].ResolvedAt, alerts[j].ResolvedAt
			if ri != nil && rj != nil && !ri.Equal(*rj) {
				return ri.After(*rj)
			}
			return alerts[i].ID > alerts[j].ID
		}
		if !alerts[i].CreatedAt.Equal(alerts[j].CreatedAt) {
			return alerts[i].CreatedAt.After(alerts[j].CreatedAt)
		}
		return alerts[i].ID > alerts[j].ID
	})
	return alerts, nil
}

func (s *demoAlertStore) activeChatIDs(companyID int64) map[int64]bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := make(map[int64]bool)
	for _, alert := range s.alerts {
		if alert.CompanyID == companyID && alert.ResolvedAt == nil {
			ids[alert.ChatID] = true
		}
	}
	return ids
}

func (s *demoAlertStore) Resolve(_ context.Context, companyID, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.alerts {
		alert := &s.alerts[i]
		if alert.ID == id && alert.CompanyID == companyID {
			if alert.ResolvedAt == nil {
				now := time.Now().UTC()
				alert.ResolvedAt = &now
			}
			return nil
		}
	}
	return domain.ErrNotFound
}
