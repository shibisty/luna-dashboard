package models

import (
	"time"

	"orm"
)

// AdminToken lets Luna Admin (the desktop app) act for an administrator
// on /admin/v1. The token is shown once to the app; only its SHA-256 is
// kept.
type AdminToken struct {
	orm.BaseModel
	PublicID   string     `db:"public_id"`
	UserID     int64      `db:"user_id"`
	Name       string     `db:"name"`   // what the app called itself: "Luna Admin (desktop-p4r)"
	Client     string     `db:"client"` // where the code was sent: http://127.0.0.1:53124
	Hash       string     `db:"hash"`
	LastUsedAt *time.Time `db:"last_used_at"`
	ExpiresAt  time.Time  `db:"expires_at"`
	RevokedAt  *time.Time `db:"revoked_at"`
	orm.Timestamps
}

// TableName implements orm.Model.
func (AdminToken) TableName() string { return "admin_tokens" }

// Active reports whether the token still works at t.
func (k *AdminToken) Active(t time.Time) bool { return k.RevokedAt == nil && t.Before(k.ExpiresAt) }
