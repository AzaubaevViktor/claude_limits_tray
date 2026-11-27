package main

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/getlantern/systray"
)

// The quota bar is the very first row of the dropdown: how much of the
// limiting window is left, as a number and as a bar. The bar splits what is
// already spent by how recently it went — earlier, the last 24 hours, the last
// hour — and stripes the stretch of what is left that the current rate would
// eat over the next hour and the next 24 hours, in the colour of the same
// horizon in the past. Each part has its own hover tooltip with the figures.

const (
	quotaCardH   = 40.0
	quotaPad     = 8.0
	quotaHeadY   = 11.0 // caption baseline
	quotaNumY    = 32.0 // big number baseline
	quotaNumSize = 18.0
	quotaNumCol  = 74.0 // number column width; the bar starts after it
	quotaBarY    = 27.0 // bar centre
	quotaBarH    = 9.0
)

var (
	quotaDayColor  = trendBlue  // spent in the last 24h / next 24h
	quotaHourColor = dialYellow // spent in the last hour / next hour
	quotaLeftColor = dialGreen  // what is left
)

// quotaReading is one provider's limiting window, read for the bar.
type quotaReading struct {
	Provider string // "Claude"
	Window   string // "7d"
	Accent   [3]int
	Known    bool
	Used     float64 // % of the window spent
	Day      float64 // % spent in the last 24h, Hour included
	Hour     float64 // % spent in the last hour
	// Rate is the current burn in % per second (see runUseRate); NextHour and
	// NextDay are what it would spend over the next hour and over the working
	// time in the next 24 hours. They are not capped at what is left.
	Rate      float64
	RateKnown bool
	NextHour  float64
	NextDay   float64
	DayWork   float64 // working seconds in the next 24h
	ResetAt   int64
	Now       int64
	WorkStart int
	WorkEnd   int
}

// quotaReadingFrom reads a quota panel (with its full Samples) for the bar.
// The 24-hour projection counts only working time — the same clock the pace is
// judged on — while the one-hour projection is the plain rate for an hour.
func quotaReadingFrom(window string, p burnChartPanel, ws, we int) quotaReading {
	r := quotaReading{
		Provider: p.Provider, Window: window, Accent: p.Accent,
		Known: p.Known, Used: clamp(p.UsedPct, 0, 100),
		ResetAt: p.ResetAt, Now: p.Now, WorkStart: ws, WorkEnd: we,
	}
	if !r.Known {
		return r
	}
	r.Hour = windowSpentSince(p.Samples, r.Used, p.Now-3600)
	r.Day = math.Max(r.Hour, windowSpentSince(p.Samples, r.Used, p.Now-24*3600))
	if p.RateKnown {
		r.Rate, r.RateKnown = math.Max(0, p.RecentRate), true
		r.DayWork = workSecsBetween(p.Now, p.Now+24*3600, ws, we)
		r.NextHour = r.Rate * 3600
		r.NextDay = r.Rate * r.DayWork
	}
	return r
}

// windowSpentSince is how much of the current window was spent after moment t: the
// whole of it if the window reset after t, else the rise of the counter.
func windowSpentSince(samples []histSample, used float64, t int64) float64 {
	if len(samples) == 0 {
		return 0
	}
	if _, reset := windowEndAfter(samples, t); reset {
		return used
	}
	return clamp(used-usedAt(samples, t), 0, used)
}

func (r quotaReading) left() float64 { return math.Max(0, 100-r.Used) }

// quotaPctText keeps one decimal below 10%, where a point matters.
func quotaPctText(v float64) string {
	if v >= 10 || v == 0 {
		return fmt.Sprintf("%.0f%%", v)
	}
	return fmt.Sprintf("%.1f%%", v)
}

