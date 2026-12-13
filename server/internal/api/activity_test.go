package api_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/activity"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/api"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

func TestActivityOnlyDecoratesCachedReads(t *testing.T) {
	s := activity.New("", "", nil)
	now := time.Now().UTC()
	end := now.Add(4 * time.Hour)
	e := entry("Claude", 1, 10, nil)
	e.Data.Buckets[0].ResetsAt = &end
	s.Observe(t.Context(), e.Data, now.Add(-time.Minute))
	e.Data.FetchStatus = &usage.FetchStatus{FetchedAt: now.Format(time.RFC3339Nano)}
	e.Data.Buckets[0].Utilization = 90
	s.Observe(t.Context(), e.Data, now)
	cache := newFakeCache(e)
	handler := api.NewHandler(api.Options{Cache: cache, Activity: s})
	for _, path := range []string{"/api/v1/usage", "/api/v1/usage/Claude"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assertStatus(t, rec, 200)
		for _, key := range []string{`"usage_events"`, `"history"`, `"quota_low"`, `"warning_level"`} {
			if !strings.Contains(rec.Body.String(), key) {
				t.Fatal(path, key)
			}
		}
	}
	if cache.refetches != 0 || e.Data.Buckets[0].History != nil || e.Data.Events != nil {
		t.Fatal("read modified the cache")
	}
}
