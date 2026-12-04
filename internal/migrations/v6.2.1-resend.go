package migrations

import (
	"log"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/stuffbin"
)

// V6_2_1_Resend adds the settings of the Resend bounce webhook to a v6.2.0 database. Its version
// sorts after v6.2.0 and before any later release, whose migrations still run.
func V6_2_1_Resend(db *sqlx.DB, fs stuffbin.FileSystem, ko *koanf.Koanf, lo *log.Logger) error {
	_, err := db.Exec(`INSERT INTO settings (key, value) VALUES('bounce.resend', '{"enabled": false, "key": ""}') ON CONFLICT DO NOTHING;`)
	return err
}
