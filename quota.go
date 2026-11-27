package main

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/getlantern/systray"
)

// The quota bar is the very first row of the dropdown: how much of the
// limiting window is left, as a number and as a bar. The bar runs from the
// future on the left to the past on the right, with "now" at the boundary:
//
//	[ left ......... ▨ next 24h ▨ next 1h | last 1h | last 24h | earlier ]
//
// Under it a second bar enlarges just what is left plus the last hour's spend,
// with the same marks, so the near future reads at full width. What is left is
// solid; what is spent is faded. Colours are speeds, on the
// same scale as the speed bar and the charts (see burnColor): what is left is
// coloured by the current speed, each spent stretch by the speed it was spent
// at, and the next hour's stripes by the acceleration (see trendColor) — where
// the current speed is heading. Each part has its own hover tooltip.

const (
	quotaCardH   = 54.0
	quotaPad     = 8.0
	quotaHeadY   = 11.0 // caption baseline
	quotaNumY    = 42.0 // big number baseline
	quotaNumSize = 26.0
	quotaNumCol  = 86.0 // number column width; the bars start after it
	quotaBarTop  = 20.0 // the whole window
	quotaZoomTop = 39.0 // what is left and the last hour, enlarged
	quotaBarH    = 8.0

	quotaSpentOpacity  = 0.38 // spent stretches are faded
	quotaFunnelOpacity = 0.07 // the band linking the bars, barely there
)

// quotaHorizons are the projections striped into what is left, nearest first.
// The first is the plain rate for an hour; the rest count only working time,
// the clock the pace is judged on. The window's own reset is added to them
// (see quotaReadingFrom) in its place by length.
var quotaHorizons = []struct {
	Label string
	Secs  int64
	Work  bool
}{
	{"1h", 3600, false},
	{"24h", 24 * 3600, true},
	{"2d", 2 * 24 * 3600, true},
	{"3½d", 7 * 12 * 3600, true},
}

// quotaNext is what the current speed would spend over one horizon.
type quotaNext struct {
	Label  string
	Secs   float64 // seconds of use the horizon holds
	Amount float64 // % it would spend, not capped at what is left
	Reset  bool    // the horizon is the window's reset
}

// quotaReading is one provider's limiting window, read for the bar.
type quotaReading struct {
	Provider string // "Claude"
	Window   string // "7d"
	Accent   [3]int
	Known    bool
	Used     float64 // % of the window spent
	Day      float64 // % spent in the last 24h, Hour included
	Hour     float64 // % spent in the last hour
	// HourRatio and DayRatio are the speeds the last hour and the last 24h
	// (before that hour) were spent at, against the pace affordable then.
	HourRatio, DayRatio float64
	// Rate is the current burn in % per second (see runUseRate) and Ratio its
	// speed against the affordable pace; Next is what it would spend over each
	// of quotaHorizons, nearest first. NextHour and NextDay are its first two.
	Rate       float64
	RateKnown  bool
	Ratio      float64
	RatioKnown bool
	Trend      float64 // acceleration, -1..1 (see rateTrend)
	TrendKnown bool
	NextHour   float64
	NextDay    float64
	DayWork    float64 // working seconds in the next 24h
	Next       []quotaNext
	ResetAt    int64
	Now        int64
	WorkStart  int
	WorkEnd    int
}

