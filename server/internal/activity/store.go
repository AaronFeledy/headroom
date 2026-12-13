// Package activity derives read-only trends and notification decisions from completed polls.
package activity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/credstore"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

const (
	maxRows   = 32
	maxBytes  = 2 << 20
	maxEvents = 24
)

type state struct {
	Schema int
	Rows   map[string]*row
}

type Store struct {
	dir         string
	logger      *slog.Logger
	hook        string
	run         clirun.Runner
	write       sync.Mutex
	mu          sync.RWMutex
	state       state
	epochs      map[string]string
	lastHook    map[string]time.Time
	writeFailed bool
}

func New(dir, hook string, logger *slog.Logger) *Store {
	s := &Store{dir: dir, logger: logger, hook: hook, run: clirun.Run, epochs: map[string]string{}, lastHook: map[string]time.Time{}}
	s.state = state{Schema: 1, Rows: map[string]*row{}}
	return s
}

func scope(d usage.UsageData) string {
	id := d.ProviderAccountID
	if id == "" && d.RateLimitResetCredits != nil && d.RateLimitResetCredits.AccountFingerprint != nil {
		id = *d.RateLimitResetCredits.AccountFingerprint
	}
	return rowHash(d.RowKey(), id)
}

func rowHash(key, id string) string {
	hash := sha256.Sum256([]byte("headroom-activity-v1\x00" + key + "\x00" + id))
	return hex.EncodeToString(hash[:])
}

var eventID = regexp.MustCompile(`^[0-9]{19}-[0-9]{2}$`)

func load(path string) (state, error) {
	var st state
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return state{Schema: 1, Rows: map[string]*row{}}, nil
	}
	if err != nil {
		return st, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || len(data) > maxBytes || json.Unmarshal(data, &st) != nil || st.Schema != 1 || st.Rows == nil || len(st.Rows) > maxRows {
		return state{}, errors.New("invalid activity store")
	}
	for key, r := range st.Rows {
		if _, err := hex.DecodeString(key); len(key) != 64 || err != nil || r == nil || len(r.Meters) > usage.MaxBuckets || len(r.Recent) > maxEvents {
			return state{}, errors.New("invalid activity row")
		}
		for _, e := range r.Recent {
			if !eventID.MatchString(e.ID) || !meterID.MatchString(e.Kind) || e.Meter != "" && !meterID.MatchString(e.Meter) {
				return state{}, errors.New("invalid activity event")
			}
		}
		for id, m := range r.Meters {
			if !meterID.MatchString(id) || m == nil || m.Level < 0 || m.Level > 3 || len(m.Points) > maxPoints {
				return state{}, errors.New("invalid activity meter")
			}
			previous := float64(m.Start) - 1
			for _, point := range m.Points {
				if point[0] <= previous || point[0] >= float64(m.End) || point[1] < 0 || point[1] > 100 {
					return state{}, errors.New("invalid activity point")
				}
				previous = point[0]
			}
		}
	}
	return st, nil
}

func (s *Store) Observe(ctx context.Context, d usage.UsageData, at time.Time) {
	if d.AccountPresence == usage.PresenceAbsent || at.IsZero() || ctx.Err() != nil {
		return
	}
	s.write.Lock()
	events := s.commit(ctx, d, at.UTC())
	s.write.Unlock()
	if len(events) > 0 && s.hook != "" {
		s.deliver(ctx, d, at, events)
	}
}

func (s *Store) commit(ctx context.Context, d usage.UsageData, at time.Time) []usage.Event {
	if !filepath.IsAbs(s.dir) {
		s.advance(s.state, d, at)
		return nil
	}
	path := filepath.Join(s.dir, "activity.json")
	bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var events []usage.Event
	advanced := false
	err := s.update(bounded, path, func(disk state) {
		events = s.advance(disk, d, at)
		advanced = true
	})
	if err == nil {
		s.writeFailed = false
		return events
	}
	if !s.writeFailed && s.logger != nil {
		s.logger.Warn("Usage history could not be saved. Check the activity directory.")
	}
	s.writeFailed = true
	if !advanced {
		s.advance(s.state, d, at)
	}
	return nil
}

