package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type metricPreviewRequest struct {
	From            string                 `json:"from"`
	To              string                 `json:"to"`
	GroupBy         string                 `json:"group_by"`
	ComparePrevious metricComparisonFlag   `json:"compare_previous"`
	Filters         metricFiltersRequest   `json:"filters"`
	Metric          domain.MetricKey       `json:"metric"`
	Formula         *domain.MetricFormula  `json:"formula"`
	Threshold       metricThresholdRequest `json:"threshold"`
}

// A missing comparison flag defaults to false. Explicit null isn't a boolean.
type metricComparisonFlag bool

func (f *metricComparisonFlag) UnmarshalJSON(data []byte) error {
	if bytes.Equal(data, []byte("null")) {
		return errors.New("compare_previous must be a boolean")
	}
	return json.Unmarshal(data, (*bool)(f))
}

// Non-pointer fields distinguish omitted filters from explicit nulls, which
// would otherwise silently widen a query.
type metricFiltersRequest struct {
	value *domain.MetricFilters
}

type metricFilterList[T int64 | string] []T

func (list *metricFilterList[T]) UnmarshalJSON(data []byte) error {
	var values []*T
	if err := json.Unmarshal(data, &values); err != nil {
		return err
	}
	if values == nil {
		return errors.New("metric filter must be an array")
	}
	*list = make([]T, len(values))
	for i, value := range values {
		if value == nil {
			return errors.New("metric filter values cannot be null")
		}
		(*list)[i] = *value
	}
	return nil
}

func (f *metricFiltersRequest) UnmarshalJSON(data []byte) error {
	var fields *struct {
		EmployeeIDs metricFilterList[int64]  `json:"employee_ids"`
		AccountIDs  metricFilterList[int64]  `json:"account_ids"`
		Statuses    metricFilterList[string] `json:"statuses"`
		TagIDs      metricFilterList[int64]  `json:"tag_ids"`
		AlertTypes  metricFilterList[string] `json:"alert_types"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&fields); err != nil {
		return err
	}
	if fields == nil {
		return errors.New("filters must be an object")
	}
	f.value = &domain.MetricFilters{
		EmployeeIDs: fields.EmployeeIDs, AccountIDs: fields.AccountIDs,
		Statuses: fields.Statuses, TagIDs: fields.TagIDs, AlertTypes: fields.AlertTypes,
	}
	return nil
}

type metricThresholdRequest struct {
	value *domain.MetricThreshold
}

func (t *metricThresholdRequest) UnmarshalJSON(data []byte) error {
	var fields struct {
		Op           domain.MetricComparison `json:"op"`
		Value        *float64                `json:"value"`
		MinSample    json.RawMessage         `json:"min_sample"`
		SampleMetric json.RawMessage         `json:"sample_metric"`
		Notify       json.RawMessage         `json:"notify"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&fields); err != nil {
		return err
	}
	if fields.Value == nil {
		return errors.New("threshold.value is required")
	}
	result := &domain.MetricThreshold{Op: fields.Op, Value: *fields.Value}
	if fields.Notify != nil {
		if err := json.Unmarshal(fields.Notify, &result.Notify); err != nil || bytes.Equal(fields.Notify, []byte("null")) {
			return errors.New("threshold.notify must be a boolean")
		}
	}
	if fields.MinSample != nil {
		if err := json.Unmarshal(fields.MinSample, &result.MinSample); err != nil || result.MinSample == nil {
			return errors.New("threshold.min_sample must be an integer")
		}
	}
	if fields.SampleMetric != nil {
		if err := json.Unmarshal(fields.SampleMetric, &result.SampleMetric); err != nil || result.SampleMetric == "" {
			return errors.New("threshold.sample_metric must be a non-empty string")
		}
	}
	t.value = result
	return nil
}

func (h *Handler) MetricHistory(c *gin.Context) {
	companyID, input := h.metricRequest(c)
	if input == nil {
		return
	}
	result, err := h.accountDailyStatsUsecase.MetricHistory(c.Request.Context(), companyID, *input)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h *Handler) PreviewMetric(c *gin.Context) {
	companyID, input := h.metricRequest(c)
	if input == nil {
		return
	}
	result, err := h.accountDailyStatsUsecase.PreviewMetric(c.Request.Context(), companyID, *input)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	c.JSON(http.StatusOK, result)
}

// metricRequest shares the same strict body and tenant handling between
// previews, history and source chats. A nil input means the error was sent.
func (h *Handler) metricRequest(c *gin.Context) (int64, *usecase.MetricPreviewInput) {
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return 0, nil
	}

	request, err := decodeMetricPreviewRequest(c.Request.Body)
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
			return 0, nil
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return 0, nil
	}
	from, err := time.Parse(time.DateOnly, request.From)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "from is required in YYYY-MM-DD format"})
		return 0, nil
	}
	to, err := time.Parse(time.DateOnly, request.To)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "to is required in YYYY-MM-DD format"})
		return 0, nil
	}
	input := usecase.MetricPreviewInput{
		From:            from,
		To:              to,
		GroupBy:         request.GroupBy,
		ComparePrevious: bool(request.ComparePrevious),
		Filters:         request.Filters.value,
		Metric:          request.Metric,
		Formula:         request.Formula,
		Threshold:       request.Threshold.value,
	}

	if h.accountDailyStatsUsecase == nil {
		handleUsecaseError(c, errors.New("metrics preview usecase is not configured"), "")
		return 0, nil
	}
	return companyID, &input
}

func decodeMetricPreviewRequest(body io.Reader) (*metricPreviewRequest, error) {
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	var request *metricPreviewRequest
	if err := decoder.Decode(&request); err != nil {
		return nil, err
	}
	if request == nil {
		return nil, errors.New("expected a JSON request object")
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("expected one JSON request object")
	}
	return request, nil
}
