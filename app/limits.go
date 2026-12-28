package main

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

var errInvalidLimitTime = errors.New("invalid 5-hour window time")

const (
	limitFiveHourDuration = 5 * time.Hour

	settingWeeklyDay     = "ag_weekly_day"
	settingWeeklyTime    = "ag_weekly_time"
	settingFiveHourStart = "ag_5h_started_at"
	settingLimitProvider = "limit_provider"
	settingLimitWinHours = "limit_window_hours"
)

func (s *Store) limitWindowHours() int {
	if raw, ok := s.getSetting(settingLimitWinHours); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 1 && n <= 72 {
			return n
		}
	}
	return int(limitFiveHourDuration / time.Hour)
}

func (s *Store) limitWindowDuration() time.Duration {
	return time.Duration(s.limitWindowHours()) * time.Hour
}

func (s *Store) limitProvider() string {
	if raw, ok := s.getSetting(settingLimitProvider); ok {
		if p := strings.TrimSpace(raw); p != "" {
			return p
		}
	}
	return "AI Quota"
}

// LimitEvent is one entry in the reset-schedule history (starts, clears,
// weekly schedule changes). It is a scheduler log, not usage metering.
type LimitEvent struct {
	ID      int64  `json:"id"`
	Kind    string `json:"kind"`   // five_hour, weekly
	Action  string `json:"action"` // start, clear, schedule
	At      string `json:"at"`     // RFC3339
	ResetAt string `json:"reset_at,omitempty"`
	Note    string `json:"note,omitempty"`
}

// LimitsState is the computed AI quota reset schedule at a point in time.
// Countdowns are derived from the saved anchors, never from live usage polling.
type LimitsState struct {
	Provider    string `json:"provider"`
	WindowHours int    `json:"window_hours"`

	WeeklyConfigured   bool   `json:"weekly_configured"`
	WeeklyDay          int    `json:"weekly_day"` // 1=Mon .. 7=Sun (ISO)
	WeeklyTime         string `json:"weekly_time,omitempty"`
	WeeklyPrevResetAt  string `json:"weekly_prev_reset_at,omitempty"`
	WeeklyResetAt      string `json:"weekly_reset_at,omitempty"`
	WeeklyRemainingSec int64  `json:"weekly_remaining_sec"`

	FiveHourActive       bool   `json:"five_hour_active"`
	FiveHourExpired      bool   `json:"five_hour_expired"`
	FiveHourStartedAt    string `json:"five_hour_started_at,omitempty"`
	FiveHourResetAt      string `json:"five_hour_reset_at,omitempty"`
	FiveHourRemainingSec int64  `json:"five_hour_remaining_sec"`

	ServerNow string       `json:"server_now"`
	Events    []LimitEvent `json:"events,omitempty"`
}

func parseWeeklySchedule(day int, hhmm string) (int, int, error) {
	if day < 1 || day > 7 {
		return 0, 0, fmt.Errorf("day must be 1 (Mon) through 7 (Sun)")
	}
	hhmm = strings.TrimSpace(hhmm)
	if len(hhmm) != 5 {
		return 0, 0, fmt.Errorf("time must be HH:MM")
	}
	t, err := time.Parse("15:04", hhmm)
	if err != nil {
		return 0, 0, fmt.Errorf("time must be HH:MM")
	}
	return t.Hour(), t.Minute(), nil
}

// weeklyWindow returns the most recent reset (<= now) and the next reset
// (> now) for a weekly schedule anchored to an ISO weekday (1=Mon..7=Sun)
// and local wall-clock hour:minute in now's location.
func weeklyWindow(now time.Time, dayISO, hour, minute int) (prev, next time.Time) {
	wd := int(now.Weekday())
	if wd == 0 {
		wd = 7
	}
	monday := now.AddDate(0, 0, -(wd - 1))
	y, m, d := monday.Date()
	candidate := time.Date(y, m, d+dayISO-1, hour, minute, 0, 0, now.Location())
	if !candidate.After(now) {
		return candidate, candidate.AddDate(0, 0, 7)
	}
	return candidate.AddDate(0, 0, -7), candidate
}

