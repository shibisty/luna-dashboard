package models

import (
	"time"

	"orm"
)

// StudioToken lets a desktop or local editor (luna-studio) act for a
// developer: their applications' sites and files, nothing else. The token
// is shown once to the studio; only its SHA-256 is kept.
type StudioToken struct {
	orm.BaseModel
	PublicID   string     `db:"public_id"` // uuid, for the list and revoking
	UserID     int64      `db:"user_id"`
	Name       string     `db:"name"`   // what the studio called itself: "Luna Studio (laptop)"
	Client     string     `db:"client"` // where it was sent: http://localhost:5174, luna-studio:
	Hash       string     `db:"hash"`
	LastUsedAt *time.Time `db:"last_used_at"`
	ExpiresAt  time.Time  `db:"expires_at"`
	RevokedAt  *time.Time `db:"revoked_at"`
	orm.Timestamps
}

// TableName implements orm.Model.
func (StudioToken) TableName() string { return "studio_tokens" }

// Active reports whether the token still works at t.
func (k *StudioToken) Active(t time.Time) bool { return k.RevokedAt == nil && t.Before(k.ExpiresAt) }
