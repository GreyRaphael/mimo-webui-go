package db

import (
	"context"
	"database/sql"
)

// SetSetting upserts a setting value for a user.
func SetSetting(ctx context.Context, db *DB, userID int64, name, value string) error {
	_, err := db.ExecContext(ctx,
		`INSERT INTO settings (user_id, name, value) VALUES (?, ?, ?)
		 ON CONFLICT(user_id, name) DO UPDATE SET value = excluded.value`,
		userID, name, value,
	)
	return err
}

// GetSettings returns all settings for a user as a map.
func GetSettings(ctx context.Context, db *DB, userID int64) (map[string]string, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT name, value FROM settings WHERE user_id = ?`, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[string]string)
	for rows.Next() {
		var name string
		var value sql.NullString
		if err := rows.Scan(&name, &value); err != nil {
			return nil, err
		}
		result[name] = value.String
	}
	return result, rows.Err()
}