// quotaReadingFrom reads a quota panel (with its full Samples) for the bar.
// The 24-hour projection counts only working time — the same clock the pace is
// judged on — while the one-hour projection is the plain rate for an hour.
func quotaReadingFrom(window string, p burnChartPanel, ws, we int) quotaReading {
	p.WorkStart, p.WorkEnd = ws, we
	r := quotaReading{
		Provider: p.Provider, Window: window, Accent: p.Accent,
		Known: p.Known, Used: clamp(p.UsedPct, 0, 100),
		ResetAt: p.ResetAt, Now: p.Now, WorkStart: ws, WorkEnd: we,
		Trend: p.Trend, TrendKnown: p.TrendKnown,
	}
	if !r.Known {
		return r
	}
	r.Hour = windowSpentSince(p.Samples, r.Used, p.Now-3600)
	r.Day = math.Max(r.Hour, windowSpentSince(p.Samples, r.Used, p.Now-24*3600))
	r.HourRatio = spentRatio(p, r.Hour, p.Now-3600, p.Now)
	r.DayRatio = spentRatio(p, r.Day-r.Hour, p.Now-24*3600, p.Now-3600)
	if p.RateKnown {
		r.Rate, r.RateKnown = math.Max(0, p.RecentRate), true
		r.Ratio, r.RatioKnown = stripSpeed(p)
		r.DayWork = workSecsBetween(p.Now, p.Now+24*3600, ws, we)
		for _, h := range quotaHorizons {
			secs := float64(h.Secs)
			if h.Work {
				secs = workSecsBetween(p.Now, p.Now+h.Secs, ws, we)
			}
			r.Next = append(r.Next, quotaNext{Label: h.Label, Secs: secs, Amount: r.Rate * secs})
		}
		if p.ResetAt > p.Now {
			secs := workSecsBetween(p.Now, p.ResetAt, ws, we)
			label := "↻" + strings.ToLower(quotaDurationText(float64(p.ResetAt-p.Now), true))
			at := len(r.Next)
			for i, n := range r.Next {
				if i > 0 && secs < n.Secs {
					at = i
					break
				}
			}
			r.Next = append(r.Next[:at], append([]quotaNext{{Label: label, Secs: secs, Amount: r.Rate * secs, Reset: true}}, r.Next[at:]...)...)
		}
		r.NextHour, r.NextDay = r.Next[0].Amount, r.Next[1].Amount
	}
	return r
}

// spentRatio is the speed an amount spent over [from, to] was spent at, on
// the speed bar's scale: its rate on the pace clock against the pace
// affordable midway. A stretch with no working time in it is read on the wall
// clock rather than divided by zero.
func spentRatio(p burnChartPanel, spent float64, from, to int64) float64 {
	if spent <= 0 || to <= from {
		return 0
	}
	secs := p.paceSecs(from, to)
	if secs < 60 {
		secs = float64(to - from)
	}
	return p.ratioAt(spent/secs, from+(to-from)/2)
}

// windowSpentSince is how much of the current window was spent after moment
// t: the whole of it if the window reset after t, else the rise of the counter.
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

// leftColor is the current speed's colour, grey while it is unmeasured.
func (r quotaReading) leftColor() [3]int {
	if !r.RatioKnown {
		return dialGray
	}
	return burnColor(r.Ratio)
}

// nextHourColor is where the speed is heading: the acceleration's colour, or
// the current speed's while there is no trend to read.
func (r quotaReading) nextHourColor() [3]int {
	if !r.TrendKnown {
		return r.leftColor()
	}
	return trendColor(r.Trend)
}

// runOut is the moment what is left runs out at the current speed, counting
// working time only (the clock of every horizon past the first hour), and
// whether it does at all. It is searched within a year.
func (r quotaReading) runOut() (int64, bool) {
	if !r.RateKnown || r.Rate <= 0 {
		return 0, false
	}
	use := r.left() / r.Rate
	if use <= 0 {
		return r.Now, true
	}
	lo, hi := r.Now, r.Now+365*24*3600
	if workSecsBetween(lo, hi, r.WorkStart, r.WorkEnd) < use {
		return 0, false
	}
	for hi-lo > 1 {
		mid := lo + (hi-lo)/2
		if workSecsBetween(r.Now, mid, r.WorkStart, r.WorkEnd) < use {
			lo = mid
		} else {
			hi = mid
		}
	}
	return hi, true
}

// quotaSpanText is a calendar span in one unit, to the half: minutes under an
// hour, hours under a day, days beyond.
func quotaSpanText(secs float64) string {
	half := func(v float64, unit string) string {
		h := math.Round(v * 2)
		whole, frac := int(h)/2, int(h)%2
		out := ""
		if whole > 0 || frac == 0 {
			out = fmt.Sprintf("%d", whole)
		}
		if frac == 1 {
			out += "½"
		}
		return out + unit
	}
	switch {
	case secs < 3600:
		return fmt.Sprintf("%dm", int(math.Max(1, math.Round(secs/60))))
	case secs < 24*3600:
		return half(secs/3600, "h")
	case secs < 10*24*3600:
		return half(secs/86400, "d")
	default:
		return fmt.Sprintf("%dd", int(math.Round(secs/86400)))
	}
}