func weeklyDayName(day int) string {
	names := []string{"", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}
	if day < 1 || day > 7 {
		return ""
	}
	return names[day]
}

func (s *Store) getLimits(now time.Time, withEvents bool) (LimitsState, error) {
	winDur := s.limitWindowDuration()
	st := LimitsState{
		Provider:    s.limitProvider(),
		WindowHours: int(winDur / time.Hour),
		ServerNow:   now.Format(time.RFC3339),
	}

	dayRaw, okDay := s.getSetting(settingWeeklyDay)
	timeRaw, okTime := s.getSetting(settingWeeklyTime)
	if okDay && okTime {
		day, err := strconv.Atoi(strings.TrimSpace(dayRaw))
		if err == nil {
			if h, m, perr := parseWeeklySchedule(day, timeRaw); perr == nil {
				prev, next := weeklyWindow(now, day, h, m)
				st.WeeklyConfigured = true
				st.WeeklyDay = day
				st.WeeklyTime = fmt.Sprintf("%02d:%02d", h, m)
				st.WeeklyPrevResetAt = prev.Format(time.RFC3339)
				st.WeeklyResetAt = next.Format(time.RFC3339)
				if rem := next.Sub(now).Seconds(); rem > 0 {
					st.WeeklyRemainingSec = int64(math.Ceil(rem))
				}
			}
		}
	}

	if raw, ok := s.getSetting(settingFiveHourStart); ok {
		if started, err := time.Parse(time.RFC3339, strings.TrimSpace(raw)); err == nil {
			reset := started.Add(winDur)
			st.FiveHourStartedAt = started.Format(time.RFC3339)
			st.FiveHourResetAt = reset.Format(time.RFC3339)
			if reset.After(now) {
				st.FiveHourActive = true
				rem := reset.Sub(now).Seconds()
				if rem < 1 {
					rem = 1
				}
				st.FiveHourRemainingSec = int64(math.Ceil(rem))
			} else {
				st.FiveHourExpired = true
			}
		}
	}

	if withEvents {
		events, err := s.listLimitEvents(50)
		if err != nil {
			return st, err
		}
		st.Events = events
	}
	return st, nil
}

func (s *Store) logLimitEvent(kind, action, at, resetAt, note string) error {
	if _, err := s.db.Exec(
		`INSERT INTO limit_events (kind, action, at, reset_at, note) VALUES (?, ?, ?, ?, ?)`,
		kind, action, at, resetAt, note,
	); err != nil {
		return err
	}
	_, _ = s.db.Exec(`DELETE FROM limit_events WHERE id NOT IN (SELECT id FROM limit_events ORDER BY id DESC LIMIT 200)`)
	return nil
}

