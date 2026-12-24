package models

import (
	"time"

	"orm"
)

// AdminAudit is one thing an administrator did through /admin/v1. Rows
// are only added. The administrator's email is copied, so the entry still
// says who it was after the account is gone.
type AdminAudit struct {
	orm.BaseModel
	AdminID    int64     `db:"admin_id"`
	AdminEmail string    `db:"admin_email"`
	Action     string    `db:"action"`      // developer.block, project.delete, key.revoke…
	TargetType string    `db:"target_type"` // developer, project, key, user
	TargetID   string    `db:"target_id"`
	Target     string    `db:"target"` // a name or an email, for reading the log
	Detail     string    `db:"detail"`
	IP         string    `db:"ip"`
	CreatedAt  time.Time `db:"created_at"`
}

// TableName implements orm.Model.
func (AdminAudit) TableName() string { return "admin_audit" }
