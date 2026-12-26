package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
)

const (
	maxTagLength      = 64
	maxTagFilterItems = 100
)

var errTagRepositoryUnavailable = errors.New("tag repository is not configured")

func (u *ChatUsecase) ListTags(ctx context.Context, companyID int64) ([]domain.Tag, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if _, err := domain.ManagerEmployee(ctx, companyID); err != nil {
		return nil, err
	}
	if u.tags == nil {
		return nil, errTagRepositoryUnavailable
	}
	tags, err := u.tags.ListTags(ctx, companyID)
	if err != nil {
		return nil, err
	}
	if tags == nil {
		tags = []domain.Tag{}
	}
	return tags, nil
}

func (u *ChatUsecase) CreateTag(ctx context.Context, companyID int64, name, slug string, color domain.TagColor) (*domain.Tag, error) {
	if err := requireTagCatalogOwner(ctx, companyID); err != nil {
		return nil, err
	}
	name, err := normalizeTagName(name)
	if err != nil {
		return nil, err
	}
	if slug == "" {
		slug = domain.TagSlugFromName(name)
	}
	slug, err = normalizeTagSlug(slug)
	if err != nil {
		return nil, err
	}
	if !domain.ValidPersonalTagIdentity(name, slug) {
		return nil, fmt.Errorf("%w: personal chat tag name and slug must match", domain.ErrValidation)
	}
	if color == "" {
		color = domain.TagColorSlate
	}
	if !validTagColor(color) {
		return nil, fmt.Errorf("%w: invalid tag color", domain.ErrValidation)
	}
	if u.tags == nil {
		return nil, errTagRepositoryUnavailable
	}
	return u.tags.CreateTag(ctx, domain.Tag{CompanyID: companyID, Name: name, Slug: slug, Color: color})
}

func (u *ChatUsecase) UpdateTag(ctx context.Context, companyID, id int64, patch domain.TagPatch) (*domain.Tag, error) {
	if err := requireTagCatalogOwner(ctx, companyID); err != nil {
		return nil, err
	}
	if id <= 0 {
		return nil, fmt.Errorf("%w: invalid tag_id", domain.ErrValidation)
	}
	if patch.Name == nil && patch.Color == nil {
		return nil, fmt.Errorf("%w: at least one tag field must be provided", domain.ErrValidation)
	}
	if patch.Name != nil {
		name, err := normalizeTagName(*patch.Name)
		if err != nil {
			return nil, err
		}
		patch.Name = &name
	}
	if patch.Color != nil && !validTagColor(*patch.Color) {
		return nil, fmt.Errorf("%w: invalid tag color", domain.ErrValidation)
	}
	if u.tags == nil {
		return nil, errTagRepositoryUnavailable
	}
	return u.tags.UpdateTag(ctx, companyID, id, patch)
}

func (u *ChatUsecase) DeleteTag(ctx context.Context, companyID, id int64) error {
	if err := requireTagCatalogOwner(ctx, companyID); err != nil {
		return err
	}
	if id <= 0 {
		return fmt.Errorf("%w: invalid tag_id", domain.ErrValidation)
	}
	if u.tags == nil {
		return errTagRepositoryUnavailable
	}
	return u.tags.DeleteTag(ctx, companyID, id)
}

func (u *ChatUsecase) AttachTag(ctx context.Context, companyID, chatID, tagID int64) error {
	if err := u.authorizeTagAssignment(ctx, companyID, chatID, tagID); err != nil {
		return err
	}
	return u.tags.AttachTag(ctx, companyID, chatID, tagID)
}

func (u *ChatUsecase) DetachTag(ctx context.Context, companyID, chatID, tagID int64) error {
	if err := u.authorizeTagAssignment(ctx, companyID, chatID, tagID); err != nil {
		return err
	}
	return u.tags.DetachTag(ctx, companyID, chatID, tagID)
}

func (u *ChatUsecase) authorizeTagAssignment(ctx context.Context, companyID, chatID, tagID int64) error {
	if tagID <= 0 {
		return fmt.Errorf("%w: invalid tag_id", domain.ErrValidation)
	}
	if _, err := u.GetByID(ctx, companyID, chatID); err != nil {
		return err
	}
	if u.tags == nil {
		return errTagRepositoryUnavailable
	}
	return nil
}

func requireTagCatalogOwner(ctx context.Context, companyID int64) error {
	if companyID <= 0 {
		return fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	return requireOwner(ctx, companyID)
}

func normalizeTagName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxTagLength || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("%w: tag name must contain between 1 and %d characters", domain.ErrValidation, maxTagLength)
	}
	return name, nil
}

func tagSlugRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func normalizeTagSlug(raw string) (string, error) {
	slug := strings.ToLower(strings.TrimSpace(raw))
	if slug == "" || utf8.RuneCountInString(slug) > maxTagLength {
		return "", fmt.Errorf("%w: invalid tag slug", domain.ErrValidation)
	}
	expectRune := true
	for _, r := range slug {
		if tagSlugRune(r) {
			expectRune = false
			continue
		}
		if expectRune || r != '-' && r != '_' {
			return "", fmt.Errorf("%w: invalid tag slug", domain.ErrValidation)
		}
		expectRune = true
	}
	if expectRune {
		return "", fmt.Errorf("%w: invalid tag slug", domain.ErrValidation)
	}
	return slug, nil
}

// NormalizeFilterTags validates and deduplicates repeated or comma-separated tag slugs.
func NormalizeFilterTags(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	var tags []string
	seen := make(map[string]struct{})
	count := 0
	for _, value := range values {
		for part := range strings.SplitSeq(value, ",") {
			count++
			if count > maxTagFilterItems {
				return nil, fmt.Errorf("%w: too many tag filters", domain.ErrValidation)
			}
			if strings.TrimSpace(part) == "" {
				continue
			}
			slug, err := normalizeTagSlug(part)
			if err != nil {
				return nil, err
			}
			if _, exists := seen[slug]; !exists {
				seen[slug] = struct{}{}
				tags = append(tags, slug)
			}
		}
	}
	return tags, nil
}

func validTagColor(color domain.TagColor) bool {
	switch color {
	case domain.TagColorSlate, domain.TagColorBlue, domain.TagColorEmerald, domain.TagColorAmber,
		domain.TagColorRed, domain.TagColorViolet, domain.TagColorOrange:
		return true
	default:
		return false
	}
}
