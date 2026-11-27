package main

import (
	"encoding/xml"
	"fmt"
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
		`data-quota-track="main"`, `data-quota-track="zoom"`, `<g data-quota-bar="zoom">`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %s", want)
		}
	}
	// Running out is a label that never yields to a nearer one.
	if !strings.Contains(out, `>2d ✕</text>`) {
		t.Fatal("the run-out label should always be drawn")
	}
	// Main bar: number, hour, day, earlier, next 1h, 24h and 2d (which already
	// runs past what is left, so nothing further and no rest). Zoomed bar: hour,
	// 1h, 24h, 2d. Plus the unknown side's number and bar.
	if len(tips) != 13 {
		t.Fatalf("want 13 hover regions, got %d", len(tips))
	}
	if tips[len(tips)-1].Text != "Codex: no data yet" {
		t.Fatalf("unknown side tooltip %q", tips[len(tips)-1].Text)
	}
	for _, tip := range tips {
		if tip.W <= 0 || tip.H <= 0 || tip.X < 0 || tip.Y < 0 || tip.X+tip.W > pairedChartWidth+0.01 || tip.Y+tip.H > h+0.01 {
			t.Fatalf("tip outside the image: %+v", tip)
		}
	}
	if !strings.Contains(tips[0].Text, "next: 1h 2.0% · 24h 24% · 2d 48% · ↻3d 72% · 3½d 90%") {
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
		`data-quota-seg="left" data-quota-pct="30.00" x="86.00"`, // starts at the bar's left edge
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

// At a slow speed every horizon fits in what is left: five ticks with the
// reset among them, nearest first, none flagged, the reset's label winning a
// collision, and the reset noted when a mark lies past it.
func TestQuotaBarMarksEveryHorizonWhenTheyFit(t *testing.T) {
	now := time.Date(2026, 6, 25, 12, 0, 0, 0, time.Local).Unix()
	p := quotaTestPanel(now)
	p.RecentRate = 0.2 / 3600
	r := quotaReadingFrom("7d", p, 9*60, 21*60)
	svg, _, tips := renderQuotaBars(r, quotaReading{Provider: "Codex"})
	out := string(svg)
	last := -1
	// The reset (Sunday noon, 36 working hours away) sits between 2d and 3½d.
	for _, h := range []string{"1h", "24h", "2d", "reset", "3½d"} {
		want := `data-quota-tick="` + h + `" data-quota-over="false"`
		i := strings.Index(out, want)
		if i < 0 || i < last {
			t.Fatalf("missing or out of order: %s", want)
		}
		last = i
	}
	// 3½d lands 1.8% past the reset, closer than its label is wide: the
	// reset's label wins on the main bar.
	if got := countSubstr(out, `>↻3d</text>`); got != 2 {
		t.Fatalf("want the reset labelled on both bars, got %d", got)
	}
	if got := countSubstr(out, `>3½d</text>`); got > 1 {
		t.Fatalf("3½d should yield to the reset on the main bar, labelled %d times", got)
	}
	if !strings.Contains(tips[0].Text, "resets before the 3½d mark") {
		t.Fatalf("a 3-day reset should be noted against the 3½d mark: %q", tips[0].Text)
	}
}

// The zoomed bar spans only what is left and the last hour: its "now" mark
// sits where 30 of 32 lands, and it carries no older spend.
func TestQuotaZoomBarShowsLeftAndLastHour(t *testing.T) {
	now := time.Date(2026, 6, 25, 12, 0, 0, 0, time.Local).Unix()
	r := quotaReadingFrom("7d", quotaTestPanel(now), 9*60, 21*60)
	svg, _, _ := renderQuotaBars(r, quotaReading{Provider: "Codex"})
	out := string(svg)
	zoom := out[strings.Index(out, `<g data-quota-bar="zoom">`):]
	zoom = zoom[:strings.Index(zoom, `data-quota-now`)]
	if strings.Contains(zoom, `data-quota-seg="day"`) || strings.Contains(zoom, `data-quota-seg="earlier"`) {
		t.Fatal("the zoomed bar should hold only what is left and the last hour")
	}
	if !strings.Contains(zoom, fmt.Sprintf(`data-quota-seg="hour" data-quota-pct="%.2f"`, r.Hour)) {
		t.Fatalf("the zoomed bar should show the last hour: %s", zoom)
	}
	x0, x1 := quotaNumCol, (pairedChartWidth-2*chartMargin-8)/2-quotaPad
	want := fmt.Sprintf(`data-quota-now="true" x1="%.2f"`, x0+(x1-x0)*r.left()/(r.left()+r.Hour))
	if !strings.Contains(out, want) {
		t.Fatalf("zoomed now mark should be at %s", want)
	}
}

// A faint band links the bars: from the top bar's left edge and the end of
// the last hour's spend down to the bottom bar's two ends. No data, no band.
func TestQuotaFunnelLinksTheBars(t *testing.T) {
	now := time.Date(2026, 6, 25, 12, 0, 0, 0, time.Local).Unix()
	r := quotaReadingFrom("7d", quotaTestPanel(now), 9*60, 21*60)
	svg, _, _ := renderQuotaBars(r, quotaReading{Provider: "Codex"})
	out := string(svg)
	x0, x1 := quotaNumCol, (pairedChartWidth-2*chartMargin-8)/2-quotaPad
	edge := x0 + (x1-x0)*(r.left()+r.Hour)/100
	want := fmt.Sprintf(`points="%.2f,%.2f %.2f,%.2f %.2f,%.2f %.2f,%.2f"`,
		x0, quotaBarTop+quotaBarH, edge, quotaBarTop+quotaBarH, x1, quotaZoomTop, x0, quotaZoomTop)
	if !strings.Contains(out, want) {
		t.Fatalf("funnel should be %s", want)
	}
	if got := countSubstr(out, `data-quota-funnel="true"`); got != 1 {
		t.Fatalf("want one funnel (none for the side with no data), got %d", got)
	}
	if strings.Index(out, `data-quota-funnel`) > strings.Index(out, `data-quota-track="main"`) {
		t.Fatal("the funnel should sit behind the bars")
	}
}

func TestQuotaSpanTextPicksOneUnitToTheHalf(t *testing.T) {
	for _, c := range []struct {
		secs float64
		want string
	}{
		{20, "1m"}, {45 * 60, "45m"}, {3600, "1h"}, {3.4 * 3600, "3½h"}, {0.9 * 3600 * 24, "21½h"},
		{27 * 3600, "1d"}, {1.6 * 86400, "1½d"}, {0.26 * 86400 * 10, "2½d"}, {12 * 86400, "12d"},
	} {
		if got := quotaSpanText(c.secs); got != c.want {
			t.Errorf("quotaSpanText(%v) = %q, want %q", c.secs, got, c.want)
		}
	}
}

// The left end of each bar says how long what is left lasts at the current
// speed, on the working clock: 30% at 2%/h is 15 working hours, 09:00–21:00
// from Thursday noon — Friday 15:00, 27h away and before Sunday's reset, so
// red. At 0.2%/h it outlasts the reset; at zero it never runs out.
func TestQuotaRunwaySitsAtTheLeftEnd(t *testing.T) {
	now := time.Date(2026, 6, 25, 12, 0, 0, 0, time.Local).Unix()
	render := func(rate float64) (quotaReading, string) {
		p := quotaTestPanel(now)
		p.RecentRate = rate
		r := quotaReadingFrom("7d", p, 9*60, 21*60)
		svg, _, _ := renderQuotaBars(r, quotaReading{Provider: "Codex"})
		return r, string(svg)
	}
	r, out := render(2.0 / 3600)
	if end, ok := r.runOut(); !ok || end != now+27*3600 {
		t.Fatalf("runs out at %v, want Friday 15:00", time.Unix(end, 0))
	}
	want := `data-quota-runway="1d" x="89.00" y="26.16" font-family="-apple-system,Helvetica,Arial,sans-serif" font-size="6.0" font-weight="700" fill="` + svgRGB(dialRed) + `"`
	if got := countSubstr(out, `data-quota-runway="1d"`); got != 2 || !strings.Contains(out, want) {
		t.Fatalf("want a red 1d at the left end of both bars: %d", got)
	}
	if !strings.Contains(r.summary(), "Runs out after 15h00m of use at this speed — Fri 15:00") {
		t.Fatalf("summary should date the run-out: %q", r.summary())
	}
	_, out = render(0.2 / 3600)
	if !strings.Contains(out, `fill="`+svgRGB(chartPalette.Text)+`">`) || strings.Contains(out, `data-quota-runway="1d"`) {
		t.Fatal("a runway past the reset should not be red")
	}
	_, out = render(0)
	if !strings.Contains(out, `data-quota-runway="∞"`) {
		t.Fatal("at zero speed the runway is endless")
	}
}
