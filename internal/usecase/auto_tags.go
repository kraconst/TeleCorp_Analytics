package usecase

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/kraconst/GO_server/internal/domain"
)

func (u *ChatSummaryUsecase) autoTagsForAnalysis(ctx context.Context, companyID, chatID int64) ([]domain.Tag, error) {
	if u.autoTags == nil {
		return nil, nil
	}
	tags, err := u.autoTags.ListAutoTagCandidates(ctx, companyID, chatID)
	if accessErr := recheckManagerChatAccess(ctx, u.chats, u.accounts, companyID, chatID); accessErr != nil {
		return nil, accessErr
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, fmt.Errorf("load automatic tag candidates: %w", ctxErr)
	}
	if err != nil {
		if errors.Is(err, domain.ErrForbidden) || errors.Is(err, domain.ErrNotFound) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("load automatic tag candidates: %w", err)
		}
		// Tag catalogue failures should not prevent summary generation or alert evaluation.
		log.Printf("chat summary: automatic tag candidates unavailable: company_id=%d chat_id=%d", companyID, chatID)
		return nil, nil
	}

	var scoped []domain.Tag
	seen := make(map[int64]struct{}, len(tags))
	for _, tag := range tags {
		if tag.CompanyID != companyID || tag.ID <= 0 || tag.Name == "" || tag.Slug == "" {
			continue
		}
		if _, exists := seen[tag.ID]; exists {
			continue
		}
		seen[tag.ID] = struct{}{}
		scoped = append(scoped, tag)
	}
	return scoped, nil
}

func (u *ChatSummaryUsecase) applyAutoTagSuggestions(ctx context.Context, companyID, chatID, analyzedMessageID int64, offered []domain.Tag, suggestedIDs []int64) {
	if analyzedMessageID <= 0 || len(offered) == 0 || len(suggestedIDs) == 0 {
		return
	}
	selected := make(map[int64]struct{}, len(suggestedIDs))
	for _, id := range suggestedIDs {
		selected[id] = struct{}{}
	}
	var candidates []domain.Tag
	for _, tag := range offered {
		if _, exists := selected[tag.ID]; exists {
			candidates = append(candidates, tag)
		}
	}
	if len(candidates) == 0 {
		return
	}
	if err := u.autoTags.ApplyAutoTags(ctx, companyID, chatID, analyzedMessageID, candidates); err != nil {
		log.Printf("chat summary: automatic tags not applied (summary saved): company_id=%d chat_id=%d", companyID, chatID)
	}
}