// writeQuotaRunway labels the left end of a bar with how long what is left
// lasts at the current speed: red when it runs out before the reset, ∞ when
// the speed is zero.
func writeQuotaRunway(b *strings.Builder, r quotaReading, x0, top float64) {
	if !r.RateKnown {
		return
	}
	text, color := "∞", chartPalette.Text
	if end, ok := r.runOut(); ok {
		text = quotaSpanText(float64(end - r.Now))
		if r.ResetAt > r.Now && end < r.ResetAt {
			color = dialRed
		}
	} else if r.Rate > 0 {
		text = ">1y"
	}
	const size = 6.0
	w := textWidth(text, size) + 4
	b.WriteString(fmt.Sprintf(
		`<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="1.5" fill="%s" fill-opacity="0.75"/>`,
		x0+1, top+0.8, w, quotaBarH-1.6, svgRGB(chartPalette.Panel)))
	b.WriteString(fmt.Sprintf(
		`<text data-quota-runway="%s" x="%.2f" y="%.2f" font-family="-apple-system,Helvetica,Arial,sans-serif" font-size="%.1f" font-weight="700" fill="%s">%s</text>`,
		svgTextEscape.Replace(text), x0+3, top+quotaBarH/2+size*0.36, size, svgRGB(color), svgTextEscape.Replace(text)))
}

// quotaPctText keeps one decimal below 10%, where a point matters.
func quotaPctText(v float64) string {
	if v >= 10 || v == 0 {
		return fmt.Sprintf("%.0f%%", v)
	}
	return fmt.Sprintf("%.1f%%", v)
}

// trendWord names the acceleration for the tooltip.
func trendWord(trend float64) string {
	switch {
	case trend > 0.1:
		return "speeding up"
	case trend < -0.1:
		return "easing off"
	default:
		return "steady"
	}
}

