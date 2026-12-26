package domain

import (
	"strings"
	"time"
	"unicode"
)

type TagColor string

const (
	TagColorSlate   TagColor = "slate"
	TagColorBlue    TagColor = "blue"
	TagColorEmerald TagColor = "emerald"
	TagColorAmber   TagColor = "amber"
	TagColorRed     TagColor = "red"
	TagColorViolet  TagColor = "violet"
	TagColorOrange  TagColor = "orange"
)

type TagSource string

const (
	TagSourceManual TagSource = "manual"
	TagSourceAuto   TagSource = "auto"
)

type TagState string

const (
	TagStateActive    TagState = "active"
	TagStateMuted     TagState = "muted"
	TagStateSuggested TagState = "suggested"
)

// PersonalChatTagSlug identifies the company catalog tag used for personal chat suggestions.
const PersonalChatTagSlug = "личный-чат"

// TagSlugFromName generates the default catalog slug from a display name.
func TagSlugFromName(name string) string {
	parts := strings.FieldsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	return strings.ToLower(strings.Join(parts, "-"))
}

// ValidPersonalTagIdentity reserves the personal tag name and slug for each other.
func ValidPersonalTagIdentity(name, slug string) bool {
	return (TagSlugFromName(name) == PersonalChatTagSlug) == (slug == PersonalChatTagSlug)
}

// Tag is an entry in a company's chat tag catalog, with optional chat assignment metadata.
type Tag struct {
	ID        int64     `json:"id" db:"id"`
	CompanyID int64     `json:"company_id" db:"company_id"`
	Name      string    `json:"name" db:"name"`
	Slug      string    `json:"slug" db:"slug"`
	Color     TagColor  `json:"color" db:"color"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
	Source    TagSource `json:"source,omitempty" db:"-"`
	State     TagState  `json:"state,omitempty" db:"-"`
}

// IsConfirmedPersonal distinguishes a manually confirmed personal chat from an AI suggestion.
func (t Tag) IsConfirmedPersonal() bool {
	return t.Slug == PersonalChatTagSlug && t.Source == TagSourceManual && t.State == TagStateActive
}

// TagPatch contains the editable catalog fields. A tag keeps its slug on rename.
type TagPatch struct {
	Name  *string   `json:"name,omitempty"`
	Color *TagColor `json:"color,omitempty"`
}