// summary is the multi-line tooltip shared by every part of the bar.
func (r quotaReading) summary() string {
	if !r.Known {
		return r.Provider + " " + r.Window + ": no data yet"
	}
	lines := []string{fmt.Sprintf("%s %s: %s left", r.Provider, r.Window, quotaPctText(r.left()))}
	if r.ResetAt > r.Now {
		lines[0] += " · resets " + fmtResetClockCompact(time.Unix(r.Now, 0), time.Unix(r.ResetAt, 0), true)
	}
	lines = append(lines, fmt.Sprintf("Spent: last hour %s · last 24h %s · earlier %s",
		quotaPctText(r.Hour), quotaPctText(r.Day), quotaPctText(r.Used-r.Day)))
	if !r.RateKnown {
		lines = append(lines, "Current rate: not measured yet")
		return strings.Join(lines, "\n")
	}
	lines = append(lines, fmt.Sprintf("At the current rate (%s/h): next hour %s, next 24h %s",
		axisPctText(r.Rate*3600), quotaPctText(r.NextHour), quotaPctText(r.NextDay)))
	lines = append(lines, fmt.Sprintf("24h counts working time only: %s–%s, %s of the next 24h",
		fmtHHMM(r.WorkStart), fmtHHMM(r.WorkEnd), fmtRemaining(r.DayWork, true)))
	if r.Rate > 0 && r.NextDay >= r.left() {
		lines = append(lines, "Runs out after "+fmtRemaining(r.left()/r.Rate, true)+" of use at this rate")
	}
	return strings.Join(lines, "\n")
}

// quotaBarHeight is the image height of the quota row.
func quotaBarHeight() float64 { return quotaCardH + 2*chartMargin }

// renderQuotaBars draws both providers' bars side by side and the hover
// regions for them, in image coordinates.
func renderQuotaBars(left, right quotaReading) ([]byte, float64, []systray.ImageTip) {
	const gap = 8.0
	sideW := (pairedChartWidth - 2*chartMargin - gap) / 2
	imgH := quotaBarHeight()
	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f">`,
		pairedChartWidth, imgH, pairedChartWidth, imgH))
	b.WriteString(fmt.Sprintf(`<g transform="translate(%.2f,%.2f)">`, chartMargin, chartMargin))
	var tips []systray.ImageTip
	tips = writeQuotaSide(&b, tips, left, 0, sideW)
	tips = writeQuotaSide(&b, tips, right, sideW+gap, sideW)
	b.WriteString(`</g></svg>`)
	for i := range tips {
		tips[i].X += chartMargin
		tips[i].Y += chartMargin
	}
	return []byte(b.String()), imgH, tips
}

