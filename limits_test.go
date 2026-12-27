package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

func TestWeeklyWindow(t *testing.T) {
	loc := time.FixedZone("WIB", 7*3600)
	cases := []struct {
		name string
		now  time.Time
		day  int
		hour int
		min  int
		prev time.Time
		next time.Time
	}{
		{
			name: "monday before reset is due",
			now:  time.Date(2026, 12, 21, 6, 0, 0, 0, loc),
			day:  1, hour: 7, min: 0,
			prev: time.Date(2026, 12, 14, 7, 0, 0, 0, loc),
			next: time.Date(2026, 12, 21, 7, 0, 0, 0, loc),
		},
		{
			name: "monday after reset rolled to next week",
			now:  time.Date(2026, 12, 21, 8, 0, 0, 0, loc),
			day:  1, hour: 7, min: 0,
			prev: time.Date(2026, 12, 21, 7, 0, 0, 0, loc),
			next: time.Date(2026, 12, 28, 7, 0, 0, 0, loc),
		},
		{
			name: "thursday looking at friday reset",
			now:  time.Date(2026, 12, 24, 12, 0, 0, 0, loc),
			day:  5, hour: 9, min: 0,
			prev: time.Date(2026, 12, 18, 9, 0, 0, 0, loc),
			next: time.Date(2026, 12, 25, 9, 0, 0, 0, loc),
		},
		{
			name: "thursday looking at monday reset",
			now:  time.Date(2026, 12, 24, 12, 0, 0, 0, loc),
			day:  1, hour: 7, min: 0,
			prev: time.Date(2026, 12, 21, 7, 0, 0, 0, loc),
			next: time.Date(2026, 12, 28, 7, 0, 0, 0, loc),
		},
		{
			name: "sunday before sunday reset",
			now:  time.Date(2026, 12, 27, 6, 0, 0, 0, loc),
			day:  7, hour: 7, min: 0,
			prev: time.Date(2026, 12, 20, 7, 0, 0, 0, loc),
			next: time.Date(2026, 12, 27, 7, 0, 0, 0, loc),
		},
		{
			name: "sunday after sunday reset crosses year",
			now:  time.Date(2026, 12, 27, 23, 0, 0, 0, loc),
			day:  7, hour: 7, min: 0,
			prev: time.Date(2026, 12, 27, 7, 0, 0, 0, loc),
			next: time.Date(2027, 1, 3, 7, 0, 0, 0, loc),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prev, next := weeklyWindow(tc.now, tc.day, tc.hour, tc.min)
			if !prev.Equal(tc.prev) {
				t.Fatalf("prev = %s, want %s", prev, tc.prev)
			}
			if !next.Equal(tc.next) {
				t.Fatalf("next = %s, want %s", next, tc.next)
			}
			if !next.After(tc.now) || prev.After(tc.now) {
				t.Fatalf("window must straddle now: prev=%s now=%s next=%s", prev, tc.now, next)
			}
			if !prev.AddDate(0, 0, 7).Equal(next) {
				t.Fatalf("prev+7d = %s, want next %s", prev.AddDate(0, 0, 7), next)
			}
		})
	}
}

func TestFiveHourWindowLifecycle(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "portal.db"))
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer store.Close()

	t0 := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	st, err := store.startFiveHour(t0)
	if err != nil {
		t.Fatalf("startFiveHour: %v", err)
	}
	if !st.FiveHourActive || st.FiveHourExpired {
		t.Fatalf("expected active window, got active=%v expired=%v", st.FiveHourActive, st.FiveHourExpired)
	}
	if st.FiveHourRemainingSec != 18000 {
		t.Fatalf("remaining = %d, want 18000", st.FiveHourRemainingSec)
	}

	st, err = store.getLimits(t0.Add(4*time.Hour+59*time.Minute), false)
	if err != nil {
		t.Fatalf("getLimits: %v", err)
	}
	if !st.FiveHourActive || st.FiveHourRemainingSec != 60 {
		t.Fatalf("want active with 60s left, got active=%v remaining=%d", st.FiveHourActive, st.FiveHourRemainingSec)
	}

	st, err = store.getLimits(t0.Add(5*time.Hour), false)
	if err != nil {
		t.Fatalf("getLimits: %v", err)
	}
	if st.FiveHourActive || !st.FiveHourExpired || st.FiveHourRemainingSec != 0 {
		t.Fatalf("want expired window, got active=%v expired=%v remaining=%d", st.FiveHourActive, st.FiveHourExpired, st.FiveHourRemainingSec)
	}

	st, err = store.clearFiveHour(t0.Add(5 * time.Hour))
	if err != nil {
		t.Fatalf("clearFiveHour: %v", err)
	}
	if st.FiveHourActive || st.FiveHourExpired || st.FiveHourStartedAt != "" || st.FiveHourResetAt != "" {
		t.Fatalf("want fully cleared window, got %+v", st)
	}
}

