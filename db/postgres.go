package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"time"

	_ "github.com/lib/pq"
)

type Store struct {
	db *sql.DB
}

type CheckRecord struct {
	URL        string
	StatusCode int
	LatencyMs  int64
	IsUp       bool
	ErrMsg     string
	CheckedAt  time.Time
}

type DailySummary struct {
	URL          string
	TotalChecks  int
	UpChecks     int
	AvgLatencyMs float64
	LastError    string
}

func Connect(ctx context.Context, dbHost, dbName, dbPort, secretARN string) (*Store, error) {
	creds, err := fetchCredentials(ctx, secretARN)
	if err != nil {
		return nil, fmt.Errorf("Couldn't fetch RDS credentials: %w", err)
	}

	sslMode := os.Getenv("DB_SSLMODE")
	if sslMode == "" {
		sslMode = "require"
	}

	dsn := &url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(creds.Username, creds.Password),
		Host:     net.JoinHostPort(dbHost, dbPort),
		Path:     dbName,
		RawQuery: fmt.Sprintf("sslmode=%s", sslMode),
	}

	db, err := sql.Open("postgres", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("error connecting to the database: %w", err)
	}

	db.SetMaxOpenConns(10)
	db.SetConnMaxIdleTime(5 * time.Minute)

	err = db.PingContext(ctx)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("error pinging the database: %w", err)
	}

	// Create the uptime_checks table if it doesn't exist
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS uptime_checks (
		id BIGSERIAL PRIMARY KEY,
		url TEXT NOT NULL,
		status_code INT NOT NULL,
		latency_ms BIGINT NOT NULL,
		is_up BOOLEAN NOT NULL,
		err_msg TEXT NOT NULL,
		checked_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	)`)

	if err != nil {
		db.Close()
		return nil, fmt.Errorf("error creating the uptime_checks table: %w", err)
	}

	// Create the report_state table if it doesn't exist
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS report_state (
		report_name TEXT PRIMARY KEY,
		last_sent_at TIMESTAMPTZ NOT NULL
	)`)

	if err != nil {
		db.Close()
		return nil, fmt.Errorf("error creating the report_state table: %w", err)
	}

	// Create the index for the uptime_checks table if it doesn't exist
	// to find matching rows for the daily report without having to scan the whole table
	_, err = db.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS idx_uptime_checks_url_checked_at ON uptime_checks (url, checked_at DESC)")
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("error creating an index for the uptime_checks table: %w", err)
	}

	return &Store{db: db}, nil
}

func (s *Store) InsertResults(ctx context.Context, records []CheckRecord) error {
	if len(records) == 0 {
		return nil
	}

	// Start a transaction
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("errors starting a transaction in postgres: %w", err)
	}

	// Undo the partial batch is insert fails
	defer tx.Rollback()

	// Prepare the statement inside the transaction
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO uptime_checks (url, status_code, latency_ms, is_up, err_msg, checked_at) VALUES ($1, $2, $3, $4, $5, $6)")
	if err != nil {
		return fmt.Errorf("errors preparing the statement inside the transaction: %w", err)
	}

	defer stmt.Close()

	for _, r := range records {
		_, err = stmt.ExecContext(
			ctx,
			r.URL,
			r.StatusCode,
			r.LatencyMs,
			r.IsUp,
			r.ErrMsg,
			r.CheckedAt,
		)

		if err != nil {
			return fmt.Errorf("error adding a record to the database: %w", err)
		}
	}

	// Commit the transaction
	err = tx.Commit()
	if err != nil {
		return fmt.Errorf("errors commiting the transaction: %w", err)
	}

	return nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) GetDailySummary(ctx context.Context) ([]DailySummary, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT
			url,
			COUNT(*) AS total_checks,
			COUNT(*) FILTER (WHERE is_up) AS up_checks,
			COALESCE(AVG(latency_ms), 0) AS avg_latency_ms,
			COALESCE(MAX(err_msg) FILTER (WHERE NOT is_up), '') AS last_error
		FROM uptime_checks
		WHERE checked_at >= NOW() - INTERVAL '24 hours'
		GROUP BY url
		ORDER BY url;
	`)

	if err != nil {
		return nil, fmt.Errorf("error pulling data for the daily report: %w", err)
	}

	defer rows.Close()

	var summaries []DailySummary
	for rows.Next() {
		var item DailySummary
		err = rows.Scan(&item.URL, &item.TotalChecks, &item.UpChecks, &item.AvgLatencyMs, &item.LastError)

		if err != nil {
			return nil, fmt.Errorf("error scanning a daily report row: %w", err)
		}

		summaries = append(summaries, item)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error processing the rows for the daily report: %w", err)
	}

	return summaries, nil
}

func (s *Store) GetLastSentAt(ctx context.Context) (time.Time, error) {
	var lastSent time.Time

	err := s.db.QueryRowContext(ctx,
		`SELECT last_sent_at FROM report_state WHERE report_name = 'daily_report'`,
	).Scan(&lastSent)

	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}

	if err != nil {
		return time.Time{}, fmt.Errorf("error getting last_sent_at: %w", err)
	}
	return lastSent, nil
}

func (s *Store) UpdateLastSentAt(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO report_state (report_name, last_sent_at)
		VALUES ('daily_report', NOW())
		ON CONFLICT (report_name) DO UPDATE SET last_sent_at = NOW()
	`)
	if err != nil {
		return fmt.Errorf("error updating last_sent_at: %w", err)
	}
	return nil
}

func (s *Store) PruneOldRows(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM uptime_checks WHERE checked_at < NOW() - INTERVAL '30 days'`)
	if err != nil {
		return fmt.Errorf("error pruning old uptime_checks rows: %w", err)
	}
	return nil
}
