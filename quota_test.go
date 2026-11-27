package main

import (
	"encoding/xml"
	"os"
	"strings"
	"testing"
	"time"
)

// quotaTestPanel is a weekly window at 70% used: 40% two days ago, 60% a day
// ago... then 68% an hour ago and 70% now, burning 2%/h.
func quotaTestPanel(now int64) burnChartPanel {
	return burnChartPanel{
		Provider: "Claude", Known: true, Now: now, Accent: claudeChartAccent,
		UsedPct: 70, RecentRate: 2.0 / 3600, RateKnown: true,
		PeriodKnown: true, ResetAt: now + 3*86400, WindowSecs: int64(weekSecs),
		Trend: 0.6, TrendKnown: true,
		Samples: []histSample{
			{T: now - 2*86400, V: 40},
			{T: now - 86400 - 60, V: 60},
			{T: now - 3600 - 60, V: 68},
			{T: now, V: 70},
		},
	}
}

func TestQuotaReadingSplitsSpendByRecency(t *testing.T) {
	now := time.Date(2026, 6, 25, 12, 0, 0, 0, time.Local).Unix()
	r := quotaReadingFrom("7d", quotaTestPanel(now), 9*60, 21*60)
	if r.left() != 30 {
		t.Fatalf("left %v, want 30", r.left())
	}
	if r.Hour < 1.9 || r.Hour > 2.1 {
		t.Fatalf("last hour %v, want ~2", r.Hour)
	}
	if r.Day < 9.9 || r.Day > 10.1 {
		t.Fatalf("last 24h %v, want ~10", r.Day)
	}
	if r.NextHour != 2 {
		t.Fatalf("next hour %v, want 2", r.NextHour)
	}
	// 12:00 with a 09:00–21:00 day: 9h today + 3h tomorrow morning = 12h.
	if r.DayWork != 12*3600 || r.NextDay < 23.9 || r.NextDay > 24.1 {
		t.Fatalf("next 24h %v over %vs, want 24%% over 12h of work", r.NextDay, r.DayWork)
	}
}

func TestQuotaSpentSinceAResetIsTheWholeWindow(t *testing.T) {
	now := int64(1_000_000)
	samples := []histSample{{T: now - 7200, V: 90}, {T: now - 1800, V: 1}, {T: now, V: 5}}
	if got := windowSpentSince(samples, 5, now-3600); got != 5 {
		t.Fatalf("spent since before the reset %v, want all 5", got)
	}
}