func (s *Store) update(ctx context.Context, path string, apply func(state)) error {
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	lock, err := credstore.LockFile(ctx, path+".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	disk, err := load(path)
	if err != nil {
		return err
	}
	if s.writeFailed {
		for key, r := range s.state.Rows {
			if other := disk.Rows[key]; other == nil || r.At.After(other.At) {
				disk.Rows[key] = r
			}
		}
	}
	apply(disk)
	data, err := json.Marshal(disk)
	if err != nil {
		return err
	}
	if len(data) > maxBytes {
		return errors.New("activity store too large")
	}
	return credstore.WriteFileAtomically(path, data, 0600)
}

func (s *Store) advance(st state, d usage.UsageData, at time.Time) []usage.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := scope(d)
	// Failed fetches may have no account ID. Availability follows the row,
	// while meter samples and balances stay bound to their account.
	source := rowHash(d.RowKey(), "")
	var previous *row
	for _, candidate := range st.Rows {
		if candidate.Source == source && (previous == nil || candidate.At.After(previous.At)) {
			previous = candidate
		}
	}
	r := st.Rows[key]
	if previous != nil && !previous.At.Before(at) {
		s.state = st
		return nil
	}
	if d.ProviderAccountID == "" && d.CredentialEpoch != nil {
		// Epochs are process-local. Never persist a token-derived value.
		if prev := s.epochs[key]; prev != "" && prev != *d.CredentialEpoch {
			r = nil
		}
		s.epochs[key] = *d.CredentialEpoch
	}
	if r == nil {
		r = &row{Source: source}
		st.Rows[key] = r
	}
	events := r.observe(d, at, previous)
	r.Recent = append(r.Recent, events...)
	if len(r.Recent) > maxEvents {
		r.Recent = slices.Clone(r.Recent[len(r.Recent)-maxEvents:])
	}
	for k, v := range st.Rows {
		if at.Sub(v.At) > 35*24*time.Hour {
			delete(st.Rows, k)
			delete(s.epochs, k)
		}
	}
	for len(st.Rows) > maxRows {
		oldest := ""
		for k, v := range st.Rows {
			if k != key && (oldest == "" || v.At.Before(st.Rows[oldest].At)) {
				oldest = k
			}
		}
		delete(st.Rows, oldest)
		delete(s.epochs, oldest)
	}
	s.state = st
	return events
}

// Attach takes an immutable snapshot. An HTTP request never advances state or runs a hook.
func (s *Store) Attach(d *usage.UsageData) {
	if s == nil {
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var events []usage.Event
	d.Events = &events
	key := scope(*d)
	r := s.state.Rows[key]
	if r == nil || d.FetchStatus == nil || d.FetchStatus.FetchedAt != r.At.Format(time.RFC3339Nano) {
		return
	}
	if d.CredentialEpoch != nil && d.ProviderAccountID == "" && s.epochs[key] != *d.CredentialEpoch {
		return
	}
	events = append([]usage.Event{}, r.Recent...)
	if r.Failed || d.Error != nil {
		return
	}
	d.Buckets = slices.Clone(d.Buckets)
	for i := range d.Buckets {
		b := &d.Buckets[i]
		if m := r.Meters[b.ID]; m != nil && percent(*b) && m.current(*b, r.At.Unix()) {
			level := m.Level
			b.WarningLevel = &level
			b.History = m.history()
			if b.History != nil {
				b.History.Points = slices.Clone(m.Points)
			}
		}
	}
}

func (m *meter) current(b usage.Bucket, at int64) bool {
	if b.ResetsAt == nil {
		return m.End == 0
	}
	return sameBoundary(m.End, b.ResetsAt.Unix()) && m.End > at && m.Start <= at
}
