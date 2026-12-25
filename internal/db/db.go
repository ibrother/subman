package db

import (
	"cmp"
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	// Register pure-Go modernc.org/sqlite database/sql driver.
	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

type Store struct {
	db     *sql.DB // single-conn writer (writes, transactions, migrations)
	readDB *sql.DB // multi-conn WAL reader (pure SELECT queries)
}

func Open(dbPath string) (*Store, error) {
	if dbPath != ":memory:" && !strings.HasPrefix(dbPath, "file:") {
		dir := filepath.Dir(dbPath)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return nil, fmt.Errorf("create db dir: %w", err)
			}
		}
	}

	fileBacked := dbPath != ":memory:" && !strings.Contains(dbPath, ":memory:")
	dsn := dbPath
	if fileBacked && !strings.Contains(dsn, "?") {
		dsn += "?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-32768)&_pragma=mmap_size(268435456)"
	}

	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Single connection eliminates SQLITE_BUSY write contention while easily serving this workload.
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA temp_store=MEMORY;",
		"PRAGMA cache_size=-32768;",
	}
	if fileBacked {
		pragmas = append(pragmas, "PRAGMA mmap_size=268435456;")
	}
	initCtx := context.Background()
	for _, p := range pragmas {
		if _, err := sqlDB.ExecContext(initCtx, p); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("exec pragma %q: %w", p, err)
		}
	}

	store := &Store{db: sqlDB, readDB: sqlDB}
	if err := store.migrate(initCtx); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	if fileBacked && !strings.HasPrefix(dbPath, "file:") {
		chmodSQLiteFiles(dbPath)
	}

	// For file-backed SQLite in WAL mode, open a dedicated multi-connection read-only pool
	// so concurrent readers never queue behind the single writer connection.
	if fileBacked {
		sep := "?"
		if strings.Contains(dbPath, "?") {
			sep = "&"
		}
		readDSN := dbPath + sep + "_pragma=query_only(ON)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-8192)&_pragma=mmap_size(268435456)"
		readDB, err := sql.Open("sqlite", readDSN)
		if err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("open sqlite reader: %w", err)
		}
		readConns := min(max(runtime.NumCPU(), 4), 16)
		readDB.SetMaxOpenConns(readConns)
		readDB.SetMaxIdleConns(min(4, readConns))
		readDB.SetConnMaxIdleTime(5 * time.Minute)
		if err := readDB.PingContext(initCtx); err != nil {
			_ = readDB.Close()
			_ = sqlDB.Close()
			return nil, fmt.Errorf("ping sqlite reader: %w", err)
		}
		store.readDB = readDB
		if !strings.HasPrefix(dbPath, "file:") {
			chmodSQLiteFiles(dbPath)
		}
	}

	return store, nil
}

func chmodSQLiteFiles(dbPath string) {
	for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		_ = os.Chmod(p, 0o600)
	}
}

func (s *Store) Close() error {
	var readErr error
	if s.readDB != nil && s.readDB != s.db {
		readErr = s.readDB.Close()
	}
	writeErr := s.db.Close()
	if writeErr != nil {
		return writeErr
	}
	return readErr
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version TEXT PRIMARY KEY,
		applied_at TEXT NOT NULL
	);`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return fmt.Errorf("read migrations dir: %w", err)
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return cmp.Compare(a.Name(), b.Name()) })

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		version := e.Name()
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM schema_migrations WHERE version = ?`, version).Scan(&exists); err != nil {
			return fmt.Errorf("check migration %s: %w", version, err)
		}
		if exists > 0 {
			continue
		}

		sqlBytes, err := migrationFS.ReadFile("migrations/" + version)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", version, err)
		}

		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin migration %s: %w", version, err)
		}
		if _, err := tx.ExecContext(ctx, string(sqlBytes)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply migration %s: %w", version, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, version, nowRFC3339()); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration %s: %w", version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %s: %w", version, err)
		}
	}
	return nil
}

func (s *Store) EnsureDefaultServer(ctx context.Context, grpcAddr string) error {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM servers`).Scan(&count); err != nil {
		return err
	}
	if count > 0 || strings.TrimSpace(grpcAddr) == "" {
		return nil
	}
	now := nowRFC3339()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO servers (name, grpc_addr, enabled, created_at, updated_at) VALUES (?, ?, 1, ?, ?)`,
		"local", strings.TrimSpace(grpcAddr), now, now,
	)
	return err
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func parseTimePtr(s sql.NullString) *time.Time {
	if !s.Valid || s.String == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, s.String)
	if err != nil {
		return nil
	}
	return &t
}

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
