package repository

import (
	"testing"
	"time"
)

func TestMonthlyLeaderboardPeriodHelpers(t *testing.T) {
	cur := CurrentMonthKeyUTC()
	if !monthKeyRe.MatchString(cur) {
		t.Fatalf("CurrentMonthKeyUTC() = %q; expected YYYY-MM format", cur)
	}

	if got := NormalizeMonthParam(""); got != cur {
		t.Errorf("NormalizeMonthParam(\"\") = %q; want %q", got, cur)
	}
	if got := NormalizeMonthParam("current"); got != cur {
		t.Errorf("NormalizeMonthParam(\"current\") = %q; want %q", got, cur)
	}
	if got := NormalizeMonthParam("all"); got != "all" {
		t.Errorf("NormalizeMonthParam(\"all\") = %q; want \"all\"", got)
	}
	if got := NormalizeMonthParam("all_time"); got != "all" {
		t.Errorf("NormalizeMonthParam(\"all_time\") = %q; want \"all\"", got)
	}
	if got := NormalizeMonthParam("2026-10"); got != "2026-10" {
		t.Errorf("NormalizeMonthParam(\"2026-10\") = %q; want \"2026-10\"", got)
	}
	if got := NormalizeMonthParam("invalid-month"); got != cur {
		t.Errorf("NormalizeMonthParam(\"invalid-month\") = %q; want fallback %q", got, cur)
	}

	if prev := PreviousMonthKeyUTC("2026-01"); prev != "2025-12" {
		t.Errorf("PreviousMonthKeyUTC(\"2026-01\") = %q; want \"2025-12\"", prev)
	}
	if prev := PreviousMonthKeyUTC("2026-12"); prev != "2026-11" {
		t.Errorf("PreviousMonthKeyUTC(\"2026-12\") = %q; want \"2026-11\"", prev)
	}

	nextStart := NextMonthStartUTC("2026-12")
	expected := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	if !nextStart.Equal(expected) {
		t.Errorf("NextMonthStartUTC(\"2026-12\") = %v; want %v", nextStart, expected)
	}
}

func TestDefaultNotificationPrefs(t *testing.T) {
	p := DefaultUserNotificationPrefs(12345)
	if p.UserID != 12345 {
		t.Fatalf("expected user_id 12345, got %d", p.UserID)
	}
	if !p.CreditEarnedEnabled || !p.CreditExpiryEnabled || !p.LeaderboardEnabled || !p.RankOvertakeEnabled || !p.MonthlyRecapEnabled || !p.MilestoneEnabled {
		t.Errorf("expected all notification toggles enabled by default, got %+v", p)
	}
}
