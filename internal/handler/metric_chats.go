package handler

import (
	"net/http"
	"net/url"
	"strconv"

	"github.com/gin-gonic/gin"
)

func (h *Handler) MetricChats(c *gin.Context) {
	// URL.Query silently drops malformed pairs, which could turn a group
	// selection into a request for all chats contributing to the total.
	params, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query string"})
		return
	}
	for key, values := range params {
		if len(values) != 1 || (key != "group_key" && key != "after_id" && key != "company_id") {
			c.JSON(http.StatusBadRequest, gin.H{"error": "unexpected or repeated query parameter"})
			return
		}
	}
	var afterID int64
	if params.Has("after_id") {
		raw := params.Get("after_id")
		afterID, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || afterID <= 0 || strconv.FormatInt(afterID, 10) != raw {
			c.JSON(http.StatusBadRequest, gin.H{"error": "after_id must be a positive integer"})
			return
		}
	}
	companyID, input := h.metricRequest(c)
	if input == nil {
		return
	}
	page, err := h.accountDailyStatsUsecase.MetricChats(c.Request.Context(), companyID, *input, params.Get("group_key"), afterID)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	c.JSON(http.StatusOK, page)
}
