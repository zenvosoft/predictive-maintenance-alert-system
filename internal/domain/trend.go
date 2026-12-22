package domain

import (
	"math"
	"sort"
	"time"
)

// Trend describes how the values of a point develop. It is calculated from one
// value per day, the median of that day, so that many readings on one day do not
// count more than few on another.
type Trend struct {
	Days   int64     `json:"days"`  // days with readings
	Slope  float64   `json:"slope"` // per day
	Level  float64   `json:"level"` // on the trend line at End
	End    time.Time `json:"end"`   // last day with readings
	Start  time.Time `json:"start"`
	Rising bool      `json:"rising"` // significant, not only noise
	// Days from End until the trend line reaches the alarm limit, only when
	// Rising. Early and Late are the limits of the 90 % range of the slope;
	// Late is 0 when the lower limit of the slope is not above zero.
	Left  float64 `json:"left"`
	Early float64 `json:"early"`
	Late  float64 `json:"late"`
}

// PerWeek is the change in one week.
func (t Trend) PerWeek() float64 { return t.Slope * 7 }

// Reach is the day on which the alarm limit is expected.
func (t Trend) Reach() time.Time { return t.End.Add(time.Duration(t.Left * 24 * float64(time.Hour))) }

// sample is a judged value at a time.
type sample struct {
	at time.Time
	v  float64
}

// daily reduces samples, oldest first, to the median of each local day.
func daily(list []sample) []sample {
	var out []sample
	for i := 0; i < len(list); {
		y, m, d := list[i].at.Local().Date()
		day := time.Date(y, m, d, 12, 0, 0, 0, time.Local)
		var v []float64
		for ; i < len(list); i++ {
			if a, b, c := list[i].at.Local().Date(); a != y || b != m || c != d {
				break
			}
			v = append(v, list[i].v)
		}
		out = append(out, sample{day, median(v)})
	}
	return out
}

// median sorts its argument.
func median(v []float64) float64 {
	n := len(v)
	if n == 0 {
		return 0
	}
	sort.Float64s(v)
	if n%2 == 1 {
		return v[n/2]
	}
	return (v[n/2-1] + v[n/2]) / 2
}

// z95 is the standard normal value that 95 % of all values stay below.
const z95 = 1.6449

// trendOf fits a line through daily values and tests whether they really rise.
//
//	Slope (Theil and Sen): the median of the slopes between all pairs of days.
//	One wrong reading hardly moves it.
//	Test (Mann and Kendall): S = number of rising pairs - falling pairs,
//	Var = (n(n-1)(2n+5) - sum over ties t(t-1)(2t+5)) / 18, Z = (S-1)/sqrt(Var).
//	The values rise if Z > 1.645, which noise alone reaches in 5 % of cases.
//	Time left: (alarm limit - level of the line today) / slope.
//	Range: the slopes at the ranks (N -/+ 1.645 x sqrt(Var)) / 2 of N pairs.
func trendOf(days []sample, minDays int, alarm float64) Trend {
	n := len(days)
	if n == 0 {
		return Trend{}
	}
	t := Trend{Days: int64(n), Start: days[0].at, End: days[n-1].at, Level: days[n-1].v}
	if n < max(minDays, 4) {
		return t
	}
	x := func(i int) float64 { return days[i].at.Sub(days[0].at).Hours() / 24 }
	var slopes []float64
	s := 0
	for i := range days {
		for j := i + 1; j < n; j++ {
			d := days[j].v - days[i].v
			slopes = append(slopes, d/(x(j)-x(i)))
			switch {
			case d > 0:
				s++
			case d < 0:
				s--
			}
		}
	}
	ties := map[float64]int{}
	for _, d := range days {
		ties[d.v]++
	}
	spread := float64(n * (n - 1) * (2*n + 5))
	for _, k := range ties {
		spread -= float64(k * (k - 1) * (2*k + 5))
	}
	spread = math.Sqrt(spread / 18)
	t.Slope = median(slopes)
	rest := make([]float64, n)
	for i, d := range days {
		rest[i] = d.v - t.Slope*x(i)
	}
	t.Level = median(rest) + t.Slope*x(n-1)
	t.Rising = s > 0 && spread > 0 && float64(s-1)/spread > z95 && t.Slope > 0
	if !t.Rising {
		return t
	}
	pairs := float64(len(slopes)) // slopes are sorted now
	rank := func(r float64) float64 { return slopes[min(max(int(math.Round(r)), 0), len(slopes)-1)] }
	low, high := rank((pairs-z95*spread)/2-1), rank((pairs+z95*spread)/2)
	if gap := alarm - t.Level; gap > 0 {
		t.Left, t.Early = gap/t.Slope, gap/high
		if low > 0 {
			t.Late = gap / low
		}
	}
	return t
}