func TestWeeklyScheduleStore(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "portal.db"))
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer store.Close()

	loc := time.FixedZone("WIB", 7*3600)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, loc) // Thursday

	if _, err := store.setWeeklySchedule(0, "07:00", now); err == nil {
		t.Fatal("expected invalid day to fail")
	}
	if _, err := store.setWeeklySchedule(8, "07:00", now); err == nil {
		t.Fatal("expected day 8 to fail")
	}
	if _, err := store.setWeeklySchedule(1, "7:00", now); err == nil {
		t.Fatal("expected unpadded time to fail")
	}
	if _, err := store.setWeeklySchedule(1, "25:00", now); err == nil {
		t.Fatal("expected invalid hour to fail")
	}

	st, err := store.setWeeklySchedule(5, "09:30", now) // Friday 09:30
	if err != nil {
		t.Fatalf("setWeeklySchedule: %v", err)
	}
	if !st.WeeklyConfigured || st.WeeklyDay != 5 || st.WeeklyTime != "09:30" {
		t.Fatalf("unexpected weekly state: %+v", st)
	}
	wantNext := time.Date(2026, 12, 25, 9, 30, 0, 0, loc)
	if got, _ := time.Parse(time.RFC3339, st.WeeklyResetAt); !got.Equal(wantNext) {
		t.Fatalf("next reset = %s, want %s", got, wantNext)
	}
	if st.WeeklyRemainingSec != int64((21*time.Hour+30*time.Minute)/time.Second) {
		t.Fatalf("remaining = %d, want %d", st.WeeklyRemainingSec, int64((21*time.Hour+30*time.Minute)/time.Second))
	}
	events, err := store.listLimitEvents(10)
	if err != nil || len(events) != 1 || events[0].Kind != "weekly" || events[0].Action != "schedule" {
		t.Fatalf("unexpected events: %+v err=%v", events, err)
	}

	// Persistence across a fresh store handle on the same database file.
	dbPath := store.dbPath
	_ = store.Close()
	store2, err := openStore(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer store2.Close()
	st2, err := store2.getLimits(now, false)
	if err != nil {
		t.Fatalf("getLimits reopened: %v", err)
	}
	if !st2.WeeklyConfigured || st2.WeeklyDay != 5 || st2.WeeklyTime != "09:30" {
		t.Fatalf("schedule did not persist: %+v", st2)
	}
}

func TestLimitsAPIScheduler(t *testing.T) {
	_, h := newTestServer(t, "secret")

	if rec := doJSON(h, http.MethodGet, "/api/limits", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth limits = %d, want 401", rec.Code)
	}
	cookie := loginCookie(t, h, "secret")

	rec := doJSON(h, http.MethodGet, "/api/limits", nil, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("get limits = %d: %s", rec.Code, rec.Body.String())
	}
	var st LimitsState
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode limits: %v", err)
	}
	if st.WeeklyConfigured || st.FiveHourActive || st.FiveHourExpired {
		t.Fatalf("fresh state should be empty: %+v", st)
	}
	if st.ServerNow == "" {
		t.Fatal("server_now missing")
	}

	// Validation
	if r := doJSON(h, http.MethodPut, "/api/limits/weekly", map[string]any{"day": 0, "time": "07:00"}, cookie); r.Code != http.StatusBadRequest {
		t.Fatalf("bad day = %d, want 400", r.Code)
	}
	if r := doJSON(h, http.MethodPut, "/api/limits/weekly", map[string]any{"day": 1, "time": "25:99"}, cookie); r.Code != http.StatusBadRequest {
		t.Fatalf("bad time = %d, want 400", r.Code)
	}
	if r := doJSON(h, http.MethodPost, "/api/limits/five-hour", map[string]string{"action": "nope"}, cookie); r.Code != http.StatusBadRequest {
		t.Fatalf("bad action = %d, want 400", r.Code)
	}

	// Save weekly schedule
	rec = doJSON(h, http.MethodPut, "/api/limits/weekly", map[string]any{"day": 1, "time": "07:00"}, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("put weekly = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode weekly: %v", err)
	}
	if !st.WeeklyConfigured || st.WeeklyDay != 1 || st.WeeklyTime != "07:00" {
		t.Fatalf("weekly not saved: %+v", st)
	}
	resetAt, err := time.Parse(time.RFC3339, st.WeeklyResetAt)
	if err != nil {
		t.Fatalf("parse weekly reset: %v", err)
	}
	if !resetAt.After(time.Now()) || st.WeeklyRemainingSec <= 0 || st.WeeklyRemainingSec > 7*86400 {
		t.Fatalf("weekly reset not in the next 7 days: %+v", st)
	}

	// Start 5-hour window
	rec = doJSON(h, http.MethodPost, "/api/limits/five-hour", map[string]string{"action": "start"}, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("start 5h = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode start: %v", err)
	}
	if !st.FiveHourActive || st.FiveHourRemainingSec <= 0 || st.FiveHourRemainingSec > 18000 {
		t.Fatalf("5h window not active: %+v", st)
	}
	started, _ := time.Parse(time.RFC3339, st.FiveHourStartedAt)
	reset, _ := time.Parse(time.RFC3339, st.FiveHourResetAt)
	if reset.Sub(started) != 5*time.Hour {
		t.Fatalf("window length = %s, want 5h", reset.Sub(started))
	}

	// History and overview include the scheduler state
	rec = doJSON(h, http.MethodGet, "/api/limits", nil, cookie)
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode limits 2: %v", err)
	}
	if len(st.Events) < 2 || st.Events[0].Action != "start" || st.Events[1].Action != "schedule" {
		t.Fatalf("unexpected history: %+v", st.Events)
	}
	rec = doJSON(h, http.MethodGet, "/api/overview", nil, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("overview = %d", rec.Code)
	}
	var ov map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if _, ok := ov["limits"]; !ok {
		t.Fatal("overview missing limits")
	}

	// Clear 5-hour window
	rec = doJSON(h, http.MethodPost, "/api/limits/five-hour", map[string]string{"action": "clear"}, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear 5h = %d: %s", rec.Code, rec.Body.String())
	}
	var cleared LimitsState
	if err := json.Unmarshal(rec.Body.Bytes(), &cleared); err != nil {
		t.Fatalf("decode clear: %v", err)
	}
	if cleared.FiveHourActive || cleared.FiveHourExpired || cleared.FiveHourStartedAt != "" || cleared.FiveHourResetAt != "" {
		t.Fatalf("5h window not cleared: %+v", cleared)
	}
	if len(cleared.Events) == 0 || cleared.Events[0].Action != "clear" || cleared.Events[0].ResetAt != "" {
		t.Fatalf("unexpected clear event: %+v", cleared.Events)
	}

	// Export includes scheduler data
	rec = doJSON(h, http.MethodGet, "/api/export", nil, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("export = %d", rec.Code)
	}
	var exp map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &exp); err != nil {
		t.Fatalf("decode export: %v", err)
	}
	if _, ok := exp["limits"]; !ok {
		t.Fatal("export missing limits")
	}
	if _, ok := exp["limit_events"]; !ok {
		t.Fatal("export missing limit_events")
	}
}

