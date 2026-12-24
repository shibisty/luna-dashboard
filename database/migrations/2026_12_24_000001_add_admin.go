package migrations

import (
	"context"

	ormstore "migration-orm"
	"orm/schema"
)

// Administrators (users.is_admin), blocking an account, the tokens of
// Luna Admin (the desktop app over /admin/v1) and what administrators did.
func init() {
	register(ormstore.Migration{
		Name: "2026_12_24_000001_add_admin",
		Up: func(ctx context.Context, db *ormstore.DB) error {
			if err := db.Schema.Table(ctx, "users", func(t *schema.Blueprint) {
				t.Boolean("is_admin").Default(false)
				t.Timestamp("blocked_at").Nullable()
				t.String("blocked_reason", 300).Default("")
				t.Timestamp("last_login_at").Nullable()
			}); err != nil {
				return err
			}
			if err := db.Schema.Create(ctx, "admin_tokens", func(t *schema.Blueprint) {
				t.ID()
				t.UUID("public_id").Unique()
				t.ForeignID("user_id").References("id").On("users").OnDelete("cascade")
				t.String("name", 100)
				t.String("client", 200)
				t.Char("hash", 64).Unique() // hex SHA-256 of the token
				t.Timestamp("last_used_at").Nullable()
				t.Timestamp("expires_at")
				t.Timestamp("revoked_at").Nullable()
				t.Timestamps()
				t.IndexCols("user_id")
			}); err != nil {
				return err
			}
			return db.Schema.Create(ctx, "admin_audit", func(t *schema.Blueprint) {
				t.ID()
				t.BigInteger("admin_id") // no foreign key: the log outlives the account
				t.String("admin_email", 254)
				t.String("action", 60)
				t.String("target_type", 30)
				t.String("target_id", 64)
				t.String("target", 254).Default("")
				t.Text("detail")
				t.String("ip", 64).Default("")
				t.Timestamp("created_at")
				t.IndexCols("created_at")
				t.IndexCols("target_type", "target_id")
			})
		},
		Down: func(ctx context.Context, db *ormstore.DB) error {
			if err := db.Schema.DropIfExists(ctx, "admin_audit"); err != nil {
				return err
			}
			if err := db.Schema.DropIfExists(ctx, "admin_tokens"); err != nil {
				return err
			}
			return db.Schema.Table(ctx, "users", func(t *schema.Blueprint) {
				t.DropColumn("is_admin", "blocked_at", "blocked_reason", "last_login_at")
			})
		},
	})
}
