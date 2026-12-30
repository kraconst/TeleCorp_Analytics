package handler

import (
	"errors"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

// --- Analytics ---

func parseDateRange(fromStr, toStr string) (time.Time, time.Time, error) {
	var from, to time.Time
	var err error

	if toStr != "" {
		to, err = time.Parse("2006-01-02", toStr)
		if err != nil {
			return time.Time{}, time.Time{}, errors.New("to must be in format YYYY-MM-DD")
		}
	} else {
		now := time.Now().UTC()
		to = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	}

	if fromStr != "" {
		from, err = time.Parse("2006-01-02", fromStr)
		if err != nil {
			return time.Time{}, time.Time{}, errors.New("from must be in format YYYY-MM-DD")
		}
	} else {
		from = usecase.DefaultStatsStart(to)
	}

	if from.After(to) {
		return time.Time{}, time.Time{}, errors.New("from date must not be after to date")
	}

	return from, to, nil
}

func (h *Handler) GetDashboard(c *gin.Context) {
	from, to, err := parseDateRange(c.Query("from"), c.Query("to"))
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}

	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}

	if h.accountDailyStatsUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		mockMu.RLock()
		stats := mockDashboard
		mockMu.RUnlock()
		c.JSON(200, stats)
		return
	}

	stats, err := h.accountDailyStatsUsecase.GetDashboard(c.Request.Context(), companyID, from, to)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	c.JSON(200, stats)
}

func (h *Handler) GetAccountRatings(c *gin.Context) {
	from, to, err := parseDateRange(c.Query("from"), c.Query("to"))
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}

	companyID, err := h.requestCompany(c)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}

	if h.accountDailyStatsUsecase == nil {
		if !h.allowDemo(c) {
			return
		}
		mockMu.RLock()
		ratings := make([]domain.AccountRating, len(mockAccountRatings))
		copy(ratings, mockAccountRatings)
		mockMu.RUnlock()
		c.JSON(200, ratings)
		return
	}

	ratings, err := h.accountDailyStatsUsecase.GetAccountRatings(c.Request.Context(), companyID, from, to)
	if err != nil {
		handleUsecaseError(c, err, "")
		return
	}
	if ratings == nil {
		ratings = make([]domain.AccountRating, 0)
	}
	c.JSON(200, ratings)
}