func TestLimitFiveHourManualSet(t *testing.T) {
	_, h := newTestServer(t, "secret")
	cookie := loginCookie(t, h, "secret")

	// Set from a remembered start time 2 hours ago -> ~3 hours left.
	twoHoursAgo := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
	rec := doJSON(h, http.MethodPost, "/api/limits/five-hour", map[string]any{
		"action":     "set",
		"started_at": twoHoursAgo,
	}, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("manual set by started_at = %d: %s", rec.Code, rec.Body.String())
	}
	var st LimitsState
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !st.FiveHourActive || st.FiveHourRemainingSec < 10790 || st.FiveHourRemainingSec > 10805 {
		t.Fatalf("expected ~3h left, got active=%v remaining=%d", st.FiveHourActive, st.FiveHourRemainingSec)
	}
	if len(st.Events) == 0 || st.Events[0].Action != "manual" || st.Events[0].Kind != "five_hour" {
		t.Fatalf("expected manual history event, got %+v", st.Events)
	}

	// Set from time left (60 minutes) -> start derived as reset - 5h, ~4 hours ago.
	rec = doJSON(h, http.MethodPost, "/api/limits/five-hour", map[string]any{
		"action":            "set",
		"remaining_seconds": 3600,
	}, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("manual set by remaining_seconds = %d: %s", rec.Code, rec.Body.String())
	}
	var byLeft LimitsState
	if err := json.Unmarshal(rec.Body.Bytes(), &byLeft); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !byLeft.FiveHourActive || byLeft.FiveHourRemainingSec < 3590 || byLeft.FiveHourRemainingSec > 3600 {
		t.Fatalf("expected ~1h left, got active=%v remaining=%d", byLeft.FiveHourActive, byLeft.FiveHourRemainingSec)
	}
	started, _ := time.Parse(time.RFC3339, byLeft.FiveHourStartedAt)
	reset, _ := time.Parse(time.RFC3339, byLeft.FiveHourResetAt)
	if reset.Sub(started) != 5*time.Hour {
		t.Fatalf("window = %s, want 5h", reset.Sub(started))
	}
	if d := time.Since(started); d < 4*time.Hour-time.Minute || d > 4*time.Hour+time.Minute {
		t.Fatalf("derived start = %s ago, want ~4h", d)
	}

	// Invalid inputs
	bad := []map[string]any{
		{"action": "set"},
		{"action": "set", "started_at": "not-a-time"},
		{"action": "set", "started_at": time.Now().UTC().Add(10 * time.Minute).Format(time.RFC3339)},
		{"action": "set", "started_at": time.Now().UTC().Add(-6 * time.Hour).Format(time.RFC3339)},
		{"action": "set", "remaining_seconds": 0},
		{"action": "set", "remaining_seconds": 18001},
	}
	for _, body := range bad {
		r := doJSON(h, http.MethodPost, "/api/limits/five-hour", body, cookie)
		if r.Code != http.StatusBadRequest {
			t.Fatalf("body %v = %d, want 400 (%s)", body, r.Code, r.Body.String())
		}
	}
}