func writeQuotaSide(b *strings.Builder, tips []systray.ImageTip, r quotaReading, x, width float64) []systray.ImageTip {
	accent := svgRGB(r.Accent)
	b.WriteString(fmt.Sprintf(
		`<rect x="%.2f" y="0.5" width="%.2f" height="%.2f" rx="7" fill="%s" stroke="%s" stroke-width="0.8" stroke-opacity="0.48"/>`,
		x+0.35, width-0.7, quotaCardH-1, svgRGB(chartPalette.Panel), accent))
	head := strings.ToUpper(r.Provider)
	if r.Window != "" {
		head += " " + strings.ToUpper(r.Window)
	}
	b.WriteString(fmt.Sprintf(
		`<text x="%.2f" y="%.2f" font-family="-apple-system,Helvetica,Arial,sans-serif" font-size="8" font-weight="700" letter-spacing="0.2" fill="%s">%s</text>`,
		x+quotaPad, quotaHeadY, accent, svgTextEscape.Replace(head)))
	writeQuotaLegend(b, x+width-quotaPad, quotaHeadY)

	summary := r.summary()
	number := "—"
	if r.Known {
		number = quotaPctText(r.left())
	}
	b.WriteString(fmt.Sprintf(
		`<text data-quota-left="%s" x="%.2f" y="%.2f" font-family="-apple-system,Helvetica,Arial,sans-serif" font-size="%.1f" font-weight="700" fill="%s">%s</text>`,
		svgTextEscape.Replace(number), x+quotaPad, quotaNumY, quotaNumSize, svgRGB(chartPalette.Text), svgTextEscape.Replace(number)))
	if r.Known {
		b.WriteString(fmt.Sprintf(
			`<text x="%.2f" y="%.2f" font-family="-apple-system,Helvetica,Arial,sans-serif" font-size="6" font-weight="600" letter-spacing="0.2" fill="%s">LEFT</text>`,
			x+quotaPad+textWidth(number, quotaNumSize)+3, quotaNumY, svgRGB(chartPalette.Caption)))
	}
	tips = append(tips, systray.ImageTip{X: x, Y: 0, W: quotaNumCol, H: quotaCardH, Text: summary})

	x0, x1 := x+quotaNumCol, x+width-quotaPad
	top := quotaBarY - quotaBarH/2
	b.WriteString(fmt.Sprintf(
		`<rect data-quota-track="true" x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="2" fill="%s"/>`,
		x0, top, x1-x0, quotaBarH, svgRGB(chartPalette.Track)))
	if !r.Known {
		return append(tips, systray.ImageTip{X: x0, Y: 0, W: x1 - x0, H: quotaCardH, Text: summary})
	}
	pos := func(pct float64) float64 { return x0 + (x1-x0)*clamp(pct, 0, 100)/100 }
	region := func(from, to float64, head string) {
		if to-from <= 0 {
			return
		}
		ax, bx := pos(from), pos(to)
		if bx-ax < 3 { // a sliver still gets a hoverable strip
			mid := (ax + bx) / 2
			ax, bx = mid-1.5, mid+1.5
		}
		tips = append(tips, systray.ImageTip{X: ax, Y: top - 6, W: bx - ax, H: quotaBarH + 12, Text: head + "\n\n" + summary})
	}

	// Spent, oldest first, then what is left.
	earlier, day := r.Used-r.Day, r.Day-r.Hour
	segs := []struct {
		name     string
		from, to float64
		color    [3]int
		opacity  float64
		tip      string
	}{
		{"earlier", 0, earlier, chartPalette.Faint, 0.9, "Spent earlier in this window: " + quotaPctText(earlier)},
		{"day", earlier, earlier + day, quotaDayColor, 1, fmt.Sprintf("Spent in the last 24h: %s (the last hour is the next part)", quotaPctText(r.Day))},
		{"hour", earlier + day, r.Used, quotaHourColor, 1, "Spent in the last hour: " + quotaPctText(r.Hour)},
		{"left", r.Used, 100, quotaLeftColor, 0.85, ""},
	}
	for _, s := range segs {
		if s.to-s.from <= 0 {
			continue
		}
		b.WriteString(fmt.Sprintf(
			`<rect data-quota-seg="%s" data-quota-pct="%.2f" x="%.2f" y="%.2f" width="%.2f" height="%.2f" fill="%s" fill-opacity="%.2f"/>`,
			s.name, s.to-s.from, pos(s.from), top, pos(s.to)-pos(s.from), quotaBarH, svgRGB(s.color), s.opacity))
		if s.tip != "" {
			region(s.from, s.to, s.tip)
		}
	}

	// What the current rate would take next, striped over what is left.
	leftPct := r.left()
	hourEnd := r.Used + math.Min(r.NextHour, leftPct)
	dayEnd := r.Used + math.Min(r.NextDay, leftPct)
	if r.RateKnown {
		writeHatch(b, "day", pos(hourEnd), pos(dayEnd), top, top+quotaBarH, quotaDayColor)
		writeHatch(b, "hour", pos(r.Used), pos(hourEnd), top, top+quotaBarH, quotaHourColor)
		region(r.Used, hourEnd, "Next hour at the current rate: "+quotaPctText(r.NextHour))
		region(hourEnd, dayEnd, "Next 24h at the current rate: "+quotaPctText(r.NextDay)+" (working time only)")
		writeQuotaTick(b, "1h", pos(hourEnd), top, quotaHourColor, r.NextHour >= leftPct, "end")
		writeQuotaTick(b, "24h", pos(dayEnd), top, quotaDayColor, r.NextDay >= leftPct, "start")
	}
	restFrom := r.Used
	if r.RateKnown {
		restFrom = dayEnd
	}
	region(restFrom, 100, "Left after that: "+quotaPctText(100-restFrom))
	// The rounded track's ends would be squared off by the segments; re-round
	// them with a thin outline so the bar reads as one piece.
	b.WriteString(fmt.Sprintf(
		`<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="2" fill="none" stroke="%s" stroke-width="0.8"/>`,
		x0, top, x1-x0, quotaBarH, svgRGB(chartPalette.Panel)))
	return tips
}

