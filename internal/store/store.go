package store

import (
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

type DB struct {
	db *sql.DB
}

type Subscription struct {
	AniListID int
	Plan      string
	Active    bool
	ExpiresAt time.Time
	LivePixID string
	CreatedAt time.Time
}

func New(dsn string) (*DB, error) {
	if dsn == "" {
		dsn = "stardf_vip.db"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping db: %w", err)
	}
	return &DB{db: db}, nil
}

func (d *DB) Close() error {
	return d.db.Close()
}

func (d *DB) Migrate() error {
	_, err := d.db.Exec(`
		CREATE TABLE IF NOT EXISTS subscriptions (
			anilist_id  INTEGER PRIMARY KEY,
			plan        TEXT    NOT NULL DEFAULT 'vip_monthly',
			active      INTEGER NOT NULL DEFAULT 0,
			expires_at  DATETIME,
			livepix_id  TEXT,
			created_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at  DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
	`)
	return err
}

func (d *DB) Upsert(sub Subscription) error {
	_, err := d.db.Exec(`
		INSERT INTO subscriptions (anilist_id, plan, active, expires_at, livepix_id, updated_at)
		VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(anilist_id) DO UPDATE SET
			plan       = excluded.plan,
			active     = excluded.active,
			expires_at = excluded.expires_at,
			livepix_id = excluded.livepix_id,
			updated_at = CURRENT_TIMESTAMP
	`, sub.AniListID, sub.Plan, sub.Active, sub.ExpiresAt, sub.LivePixID)
	return err
}

func (d *DB) Get(anilistID int) (*Subscription, error) {
	row := d.db.QueryRow(`
		SELECT anilist_id, plan, active, expires_at, livepix_id, created_at
		FROM subscriptions WHERE anilist_id = ?
	`, anilistID)

	var s Subscription
	if err := row.Scan(&s.AniListID, &s.Plan, &s.Active, &s.ExpiresAt, &s.LivePixID, &s.CreatedAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}

	// Auto-expire
	if s.Active && !s.ExpiresAt.IsZero() && time.Now().After(s.ExpiresAt) {
		s.Active = false
		_ = d.Upsert(s)
	}

	return &s, nil
}
