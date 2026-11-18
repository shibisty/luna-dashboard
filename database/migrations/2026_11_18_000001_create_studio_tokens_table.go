package migrations

import (
	"context"

	ormstore "migration-orm"
	"orm/schema"
)

// Tokens of the editors a developer signed in to the dashboard (luna-studio).
func init() {
	register(ormstore.Migration{
		Name: "2026_11_18_000001_create_studio_tokens_table",
		Up: func(ctx context.Context, db *ormstore.DB) error {
			return db.Schema.Create(ctx, "studio_tokens", func(t *schema.Blueprint) {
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
			})
		},
		Down: func(ctx context.Context, db *ormstore.DB) error {
			return db.Schema.DropIfExists(ctx, "studio_tokens")
		},
	})
}
