package browsercookie

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func Test_ReadOnlySQLiteURI_normalizes_windows_drive_path(t *testing.T) {
	got := readOnlySQLiteURI("C:/Users/alice/AppData/Roaming/Cursor/User/globalStorage/state.vscdb")
	want := "file:///C:/Users/alice/AppData/Roaming/Cursor/User/globalStorage/state.vscdb?mode=ro"
	if got != want {
		t.Fatalf("readOnlySQLiteURI = %q, want %q", got, want)
	}
	unix := readOnlySQLiteURI("/home/alice/.config/Cursor/User/globalStorage/state.vscdb")
	wantUnix := "file:///home/alice/.config/Cursor/User/globalStorage/state.vscdb?mode=ro"
	if unix != wantUnix {
		t.Fatalf("readOnlySQLiteURI unix = %q, want %q", unix, wantUnix)
	}
}

func Test_Snapshot_streams_database_and_reads_item(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.vscdb")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE ItemTable (key TEXT UNIQUE, value TEXT); INSERT INTO ItemTable VALUES ('cursorAuth/accessToken', 'tok-123');`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatal(err)
	}
	got, err := AppToken(context.Background(), dbPath)
	if err != nil || got != "tok-123" {
		t.Fatalf("AppToken = %q, %v; want tok-123", got, err)
	}
}
