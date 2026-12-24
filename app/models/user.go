// Package models holds the application's models.
package models

import (
	"time"

	"orm"
)

// User is a registered user.
type User struct {
	orm.BaseModel
	Name     string `db:"name"`
	Email    string `db:"email"`
	Password string `db:"password"` // a passwordhash hash, never the password
	// IsAdmin lets the account sign Luna Admin (the desktop app) in and use
	// /admin/v1: every developer and project of the dashboard.
	IsAdmin bool `db:"is_admin"`
	// BlockedAt is set while an administrator has blocked the account: it
	// cannot sign in and its applications' API keys are refused.
	BlockedAt     *time.Time `db:"blocked_at"`
	BlockedReason string     `db:"blocked_reason"`
	LastLoginAt   *time.Time `db:"last_login_at"`
	orm.Timestamps
}

// Blocked reports whether an administrator has blocked the account.
func (u *User) Blocked() bool { return u.BlockedAt != nil }

// TableName implements orm.Model.
func (User) TableName() string { return "users" }
