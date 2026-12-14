package domain

import "time"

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

// Tag is an entry in a company's chat tag catalog.
type Tag struct {
	ID        int64     `json:"id" db:"id"`
	CompanyID int64     `json:"company_id" db:"company_id"`
	Name      string    `json:"name" db:"name"`
	Slug      string    `json:"slug" db:"slug"`
	Color     TagColor  `json:"color" db:"color"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
}

// TagPatch contains the editable catalog fields. A tag keeps its slug on rename.
type TagPatch struct {
	Name  *string   `json:"name,omitempty"`
	Color *TagColor `json:"color,omitempty"`
}
