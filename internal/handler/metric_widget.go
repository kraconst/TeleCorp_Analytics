package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
)

type metricWidgetRequest struct {
	Title     *string               `json:"title"`
	ChartType *string               `json:"chart_type"`
	Position  *int                  `json:"position"`
	Query     *metricPreviewRequest `json:"query"`
}

func decodeMetricWidget(body io.Reader) (domain.MetricWidgetPatch, error) {
	var patch domain.MetricWidgetPatch
	data, err := io.ReadAll(body)
	if err != nil {
		return patch, err
	}
	var req metricWidgetRequest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return patch, err
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return patch, errors.New("expected one JSON request object")
	}
	// A null PATCH field would otherwise silently act as an omitted field.
	tokens := json.NewDecoder(bytes.NewReader(data))
	for {
		token, err := tokens.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return patch, err
		}
		if token == nil {
			return patch, errors.New("widget fields cannot be null")
		}
	}
	patch.Title, patch.ChartType, patch.Position = req.Title, req.ChartType, req.Position
	if q := req.Query; q != nil {
		patch.Query = &domain.MetricWidgetQuery{
			From: q.From, To: q.To, GroupBy: q.GroupBy, Metric: q.Metric,
			Formula: q.Formula, Filters: q.Filters.value, ComparePrevious: bool(q.ComparePrevious),
		}
		if t := q.Threshold; t != nil {
			if t.Value == nil {
				return patch, errors.New("threshold.value is required")
			}
			patch.Query.Threshold = &domain.MetricThreshold{Op: t.Op, Value: *t.Value}
		}
	}
	return patch, nil
}

func metricWidgetBody(c *gin.Context) (domain.MetricWidgetPatch, bool) {
	patch, err := decodeMetricWidget(c.Request.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
		} else {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		}
		return patch, false
	}
	return patch, true
}

func (h *Handler) metricWidgetScope(c *gin.Context) (int64, int64, bool) {
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return 0, 0, false
	}
	if h.accountDailyStatsUsecase == nil {
		handleUsecaseError(c, errors.New("metrics service unavailable"), "")
		return 0, 0, false
	}
	var id int64
	if raw := c.Param("id"); raw != "" {
		id, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "id must be a positive number"})
			return 0, 0, false
		}
	}
	return companyID, id, true
}

func (h *Handler) ListMetricWidgets(c *gin.Context) {
	companyID, _, ok := h.metricWidgetScope(c)
	if !ok {
		return
	}
	widgets, err := h.accountDailyStatsUsecase.ListMetricWidgets(c.Request.Context(), companyID)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	c.JSON(http.StatusOK, widgets)
}

func (h *Handler) CreateMetricWidget(c *gin.Context) {
	companyID, _, ok := h.metricWidgetScope(c)
	if !ok {
		return
	}
	p, ok := metricWidgetBody(c)
	if !ok {
		return
	}
	if p.Title == nil || p.ChartType == nil || p.Query == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "title, chart_type and query are required"})
		return
	}
	widget := domain.MetricWidget{CompanyID: companyID, Title: *p.Title, ChartType: *p.ChartType, Query: *p.Query}
	if p.Position != nil {
		widget.Position = *p.Position
	}
	saved, err := h.accountDailyStatsUsecase.CreateMetricWidget(c.Request.Context(), widget)
	if err != nil {
		handleUsecaseError(c, err, "company not found")
		return
	}
	c.JSON(http.StatusCreated, saved)
}

func (h *Handler) UpdateMetricWidget(c *gin.Context) {
	companyID, id, ok := h.metricWidgetScope(c)
	if !ok {
		return
	}
	patch, ok := metricWidgetBody(c)
	if !ok {
		return
	}
	widget, err := h.accountDailyStatsUsecase.UpdateMetricWidget(c.Request.Context(), companyID, id, patch)
	if err != nil {
		handleUsecaseError(c, err, "widget not found")
		return
	}
	c.JSON(http.StatusOK, widget)
}

func (h *Handler) DeleteMetricWidget(c *gin.Context) {
	companyID, id, ok := h.metricWidgetScope(c)
	if !ok {
		return
	}
	if err := h.accountDailyStatsUsecase.DeleteMetricWidget(c.Request.Context(), companyID, id); err != nil {
		handleUsecaseError(c, err, "widget not found")
		return
	}
	c.Status(http.StatusNoContent)
}
