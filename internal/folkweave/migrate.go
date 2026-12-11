package folkweave

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"

	"github.com/airencracken/comfylib/twofactor"
)

const schemaVersion = 12

//go:embed schema_v2.sql
var schemaV2 string

//go:embed schema_v4.sql
var schemaV4 string

//go:embed schema_v5.sql
var schemaV5 string

//go:embed schema_v6.sql
var schemaV6 string

//go:embed schema_v7.sql
var schemaV7 string

//go:embed schema_v8.sql
var schemaV8 string

//go:embed schema_v9.sql
var schemaV9 string

//go:embed schema_v10.sql
var schemaV10 string

//go:embed schema_v11.sql
var schemaV11 string

//go:embed schema_v12.sql
var schemaV12 string

func initializeSchema(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var known bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='schema_version')").Scan(&known); err != nil {
		return err
	}
	count, version := 1, 1
	if known {
		if err := tx.QueryRowContext(ctx, "SELECT count(*),coalesce(min(version),0) FROM schema_version").Scan(&count, &version); err != nil {
			return err
		}
	}
	if count != 1 || version < 1 || version > schemaVersion {
		return errors.New("unsupported Folkweave schema version")
	}
	if version == 1 {
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, schemaV2); err != nil {
			return err
		}
	}
	if version < 3 {
		if err := twofactor.Install(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `CREATE TRIGGER IF NOT EXISTS twofactor_invalidated_login AFTER UPDATE OF password_hash,disabled ON users
WHEN OLD.password_hash IS NOT NEW.password_hash OR OLD.disabled IS NOT NEW.disabled
BEGIN
 DELETE FROM twofactor_challenges WHERE user_id=NEW.id;
 DELETE FROM twofactor_secrets WHERE user_id=NEW.id AND last_step IS NULL;
END;`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DROP TABLE schema_version;
CREATE TABLE schema_version(version INTEGER NOT NULL CHECK(version=3));
INSERT INTO schema_version VALUES(3);`); err != nil {
			return err
		}
	}
	if version < 4 {
		if _, err := tx.ExecContext(ctx, schemaV4); err != nil {
			return err
		}
	}
	if version < 5 {
		if _, err := tx.ExecContext(ctx, schemaV5); err != nil {
			return err
		}
	}
	if version < 6 {
		if _, err := tx.ExecContext(ctx, schemaV6); err != nil {
			return err
		}
	}
	if version < 7 {
		if _, err := tx.ExecContext(ctx, schemaV7); err != nil {
			return err
		}
	}
	if version < 8 {
		if _, err := tx.ExecContext(ctx, schemaV8); err != nil {
			return err
		}
	}
	if version < 9 {
		if _, err := tx.ExecContext(ctx, schemaV9); err != nil {
			return err
		}
	}
	if version < 10 {
		if _, err := tx.ExecContext(ctx, schemaV10); err != nil {
			return err
		}
	}
	if version < 11 {
		if _, err := tx.ExecContext(ctx, schemaV11); err != nil {
			return err
		}
	}
	if version < 12 {
		if _, err := tx.ExecContext(ctx, schemaV12); err != nil {
			return err
		}
	}
	return tx.Commit()
}