// writeHatch stripes [x0, x1] of the bar with 45° lines, clipped by hand so
// it does not depend on SVG patterns or clip paths.
func writeHatch(b *strings.Builder, name string, x0, x1, top, bot float64, color [3]int) {
	if x1-x0 < 0.5 {
		return
	}
	h := bot - top
	b.WriteString(fmt.Sprintf(`<g data-quota-next="%s" stroke="%s" stroke-width="1.3" stroke-linecap="butt">`, name, svgRGB(color)))
	// Darken the stretch first so the stripes read as "about to go".
	b.WriteString(fmt.Sprintf(`<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" fill="%s" fill-opacity="0.55" stroke="none"/>`,
		x0, top, x1-x0, h, svgRGB(chartPalette.Panel)))
	const step = 3.2
	for sx := x0 - h; sx < x1; sx += step {
		// A line from (sx, bot) rising to (sx+h, top); keep the part in [x0, x1].
		u0, u1 := math.Max(0, x0-sx), math.Min(h, x1-sx)
		if u1 <= u0 {
			continue
		}
		b.WriteString(fmt.Sprintf(`<line x1="%.2f" y1="%.2f" x2="%.2f" y2="%.2f"/>`, sx+u0, bot-u0, sx+u1, bot-u1))
	}
	b.WriteString(`</g>`)
}

// writeQuotaTick marks where a projection ends, labelled above the bar. A
// projection that runs past what is left is drawn red at the bar's end.
func writeQuotaTick(b *strings.Builder, label string, px, top float64, color [3]int, over bool, anchor string) {
	if over {
		color, label = dialRed, label+" ✕"
	}
	b.WriteString(fmt.Sprintf(
		`<line data-quota-tick="%s" x1="%.2f" y1="%.2f" x2="%.2f" y2="%.2f" stroke="%s" stroke-width="1.4" stroke-linecap="round"/>`,
		label, px, top-2.5, px, top+quotaBarH+2.5, svgRGB(color)))
	dx := -1.5
	if anchor == "start" {
		dx = 1.5
	}
	b.WriteString(fmt.Sprintf(
		`<text x="%.2f" y="%.2f" text-anchor="%s" font-family="-apple-system,Helvetica,Arial,sans-serif" font-size="5.5" font-weight="700" fill="%s">%s</text>`,
		px+dx, top-3, anchor, svgRGB(color), svgTextEscape.Replace(label)))
}

// writeQuotaLegend explains the colours on the caption row, right-aligned at
// x: solid is spent, striped is what the current rate would spend next.
func writeQuotaLegend(b *strings.Builder, x, y float64) {
	items := []struct {
		text  string
		color [3]int
	}{{"1h", quotaHourColor}, {"24h", quotaDayColor}, {"left", quotaLeftColor}}
	const size, sw = 6.0, 5.0
	note := "solid spent · striped next"
	cx := x - textWidth(note, size)
	b.WriteString(fmt.Sprintf(
		`<text x="%.2f" y="%.2f" font-family="-apple-system,Helvetica,Arial,sans-serif" font-size="%.1f" font-weight="600" fill="%s">%s</text>`,
		cx, y, size, svgRGB(chartPalette.Caption), note))
	cx -= 8
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		cx -= textWidth(it.text, size)
		b.WriteString(fmt.Sprintf(
			`<text x="%.2f" y="%.2f" font-family="-apple-system,Helvetica,Arial,sans-serif" font-size="%.1f" font-weight="600" fill="%s">%s</text>`,
			cx, y, size, svgRGB(chartPalette.Caption), it.text))
		cx -= sw + 2
		b.WriteString(fmt.Sprintf(`<rect x="%.2f" y="%.2f" width="%.1f" height="%.1f" rx="1" fill="%s"/>`,
			cx, y-sw+0.3, sw, sw, svgRGB(it.color)))
		cx -= 5
	}
}