// summary is the multi-line tooltip shared by every part of the bar.
func (r quotaReading) summary() string {
	if !r.Known {
		return strings.TrimSpace(r.Provider+" "+r.Window) + ": no data yet"
	}
	lines := []string{fmt.Sprintf("%s %s: %s left", r.Provider, r.Window, quotaPctText(r.left()))}
	if r.ResetAt > r.Now {
		lines[0] += " · resets " + fmtResetClockCompact(time.Unix(r.Now, 0), time.Unix(r.ResetAt, 0), true)
	}
	lines = append(lines, fmt.Sprintf("Spent: last hour %s (%s) · last 24h %s · earlier %s",
		quotaPctText(r.Hour), speedRatioText(r.HourRatio), quotaPctText(r.Day), quotaPctText(r.Used-r.Day)))
	if !r.RateKnown {
		lines = append(lines, "Current speed: not measured yet")
		return strings.Join(lines, "\n")
	}
	speed := axisPctText(r.Rate*3600) + "/h"
	if r.RatioKnown {
		speed += " = " + speedRatioText(r.Ratio) + " the affordable pace"
	}
	if r.TrendKnown {
		speed += ", " + trendWord(r.Trend)
	}
	lines = append(lines, "Current speed: "+speed)
	parts := make([]string, 0, len(r.Next))
	for _, n := range r.Next {
		parts = append(parts, n.Label+" "+quotaPctText(n.Amount))
	}
	lines = append(lines, "At this speed, next: "+strings.Join(parts, " · "))
	lines = append(lines, fmt.Sprintf("Beyond 1h only working time counts (%s–%s; %s of the next 24h)",
		fmtHHMM(r.WorkStart), fmtHHMM(r.WorkEnd), fmtRemaining(r.DayWork, true)))
	for _, n := range r.Next {
		if n.Reset {
			lines = append(lines, fmt.Sprintf("Until the reset (%s): %s at this speed",
				fmtResetClockCompact(time.Unix(r.Now, 0), time.Unix(r.ResetAt, 0), true), quotaPctText(n.Amount)))
		}
	}
	if r.ResetAt > r.Now {
		resetSecs := workSecsBetween(r.Now, r.ResetAt, r.WorkStart, r.WorkEnd)
		for _, n := range r.Next {
			if !n.Reset && n.Label != "1h" && n.Secs > resetSecs {
				lines = append(lines, "The window resets before the "+n.Label+" mark; the spend past it is the next window's")
				break
			}
		}
	}
	if r.Rate > 0 && r.left() > 0 {
		line := "Runs out after " + fmtRemaining(r.left()/r.Rate, true) + " of use at this speed"
		if end, ok := r.runOut(); ok {
			line += " — " + fmtResetClockCompact(time.Unix(r.Now, 0), time.Unix(end, 0), true)
			if r.ResetAt > r.Now && end >= r.ResetAt {
				line += ", after the reset"
			}
		}
		lines = append(lines, line)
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
	writeQuotaLegend(b, x+quotaNumCol, x+width-quotaPad, quotaHeadY)

	summary := r.summary()
	number := "—"
	if r.Known {
		number = quotaPctText(r.left())
	}
	b.WriteString(fmt.Sprintf(
		`<text data-quota-left="%s" x="%.2f" y="%.2f" font-family="-apple-system,Helvetica,Arial,sans-serif" font-size="%.1f" font-weight="700" fill="%s">%s</text>`,
		svgTextEscape.Replace(number), x+quotaPad, quotaNumY, quotaNumSize, svgRGB(chartPalette.Text), svgTextEscape.Replace(number)))
	tips = append(tips, systray.ImageTip{X: x, Y: 0, W: quotaNumCol, H: quotaCardH, Text: summary})

	x0, x1 := x+quotaNumCol, x+width-quotaPad
	if !r.Known {
		for _, top := range []float64{quotaBarTop, quotaZoomTop} {
			writeQuotaTrack(b, "", x0, x1, top)
		}
		return append(tips, systray.ImageTip{X: x0, Y: 0, W: x1 - x0, H: quotaCardH, Text: summary})
	}
	writeQuotaFunnel(b, r, x0, x1)
	tips = writeQuotaBar(b, tips, r, false, x0, x1, quotaBarTop, summary)
	return writeQuotaBar(b, tips, r, true, x0, x1, quotaZoomTop, summary)
}

// writeQuotaFunnel is the faint band behind the two bars that says which part
// of the top bar the bottom one enlarges: from the top bar's left edge and the
// end of the last hour's spend down to the bottom bar's two ends.
func writeQuotaFunnel(b *strings.Builder, r quotaReading, x0, x1 float64) {
	span := r.left() + r.Hour
	if span <= 0 {
		return
	}
	edge := x0 + (x1-x0)*clamp(span, 0, 100)/100
	b.WriteString(fmt.Sprintf(
		`<polygon data-quota-funnel="true" points="%.2f,%.2f %.2f,%.2f %.2f,%.2f %.2f,%.2f" fill="%s" fill-opacity="%.2f"/>`,
		x0, quotaBarTop+quotaBarH, edge, quotaBarTop+quotaBarH, x1, quotaZoomTop, x0, quotaZoomTop,
		svgRGB(chartPalette.Text), quotaFunnelOpacity))
}

func writeQuotaTrack(b *strings.Builder, name string, x0, x1, top float64) {
	b.WriteString(fmt.Sprintf(
		`<rect data-quota-track="%s" x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="2" fill="%s"/>`,
		name, x0, top, x1-x0, quotaBarH, svgRGB(chartPalette.Track)))
}

// writeQuotaBar draws one bar of the card. The main bar spans the whole
// window; the zoomed one only what is left plus the last hour's spend, so the
// near projections and the last hour get the full width to read in.
func writeQuotaBar(b *strings.Builder, tips []systray.ImageTip, r quotaReading, zoom bool, x0, x1, top float64, summary string) []systray.ImageTip {
	name, scale, note := "main", 100.0, ""
	if zoom {
		name, scale, note = "zoom", r.left()+r.Hour, " (enlarged: what is left and the last hour)"
	}
	writeQuotaTrack(b, name, x0, x1, top)
	if scale <= 0 {
		return tips
	}
	b.WriteString(fmt.Sprintf(`<g data-quota-bar="%s">`, name))
	defer b.WriteString(`</g>`)
	pos := func(pct float64) float64 { return x0 + (x1-x0)*clamp(pct, 0, scale)/scale }
	region := func(from, to float64, head string) {
		if to-from <= 0 {
			return
		}
		ax, bx := pos(from), pos(to)
		if bx-ax < 3 { // a sliver still gets a hoverable strip
			mid := (ax + bx) / 2
			ax, bx = mid-1.5, mid+1.5
		}
		tips = append(tips, systray.ImageTip{X: ax, Y: top - 6, W: bx - ax, H: quotaBarH + 9, Text: head + note + "\n\n" + summary})
	}

	// Left of "now" what is left, right of it what is spent, newest first.
	L := r.left()
	earlier, day := r.Used-r.Day, r.Day-r.Hour
	segs := []struct {
		name     string
		from, to float64
		color    [3]int
		opacity  float64
		tip      string
	}{
		{"left", 0, L, r.leftColor(), 0.9, ""},
		{"hour", L, L + r.Hour, burnColor(r.HourRatio), quotaSpentOpacity,
			fmt.Sprintf("Spent in the last hour: %s, at %s the affordable pace", quotaPctText(r.Hour), speedRatioText(r.HourRatio))},
	}
	if !zoom {
		segs = append(segs, []struct {
			name     string
			from, to float64
			color    [3]int
			opacity  float64
			tip      string
		}{
			{"day", L + r.Hour, L + r.Day, burnColor(r.DayRatio), quotaSpentOpacity,
				fmt.Sprintf("Spent in the 23 hours before that: %s, at %s the affordable pace", quotaPctText(day), speedRatioText(r.DayRatio))},
			{"earlier", L + r.Day, 100, chartPalette.Faint, quotaSpentOpacity, "Spent earlier in this window: " + quotaPctText(earlier)},
		}...)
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

	// What the current speed would take next, striped into what is left from
	// the "now" boundary leftwards: nearest horizon first, each further one
	// fainter. Once a horizon uses up more than is left, only it is marked
	// (red, at the bar's start) and the further ones are moot.
	restTo := L
	if r.RateKnown {
		type tick struct {
			id, label, anchor string
			x                 float64
			color             [3]int
			over, show, reset bool
		}
		var ticks []tick
		prev := L
		for i, n := range r.Next {
			start := L - math.Min(n.Amount, L)
			over := n.Amount >= L
			color, opacity := r.leftColor(), 1-0.15*float64(i-1)
			if i == 0 {
				color, opacity = r.nextHourColor(), 1
			}
			writeHatch(b, n.Label, pos(start), pos(prev), top, top+quotaBarH, color, opacity)
			head := fmt.Sprintf("Next %s at the current speed: %s", n.Label, quotaPctText(n.Amount))
			if n.Reset {
				head = fmt.Sprintf("Until the reset (%s): %s at the current speed",
					fmtResetClockCompact(time.Unix(r.Now, 0), time.Unix(r.ResetAt, 0), true), quotaPctText(n.Amount))
			}
			region(start, prev, head)
			t := tick{id: n.Label, label: n.Label, anchor: "end", x: pos(start), color: color, over: over, reset: n.Reset}
			if n.Reset {
				t.id, t.color = "reset", chartPalette.Text
			}
			if i == 0 {
				t.anchor = "start"
				if r.TrendKnown && r.Trend > 0.1 {
					t.label += "↑"
				} else if r.TrendKnown && r.Trend < -0.1 {
					t.label += "↓"
				}
			}
			if over {
				// It sits at the bar's start: label it inwards, over the bar.
				t.label += " ✕"
				t.anchor = "start"
			}
			ticks = append(ticks, t)
			prev, restTo = start, start
			if over {
				break
			}
		}
		// Labels are placed by priority — the reset first, then running out,
		// then the next hour, then nearest to furthest — and one that would
		// collide with a placed label is dropped (its tooltip still has it).
		var order []int
		for i, t := range ticks {
			if t.reset {
				order = append(order, i)
			}
		}
		for i, t := range ticks {
			if t.over && !t.reset {
				order = append(order, i)
			}
		}
		for i, t := range ticks {
			if !t.over && !t.reset {
				order = append(order, i)
			}
		}
		var placed [][2]float64
		for _, i := range order {
			t := &ticks[i]
			w := textWidth(t.label, 5.5) + 2
			// A label that would hang off either end of the bar turns inwards.
			if t.anchor == "start" && t.x+w > x1 {
				t.anchor = "end"
			} else if t.anchor == "end" && t.x-w < x0 {
				t.anchor = "start"
			}
			span := [2]float64{t.x - w, t.x}
			if t.anchor == "start" {
				span = [2]float64{t.x, t.x + w}
			}
			t.show = true
			for _, o := range placed {
				if span[0] < o[1] && o[0] < span[1] {
					t.show = false
				}
			}
			if t.show {
				placed = append(placed, span)
			}
		}
		for _, t := range ticks {
			writeQuotaTick(b, t.id, t.label, t.x, top, t.color, t.over, t.anchor, t.show)
		}
	}
	region(0, restTo, "Left after that: "+quotaPctText(restTo))
	writeQuotaRunway(b, r, x0, top)
	// "Now" — where left meets spent.
	b.WriteString(fmt.Sprintf(
		`<line data-quota-now="true" x1="%.2f" y1="%.2f" x2="%.2f" y2="%.2f" stroke="%s" stroke-width="1"/>`,
		pos(L), top-1, pos(L), top+quotaBarH+1, svgRGB(chartPalette.Text)))
	// The segments square off the track's rounded ends; re-round them with a
	// thin outline so the bar reads as one piece.
	b.WriteString(fmt.Sprintf(
		`<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="2" fill="none" stroke="%s" stroke-width="0.8"/>`,
		x0, top, x1-x0, quotaBarH, svgRGB(chartPalette.Panel)))
	return tips
}

// writeHatch stripes [x0, x1] of the bar with 45° lines over a darkened
// stretch, clipped by hand so it does not depend on SVG patterns or clip paths.
func writeHatch(b *strings.Builder, name string, x0, x1, top, bot float64, color [3]int, opacity float64) {
	if x1-x0 < 0.5 {
		return
	}
	h := bot - top
	b.WriteString(fmt.Sprintf(`<g data-quota-next="%s" stroke="%s" stroke-opacity="%.2f" stroke-width="1.3" stroke-linecap="butt">`, name, svgRGB(color), opacity))
	b.WriteString(fmt.Sprintf(`<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" fill="%s" fill-opacity="0.6" stroke="none"/>`,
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
// projection that would use up more than is left is drawn red at the bar's
// start; its label already carries the ✕.
func writeQuotaTick(b *strings.Builder, id, label string, px, top float64, color [3]int, over bool, anchor string, showLabel bool) {
	if over {
		color = dialRed
	}
	b.WriteString(fmt.Sprintf(
		`<line data-quota-tick="%s" data-quota-over="%t" x1="%.2f" y1="%.2f" x2="%.2f" y2="%.2f" stroke="%s" stroke-width="1.4" stroke-linecap="round"/>`,
		id, over, px, top-2.5, px, top+quotaBarH+2.5, svgRGB(color)))
	if !showLabel {
		return
	}
	dx := -1.5
	if anchor == "start" {
		dx = 1.5
	}
	b.WriteString(fmt.Sprintf(
		`<text x="%.2f" y="%.2f" text-anchor="%s" font-family="-apple-system,Helvetica,Arial,sans-serif" font-size="5.5" font-weight="700" fill="%s">%s</text>`,
		px+dx, top-3, anchor, svgRGB(color), svgTextEscape.Replace(label)))
}

// writeQuotaLegend names the two ends of the bar on the caption row and says
// what the colours mean.
func writeQuotaLegend(b *strings.Builder, xl, xr, y float64) {
	for _, it := range []struct {
		text   string
		x      float64
		anchor string
	}{
		{"◀ LEFT", xl, "start"},
		{"COLOUR = SPEED · STRIPES = NEXT", (xl + xr) / 2, "middle"},
		{"SPENT ▶", xr, "end"},
	} {
		b.WriteString(fmt.Sprintf(
			`<text x="%.2f" y="%.2f" text-anchor="%s" font-family="-apple-system,Helvetica,Arial,sans-serif" font-size="5.5" font-weight="600" letter-spacing="0.2" fill="%s">%s</text>`,
			it.x, y, it.anchor, svgRGB(chartPalette.Caption), it.text))
	}
}
