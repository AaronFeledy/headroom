package activity

import (
	"math"
	"strings"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
	"github.com/AaronFeledy/claude-usage-widget/server/meterpolicy"
)

const maxPoints = 48

func window(provider string, b usage.Bucket) (int64, int64) {
	if b.ResetsAt == nil {
		return 0, 0
	}
	end := b.ResetsAt.UTC()
	if start := usage.ValidPeriodStart(b.StartsAt, b.ResetsAt); start != nil {
		return start.Unix(), end.Unix()
	}
	var duration time.Duration
	switch {
	case b.ID == "weekly" || strings.HasPrefix(b.ID, "weekly_"):
		duration = 7 * 24 * time.Hour
	case provider == "Cursor" && (b.ID == "plan" || b.ID == "session" || b.ID == "auto" || b.ID == "api" || b.ID == "on_demand"):
		duration = 30 * 24 * time.Hour
	case provider == "OpenCodeGo" && b.ID == "monthly", provider == "Grok" && (b.ID == "session" || b.ID == "credits" || b.ID == "plan" || b.ID == "on_demand"):
		day := min(end.Day(), time.Date(end.Year(), end.Month(), 0, 0, 0, 0, 0, time.UTC).Day())
		return time.Date(end.Year(), end.Month()-1, day, end.Hour(), end.Minute(), end.Second(), 0, time.UTC).Unix(), end.Unix()
	case b.ID == "session" || strings.HasPrefix(b.ID, "session_"):
		duration = 5 * time.Hour
		if strings.Contains(strings.ToLower(b.Label), "weekly") {
			duration = 7 * 24 * time.Hour
		}
	default:
		return 0, end.Unix()
	}
	return end.Add(-duration).Unix(), end.Unix()
}

// Compact adjacent points in the densest part of the window, retaining the
// first and most recent observations even when polling intervals vary.
func (m *meter) record(at int64, used float64) {
	n := len(m.Points)
	point := [2]float64{float64(at), used}
	if n > 0 && m.Points[n-1][0] == point[0] {
		m.Points[n-1] = point
		return
	}
	m.Points = append(m.Points, point)
	if n < maxPoints {
		return
	}
	drop := 1
	for i := 2; i < n; i++ {
		if m.Points[i+1][0]-m.Points[i-1][0] < m.Points[drop+1][0]-m.Points[drop-1][0] {
			drop = i
		}
	}
	m.Points = append(m.Points[:drop], m.Points[drop+1:]...)
}

func (m *meter) history() *usage.History {
	if len(m.Points) < 2 {
		return nil
	}
	h := &usage.History{Start: m.Start, End: m.End, Points: m.Points}
	first, last := m.Points[0], m.Points[len(m.Points)-1]
	elapsed, burn := last[0]-first[0], last[1]-first[1]
	if len(m.Points) >= 3 && burn > 0 && elapsed >= 600 && last[1] < 100 {
		at := last[0] + math.Ceil(elapsed*(100-last[1])/burn)
		if at < float64(m.End) {
			t := int64(at)
			h.RunOutAt = &t
		}
	}
	return h
}

func level(used float64, at, start, end int64, previous int) int {
	paced := start > 0 && start <= at && at < end
	pressure := 0.0
	if paced {
		pressure = 1 - (100-used)/100*float64(end-start)/float64(end-at)
	}
	return meterpolicy.WarningLevel(used, paced, pressure, previous)
}
