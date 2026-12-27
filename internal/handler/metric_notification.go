package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
)

func (h *Handler) ListMetricNotifications(c *gin.Context) {
	companyID, _, ok := h.metricWidgetScope(c)
	if !ok {
		return
	}
	var beforeID int64
	if raw, present := c.GetQueryArray("before_id"); present {
		id, err := strconv.ParseInt(raw[0], 10, 64)
		if len(raw) != 1 || err != nil || id <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "before_id must be a positive integer"})
			return
		}
		beforeID = id
	}
	page, err := h.accountDailyStatsUsecase.ListMetricNotifications(c.Request.Context(), companyID, beforeID)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	if page.Items == nil {
		page.Items = []domain.MetricNotification{}
	}
	c.JSON(http.StatusOK, page)
}

type metricNotificationReadRequest struct {
	ThroughID int64 `json:"through_id"`
}

func (req *metricNotificationReadRequest) decode(body io.Reader) error {
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(req); err != nil {
		return err
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		if err != nil {
			return err
		}
		return errors.New("unexpected trailing JSON")
	}
	return nil
}

func (h *Handler) MarkMetricNotificationsRead(c *gin.Context) {
	companyID, _, ok := h.metricWidgetScope(c)
	if !ok {
		return
	}
	var req metricNotificationReadRequest
	if err := req.decode(c.Request.Body); err != nil || req.ThroughID <= 0 {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
		} else {
			c.JSON(http.StatusBadRequest, gin.H{"error": "expected a positive through_id"})
		}
		return
	}
	if err := h.accountDailyStatsUsecase.MarkMetricNotificationsRead(c.Request.Context(), companyID, req.ThroughID); err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	c.Status(http.StatusNoContent)
}
