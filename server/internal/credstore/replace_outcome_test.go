package credstore

import (
	"errors"
	"os"
	"testing"
)

const (
	spentOutcomeBytes = `{"access":"old","refresh":"old-r"}`
	savedOutcomeBytes = `{"access":"new","refresh":"new-r"}`
	thirdOutcomeBytes = `{"access":"third","refresh":"third-r"}`
)

func Test_ReplaceOutcome_refresh_keeps_a_current_successor_after_a_cleanup_error(t *testing.T) {
	checkRefreshOutcomeAfterCleanup(t, false)
}

func Test_ReplaceOutcome_refresh_adopts_an_intervening_rotation_after_a_cleanup_error(t *testing.T) {
	checkRefreshOutcomeAfterCleanup(t, true)
}

func checkRefreshOutcomeAfterCleanup(t *testing.T, rotate bool) {
	t.Helper()
	path := writeCommitCreds(t, spentOutcomeBytes)
	renames := 0
	replaceCommitVars(t, func(tmp, target string) error {
		if err := replaceExisting(tmp, target); err != nil {
			return err
		}
		renames++
		return failOutcomeCleanup(t, path, rotate)
	}, true)
	assertRefreshOutcomeAfterCleanup(t, path, rotate)
	if renames != 1 {
		t.Fatalf("renames=%d, want one", renames)
	}
}

func failOutcomeCleanup(t *testing.T, path string, rotate bool) error {
	t.Helper()
	if rotate {
		if err := os.WriteFile(path, []byte(thirdOutcomeBytes), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return errors.New("injected cleanup error after rename")
}

func assertRefreshOutcomeAfterCleanup(t *testing.T, path string, rotate bool) {
	t.Helper()
	exchanges, edits, warnings := 0, 0, 0
	codec := commitTokenCodec(t, &edits)
	// Only the final on-disk fallback warns. A successful retry must not.
	codec.Warn = func(error) { warnings++ }
	_, got, err := RefreshTokens(t.Context(), path, TokenPair{Access: "old", Refresh: "old-r"},
		codec, func([]byte) (commitTokenDoc, error) {
			exchanges++
			return commitTokenDoc{Access: "new", Refresh: "new-r"}, nil
		})
	want, wantBytes := Saved, savedOutcomeBytes
	if rotate {
		want, wantBytes = Adopted, thirdOutcomeBytes
	}
	if bytes := readCommitCreds(t, path); got != want || err != nil || exchanges != 1 || warnings != 0 || bytes != wantBytes {
		t.Fatalf("outcome=%v want=%v err=%v exchanges=%d fallback warnings=%d file=%q", got, want, err, exchanges, warnings, bytes)
	}
}