func TestQuotaBarsDrawSegmentsProjectionsAndTips(t *testing.T) {
	now := time.Date(2026, 6, 25, 12, 0, 0, 0, time.Local).Unix()
	left := quotaReadingFrom("7d", quotaTestPanel(now), 9*60, 21*60)
	right := quotaReading{Provider: "Codex", Accent: codexChartAccent}
	svg, h, tips := renderQuotaBars(left, right)
	if p := os.Getenv("QUOTA_SVG"); p != "" {
		_ = os.WriteFile(p, svg, 0o644)
	}
	if err := xml.Unmarshal(svg, new(struct{})); err != nil {
		t.Fatalf("not valid SVG: %v", err)
	}
	out := string(svg)
	if h != quotaBarHeight() {
		t.Fatalf("height %v", h)
	}
	for _, want := range []string{
		`data-quota-left="30%"`, `data-quota-left="—"`,
		`data-quota-seg="earlier"`, `data-quota-seg="day"`, `data-quota-seg="hour"`, `data-quota-seg="left"`,
		`data-quota-next="1h"`, `data-quota-next="24h"`,
		`data-quota-tick="1h"`, `data-quota-tick="24h"`, `data-quota-tick="2d" data-quota-over="true"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %s", want)
		}
	}
	// Number, hour, day, earlier, next 1h, 24h and 2d (which already runs past
	// what is left, so nothing further and no rest) — plus the unknown side's
	// number and bar.
	// Running out is the one label that never yields to a nearer one.
	if !strings.Contains(out, `>2d ✕</text>`) {
		t.Fatal("the run-out label should always be drawn")
	}
	if len(tips) != 9 {
		t.Fatalf("want 9 hover regions, got %d", len(tips))
	}
	if tips[len(tips)-1].Text != "Codex: no data yet" {
		t.Fatalf("unknown side tooltip %q", tips[len(tips)-1].Text)
	}
	for _, tip := range tips {
		if tip.W <= 0 || tip.H <= 0 || tip.X < 0 || tip.Y < 0 || tip.X+tip.W > pairedChartWidth+0.01 || tip.Y+tip.H > h+0.01 {
			t.Fatalf("tip outside the image: %+v", tip)
		}
	}
	if !strings.Contains(tips[0].Text, "next: 1h 2.0% · 24h 24% · 2d 48% · 3½d 90% · 7d 168%") {
		t.Fatalf("summary should state both projections: %q", tips[0].Text)
	}
}

func TestQuotaProjectionPastWhatIsLeftIsFlagged(t *testing.T) {
	now := time.Date(2026, 6, 25, 12, 0, 0, 0, time.Local).Unix()
	p := quotaTestPanel(now)
	p.RecentRate = 10.0 / 3600 // 120% over 12 working hours, 30% left
	r := quotaReadingFrom("7d", p, 9*60, 21*60)
	svg, _, tips := renderQuotaBars(r, quotaReading{Provider: "Codex"})
	if !strings.Contains(string(svg), `data-quota-tick="24h" data-quota-over="true"`) {
		t.Fatal("a 24h projection past the end should be flagged")
	}
	if !strings.Contains(tips[0].Text, "Runs out after 3h00m of use") {
		t.Fatalf("tooltip should say when it runs out: %q", tips[0].Text)
	}
}

// Left sits on the left and is solid; spent sits on the right, faded and
// newest first; each stretch is coloured by the speed it went at.
func TestQuotaBarPutsLeftFirstAndColoursBySpeed(t *testing.T) {
	now := time.Date(2026, 6, 25, 12, 0, 0, 0, time.Local).Unix()
	r := quotaReadingFrom("7d", quotaTestPanel(now), 9*60, 21*60)
	if r.HourRatio <= 0 || r.DayRatio <= 0 || !r.RatioKnown {
		t.Fatalf("speeds should be measured: %+v", r)
	}
	svg, _, _ := renderQuotaBars(r, quotaReading{Provider: "Codex"})
	out := string(svg)
	order := []string{`data-quota-seg="left"`, `data-quota-seg="hour"`, `data-quota-seg="day"`, `data-quota-seg="earlier"`}
	last := -1
	for _, seg := range order {
		i := strings.Index(out, seg)
		if i < last {
			t.Fatalf("%s out of order", seg)
		}
		last = i
	}
	for _, want := range []string{
		`data-quota-seg="left" data-quota-pct="30.00" x="74.00"`, // starts at the bar's left edge
		`fill="` + svgRGB(burnColor(r.HourRatio)) + `" fill-opacity="0.38"`,
		`fill="` + svgRGB(burnColor(r.DayRatio)) + `" fill-opacity="0.38"`,
		`fill="` + svgRGB(burnColor(r.Ratio)) + `" fill-opacity="0.90"`,
		`data-quota-next="1h" stroke="` + svgRGB(trendColor(0.6)) + `"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %s", want)
		}
	}
}

// At a slow speed every horizon fits in what is left: five ticks, nearest
// first, none flagged, and the window's reset noted when a mark lies past it.
func TestQuotaBarMarksEveryHorizonWhenTheyFit(t *testing.T) {
	now := time.Date(2026, 6, 25, 12, 0, 0, 0, time.Local).Unix()
	p := quotaTestPanel(now)
	p.RecentRate = 0.2 / 3600
	r := quotaReadingFrom("7d", p, 9*60, 21*60)
	svg, _, tips := renderQuotaBars(r, quotaReading{Provider: "Codex"})
	out := string(svg)
	last := -1
	for _, h := range []string{"1h", "24h", "2d", "3½d", "7d"} {
		want := `data-quota-tick="` + h + `" data-quota-over="false"`
		i := strings.Index(out, want)
		if i < 0 || i < last {
			t.Fatalf("missing or out of order: %s", want)
		}
		last = i
	}
	if !strings.Contains(tips[0].Text, "resets before the 3½d mark") {
		t.Fatalf("a 3-day reset should be noted against the 3½d mark: %q", tips[0].Text)
	}
}
