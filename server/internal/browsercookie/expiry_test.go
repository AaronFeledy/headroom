package browsercookie

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func Test_Firefox_reads_expiry_in_schema_units(t *testing.T) {
	now := time.UnixMilli(1_790_000_000_500)
	for _, schema := range []struct {
		version int
		tick    int64
	}{
		{15, now.Unix()},
		{16, now.UnixMilli()},
		{17, now.UnixMilli()},
	} {
		for _, tt := range []struct {
			name   string
			expiry int64
			status string
			cookie string
		}{
			{"expired", schema.tick - 1, "expired", ""},
			{"live", schema.tick + 1, "signed_in", "WorkosCursorSessionToken=fixture"},
			{"session", 0, "signed_in", "WorkosCursorSessionToken=fixture"},
		} {
			t.Run(fmt.Sprintf("schema_%d/%s", schema.version, tt.name), func(t *testing.T) {
				path, db := databaseFixture(t, fmt.Sprintf(`PRAGMA user_version=%d; CREATE TABLE moz_cookies(host TEXT,name TEXT,value TEXT,expiry INTEGER,lastAccessed INTEGER)`, schema.version))
				if _, err := db.Exec(`INSERT INTO moz_cookies VALUES(?,?,?,?,1)`, ".cursor.com", "WorkosCursorSessionToken", "fixture", tt.expiry); err != nil {
					t.Fatalf("insert fixture failed: %T", err)
				}

				result := Read(context.Background(), Store{Path: path, Engine: Firefox}, cursorQuery, now)

				if result.Status != tt.status || result.Cookie != tt.cookie {
					t.Fatalf("status=%s want=%s cookie_match=%t", result.Status, tt.status, result.Cookie == tt.cookie)
				}
			})
		}
	}
}
