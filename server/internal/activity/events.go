package activity

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

const hour = 3600

var meterID = regexp.MustCompile(`^[a-z][a-z0-9_]{0,79}$`)

type meter struct {
	Start, End         int64
	Used               float64
	Level              int
	Points             [][2]float64 `json:",omitempty"`
	UnusedLead         int
	Depleted, Restored bool
}

type row struct {
	Source     string
	At         time.Time
	Failed     bool
	Balance    *int64
	Expiry     int64
	ExpiryLead int
	Meters     map[string]*meter
	Recent     []usage.Event
}

func percent(b usage.Bucket) bool {
	if !meterID.MatchString(b.ID) || b.Utilization < 0 || b.Utilization > 100 || math.IsNaN(b.Utilization) {
		return false
	}
	if b.Measurement != "" {
		return b.Measurement == usage.MeasurementPercent
	}
	return !(b.ID == "on_demand" && b.Utilization == 0 && b.StatusText != nil && *b.StatusText != "" && !strings.Contains(*b.StatusText, " / "))
}

func (r *row) observe(d usage.UsageData, now time.Time, previous *row) []usage.Event {
	at := now.Unix()
	var events []usage.Event
	add := func(e usage.Event) {
		e.ID = fmt.Sprintf("%019d-%02d", now.UnixNano(), len(events))
		events = append(events, e)
	}
	failed := d.Error != nil || d.NeedsReauth || d.FetchStatus != nil && d.FetchStatus.FailureKind != nil
	if previous != nil && previous.Failed != failed {
		kind := "provider_recovered"
		if failed {
			kind = "provider_unavailable"
		}
		add(usage.Event{Kind: kind})
	}
	r.At, r.Failed = now, failed
	if failed {
		return events
	}
	if credits := d.RateLimitResetCredits; credits != nil {
		count := credits.AvailableCount
		if r.Balance != nil && *r.Balance != count {
			add(usage.Event{Kind: "banked_changed", Previous: *r.Balance, Count: count})
		}
		r.Balance = &count
	}
	expiry := nextExpiry(d, now)
	r.Recent = slices.DeleteFunc(r.Recent, func(e usage.Event) bool {
		return e.Kind == "banked_expiring" && !sameBoundary(e.Boundary, expiry)
	})
	if expiry > 0 {
		if !sameBoundary(r.Expiry, expiry) {
			r.Expiry, r.ExpiryLead = expiry, 0
		}
		if lead := takeLead(r.Expiry-at, &r.ExpiryLead); lead > 0 {
			add(usage.Event{Kind: "banked_expiring", Boundary: r.Expiry, LeadHours: lead})
		}
	}

	provider := d.ProviderType
	if provider == "" {
		provider = d.ProviderName
	}
	meters := map[string]*meter{}
	for _, b := range d.Buckets {
		if !percent(b) || len(meters) >= usage.MaxBuckets {
			continue
		}
		start, end := window(provider, b)
		if end != 0 && (at >= end || at < start) {
			continue
		}
		prior := r.Meters[b.ID]
		m := prior
		if m == nil || !sameBoundary(m.End, end) || m.End != 0 && at >= m.End {
			m = &meter{Start: start, End: end}
		}
		meters[b.ID] = m
		m.observeMeter(provider, b, prior, at, add)
	}
	// A cached expired window or an omitted idle session can precede the
	// replacement reading. Preserve its boundary for restoration and dedup.
	for id, m := range r.Meters {
		if len(meters) < usage.MaxBuckets && meters[id] == nil && m.End > at-hour {
			meters[id] = m
		}
	}
	r.Meters = meters
	return events
}

func (m *meter) observeMeter(provider string, b usage.Bucket, prior *meter, at int64, add func(usage.Event)) {
	used := b.Utilization
	group := provider == "Antigravity"
	session := (b.ID == "session" || group && strings.HasPrefix(b.ID, "session_")) && m.Start > 0 && m.End-m.Start <= 24*hour
	weekly := b.ID == "weekly" || group && strings.HasPrefix(b.ID, "weekly_")
	restored := session && prior != nil && prior.Depleted && !prior.Restored && used < 99.5 && at <= prior.End+hour
	early := prior != nil && prior.Used > 0 && used == 0 && at < prior.End-15*60
	if restored {
		prior.Restored = true
		add(usage.Event{Kind: "session_restored", Meter: b.ID, Boundary: prior.End})
	} else if early || prior != nil && m != prior && prior.End > 0 && at >= prior.End {
		add(usage.Event{Kind: "quota_reset", Meter: b.ID, Boundary: prior.End, Early: early})
	}
	oldLevel, oldUsed := m.Level, m.Used
	if early {
		m.Points = nil
		oldLevel = 0
	}
	m.Used = used
	m.Level = level(used, at, m.Start, m.End, oldLevel)
	if m.Start > 0 && m.Start <= at && at < m.End {
		m.record(at, used)
	}
	switch {
	case session && used >= 100 && !m.Depleted:
		m.Depleted = true
		add(usage.Event{Kind: "quota_reached", Meter: b.ID, Level: 3, Boundary: m.End})
	case prior == m && used >= 100 && !session && oldUsed < 100:
		add(usage.Event{Kind: "quota_reached", Meter: b.ID, Level: 3, Boundary: m.End})
	case prior == m && m.Level >= 2 && m.Level > oldLevel:
		add(usage.Event{Kind: "quota_low", Meter: b.ID, Level: m.Level, Boundary: m.End})
	}
	if weekly && used <= 75 {
		if lead := takeLead(m.End-at, &m.UnusedLead); lead > 0 {
			add(usage.Event{Kind: "unused_allowance", Meter: b.ID, Boundary: m.End, LeadHours: lead})
		}
	}
}

func sameBoundary(a, b int64) bool { return a == b || a != 0 && b != 0 && a-b >= -60 && a-b <= 60 }

func takeLead(remaining int64, last *int) int {
	if remaining <= 0 || remaining > 24*hour {
		return 0
	}
	lead := 24
	if remaining <= hour {
		lead = 1
	}
	if *last > 0 && *last <= lead {
		return 0
	}
	*last = lead
	return lead
}

func nextExpiry(d usage.UsageData, now time.Time) int64 {
	var soonest int64
	offer := func(t time.Time) {
		if t.After(now) && (soonest == 0 || t.Unix() < soonest) {
			soonest = t.Unix()
		}
	}
	if credits := d.RateLimitResetCredits; credits != nil {
		for _, kind := range credits.Kinds {
			if kind.AvailableCount > 0 && kind.ExpiresAt != nil {
				at, _ := time.Parse(time.RFC3339, *kind.ExpiresAt)
				offer(at)
			}
		}
	}
	if d.UsageDetails != nil {
		if inventory := d.UsageDetails.ResetInventory; inventory != nil && inventory.State == usage.DetailOK {
			for _, w := range inventory.Windows {
				if w.Count > 0 && w.ValidFrom != nil && !w.ValidFrom.After(now) && w.ExpiresAt != nil {
					offer(*w.ExpiresAt)
				}
			}
		}
	}
	return soonest
}