func (s *Store) listLimitEvents(limit int) ([]LimitEvent, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(
		`SELECT id, kind, action, at, reset_at, note FROM limit_events ORDER BY id DESC LIMIT ?`, limit,
	)
	if err != nil {
		return []LimitEvent{}, err
	}
	defer rows.Close()
	out := []LimitEvent{}
	for rows.Next() {
		var ev LimitEvent
		if err := rows.Scan(&ev.ID, &ev.Kind, &ev.Action, &ev.At, &ev.ResetAt, &ev.Note); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// startFiveHour anchors a fresh session reset window at now.
func (s *Store) startFiveHour(now time.Time) (LimitsState, error) {
	now = now.Truncate(time.Second)
	winHours := s.limitWindowHours()
	winDur := time.Duration(winHours) * time.Hour
	at := now.Format(time.RFC3339)
	reset := now.Add(winDur).Format(time.RFC3339)
	if err := s.setSetting(settingFiveHourStart, at); err != nil {
		return LimitsState{}, err
	}
	if err := s.logLimitEvent("five_hour", "start", at, reset, fmt.Sprintf("%d-hour window started", winHours)); err != nil {
		return LimitsState{}, err
	}
	return s.getLimits(now, true)
}

// setFiveHourManual anchors the rolling window at a user-supplied start time.
func (s *Store) setFiveHourManual(startedAt, now time.Time) (LimitsState, error) {
	startedAt = startedAt.Truncate(time.Second)
	now = now.Truncate(time.Second)
	winHours := s.limitWindowHours()
	winDur := time.Duration(winHours) * time.Hour
	reset := startedAt.Add(winDur)
	if startedAt.After(now.Add(time.Minute)) {
		return LimitsState{}, fmt.Errorf("%w: started time cannot be in the future", errInvalidLimitTime)
	}
	if !reset.After(now) {
		return LimitsState{}, fmt.Errorf("%w: that %d-hour window has already ended", errInvalidLimitTime, winHours)
	}
	at := startedAt.Format(time.RFC3339)
	resetAt := reset.Format(time.RFC3339)
	if err := s.setSetting(settingFiveHourStart, at); err != nil {
		return LimitsState{}, err
	}
	note := "Manual anchor set · started " + startedAt.Format("Mon 15:04")
	if err := s.logLimitEvent("five_hour", "manual", now.Format(time.RFC3339), resetAt, note); err != nil {
		return LimitsState{}, err
	}
	return s.getLimits(now, true)
}

func (s *Store) setLimitConfig(provider string, windowHours int, now time.Time) (LimitsState, error) {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		provider = "AI Quota"
	}
	if len(provider) > 40 {
		provider = provider[:40]
	}
	if windowHours < 1 || windowHours > 72 {
		return LimitsState{}, fmt.Errorf("window_hours must be between 1 and 72")
	}
	if err := s.setSetting(settingLimitProvider, provider); err != nil {
		return LimitsState{}, err
	}
	if err := s.setSetting(settingLimitWinHours, strconv.Itoa(windowHours)); err != nil {
		return LimitsState{}, err
	}
	note := fmt.Sprintf("Tracker set to %s (%dh window)", provider, windowHours)
	if err := s.logLimitEvent("config", "config", now.Truncate(time.Second).Format(time.RFC3339), "", note); err != nil {
		return LimitsState{}, err
	}
	return s.getLimits(now, true)
}

func (s *Store) clearFiveHour(now time.Time) (LimitsState, error) {
	now = now.Truncate(time.Second)
	if _, err := s.db.Exec(`DELETE FROM settings WHERE key = ?`, settingFiveHourStart); err != nil {
		return LimitsState{}, err
	}
	if err := s.logLimitEvent("five_hour", "clear", now.Format(time.RFC3339), "", "5-hour window cleared"); err != nil {
		return LimitsState{}, err
	}
	return s.getLimits(now, true)
}

func (s *Store) setWeeklySchedule(day int, hhmm string, now time.Time) (LimitsState, error) {
	h, m, err := parseWeeklySchedule(day, hhmm)
	if err != nil {
		return LimitsState{}, err
	}
	now = now.Truncate(time.Second)
	norm := fmt.Sprintf("%02d:%02d", h, m)
	if err := s.setSetting(settingWeeklyDay, strconv.Itoa(day)); err != nil {
		return LimitsState{}, err
	}
	if err := s.setSetting(settingWeeklyTime, norm); err != nil {
		return LimitsState{}, err
	}
	_, next := weeklyWindow(now, day, h, m)
	note := weeklyDayName(day) + " " + norm + " (repeats weekly)"
	if err := s.logLimitEvent("weekly", "schedule", now.Format(time.RFC3339), next.Format(time.RFC3339), note); err != nil {
		return LimitsState{}, err
	}
	return s.getLimits(now, true)
}
