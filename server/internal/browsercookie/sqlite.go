// Package browsercookie reads disposable snapshots of local browser databases.
package browsercookie

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

const maxSnapshotBytes int64 = 256 << 20

var ErrTooLarge = errors.New("SQLite snapshot exceeds 256 MiB")

func Snapshot(ctx context.Context, path string, query func(*sql.DB) error) (err error) {
	dir, err := os.MkdirTemp("", "headroom-cookie-")
	if err != nil {
		return fmt.Errorf("create snapshot: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	var total int64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		info, statErr := os.Stat(path + suffix)
		if suffix != "" && errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return fmt.Errorf("stat snapshot: %w", statErr)
		}
		if total+info.Size() > maxSnapshotBytes {
			return ErrTooLarge
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		copied, copyErr := copyBoundedFile(ctx, path+suffix, filepath.Join(dir, "cookies.sqlite")+suffix, maxSnapshotBytes-total)
		if copyErr != nil {
			return copyErr
		}
		total += copied
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "cookies.sqlite"))
	if err != nil {
		return fmt.Errorf("open snapshot: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	db.SetMaxOpenConns(1)
	return query(db)
}

func copyBoundedFile(ctx context.Context, srcPath, dstPath string, remaining int64) (int64, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return 0, fmt.Errorf("read snapshot: %w", err)
	}
	defer src.Close()
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, fmt.Errorf("write snapshot: %w", err)
	}
	defer dst.Close()
	buf := make([]byte, 64<<10)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			if written+int64(n) > remaining {
				return written, ErrTooLarge
			}
			if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
				return written, fmt.Errorf("write snapshot: %w", writeErr)
			}
			written += int64(n)
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return written, fmt.Errorf("read snapshot: %w", readErr)
		}
	}
	if err := dst.Close(); err != nil {
		return written, fmt.Errorf("write snapshot: %w", err)
	}
	return written, nil
}

func readOnlySQLiteURI(path string) string {
	slash := filepath.ToSlash(path)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	return (&url.URL{Scheme: "file", Path: slash}).String() + "?mode=ro"
}

func AppToken(ctx context.Context, path string) (token string, err error) {
	db, err := sql.Open("sqlite", readOnlySQLiteURI(path))
	if err == nil {
		db.SetMaxOpenConns(1)
		err = db.QueryRowContext(ctx, `SELECT value FROM ItemTable WHERE key = 'cursorAuth/accessToken'`).Scan(&token)
		err = errors.Join(err, db.Close())
		if err == nil || errors.Is(err, sql.ErrNoRows) {
			return token, err
		}
	}
	err = Snapshot(ctx, path, func(db *sql.DB) error {
		return db.QueryRowContext(ctx, `SELECT value FROM ItemTable WHERE key = 'cursorAuth/accessToken'`).Scan(&token)
	})
	return token, err
}
