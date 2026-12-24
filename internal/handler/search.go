package handler

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

// SearchService ищет сообщения компании и ставит их в очередь переиндексации (RFC 09).
// Валидация запроса, RBAC, выбор режима и деградация выполняются в usecase.
type SearchService interface {
	Search(ctx context.Context, companyID int64, q domain.MessageSearchQuery) (domain.MessageSearchResult, error)
	Reindex(ctx context.Context, companyID int64) (domain.ReindexResult, error)
}

var _ SearchService = (*usecase.SearchUsecase)(nil)

// errSearchNotConfigured — сервис поиска не подключён при сборке приложения.
var errSearchNotConfigured = fmt.Errorf("%w: message search is not configured", domain.ErrUnavailable)

// SetSearch подключает сервис поиска до обслуживания InitRoutes.
// nil, в том числе typed nil, оставляет оба маршрута поиска отвечать 503.
func (h *Handler) SetSearch(service SearchService) {
	if isNilSearchService(service) {
		service = nil
	}
	h.search = service
}

func isNilSearchService(service SearchService) bool {
	if service == nil {
		return true
	}
	value := reflect.ValueOf(service)
	switch value.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.Interface:
		return value.IsNil()
	default:
		return false
	}
}

// SearchMessages handles GET /search/messages.
func (h *Handler) SearchMessages(c *gin.Context) {
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	if h.search == nil {
		handleUsecaseError(c, errSearchNotConfigured, "")
		return
	}
	query, err := parseMessageSearchQuery(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	result, err := h.search.Search(c.Request.Context(), companyID, query)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	if result.Items == nil {
		result.Items = []domain.MessageSearchItem{}
	}
	c.JSON(http.StatusOK, result)
}

// ReindexSearch handles POST /search/reindex (owner only). Тело запроса не читается.
func (h *Handler) ReindexSearch(c *gin.Context) {
	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	if h.search == nil {
		handleUsecaseError(c, errSearchNotConfigured, "")
		return
	}
	result, err := h.search.Reindex(c.Request.Context(), companyID)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	c.JSON(http.StatusAccepted, result)
}

// parseMessageSearchQuery разбирает только типы параметров. Пустой или длинный q,
// режим, from > to и верхнюю границу limit проверяет usecase.
func parseMessageSearchQuery(c *gin.Context) (domain.MessageSearchQuery, error) {
	query := domain.MessageSearchQuery{
		Query: c.Query("q"),
		Mode:  domain.SearchMode(c.Query("mode")),
	}
	var err error
	if query.AccountID, err = optionalPositiveIDQuery(c, "account_id"); err != nil {
		return domain.MessageSearchQuery{}, err
	}
	if query.EmployeeID, err = optionalPositiveIDQuery(c, "employee_id"); err != nil {
		return domain.MessageSearchQuery{}, err
	}
	if query.ChatID, err = optionalPositiveIDQuery(c, "chat_id"); err != nil {
		return domain.MessageSearchQuery{}, err
	}
	if query.From, err = optionalDateQuery(c, "from"); err != nil {
		return domain.MessageSearchQuery{}, err
	}
	if query.To, err = optionalDateQuery(c, "to"); err != nil {
		return domain.MessageSearchQuery{}, err
	}
	if raw := c.Query("limit"); raw != "" {
		// Явный limit=0 отклоняется здесь: в MessageSearchQuery ноль означает
		// «не задан», и usecase подставил бы значение по умолчанию.
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 {
			return domain.MessageSearchQuery{}, fmt.Errorf("%w: limit must be between 1 and %d", domain.ErrValidation, domain.MaxSearchLimit)
		}
		query.Limit = limit
	}
	return query, nil
}

func optionalPositiveIDQuery(c *gin.Context, name string) (*int64, error) {
	raw := c.Query(name)
	if raw == "" {
		return nil, nil
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return nil, fmt.Errorf("%w: %s must be a positive number", domain.ErrValidation, name)
	}
	return &id, nil
}

// optionalDateQuery разбирает дату YYYY-MM-DD так же, как фильтры дат GET /chats.
func optionalDateQuery(c *gin.Context, name string) (*time.Time, error) {
	raw := c.Query(name)
	if raw == "" {
		return nil, nil
	}
	day, err := time.Parse(time.DateOnly, raw)
	if err != nil || len(raw) != len(time.DateOnly) {
		return nil, fmt.Errorf("%w: %s must be in format YYYY-MM-DD", domain.ErrValidation, name)
	}
	day = day.UTC()
	return &day, nil
}
