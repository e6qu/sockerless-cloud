// Package metricstat computes the statistics a cloud reports for one period
// of a metric: sample count, sum, mean, minimum and maximum over raw values and
// pre-aggregated statistic sets, and the percentile, trimmed, winsorized and
// rank statistics that need the raw values themselves.
package metricstat

import (
	"math"
	"sort"
)

// Sample is a raw value observed Weight times.
type Sample struct {
	Value  float64
	Weight float64
}

// Set is a pre-aggregated statistic set: how many samples it summarizes, their
// sum, and the least and greatest of them.
type Set struct {
	Count float64
	Sum   float64
	Min   float64
	Max   float64
}

// Period holds the samples and statistic sets one period collected.
type Period struct {
	samples []Sample
	sets    []Set
	sorted  bool
}

// Add records value observed weight times; a non-positive weight records
// nothing.
func (p *Period) Add(value, weight float64) {
	if weight <= 0 {
		return
	}
	p.samples = append(p.samples, Sample{Value: value, Weight: weight})
	p.sorted = false
}

// AddSet records a statistic set. A set whose values must all be equal — its
// minimum equals its maximum and its sum is that value times its count — is
// the same as that value observed count times, and joins the raw samples.
func (p *Period) AddSet(s Set) {
	if s.Count <= 0 {
		return
	}
	if s.Min == s.Max && s.Sum == s.Min*s.Count {
		p.Add(s.Min, s.Count)
		return
	}
	p.sets = append(p.sets, s)
}

// Empty reports whether the period collected nothing.
func (p *Period) Empty() bool { return len(p.samples) == 0 && len(p.sets) == 0 }

func (p *Period) Count() float64 {
	total := 0.0
	for _, s := range p.samples {
		total += s.Weight
	}
	for _, s := range p.sets {
		total += s.Count
	}
	return total
}

func (p *Period) Sum() float64 {
	total := 0.0
	for _, s := range p.samples {
		total += s.Value * s.Weight
	}
	for _, s := range p.sets {
		total += s.Sum
	}
	return total
}

// Mean is Sum over Count, or zero for an empty period.
func (p *Period) Mean() float64 {
	n := p.Count()
	if n == 0 {
		return 0
	}
	return p.Sum() / n
}

func (p *Period) Min() float64 {
	out := math.Inf(1)
	for _, s := range p.samples {
		out = math.Min(out, s.Value)
	}
	for _, s := range p.sets {
		out = math.Min(out, s.Min)
	}
	if math.IsInf(out, 1) {
		return 0
	}
	return out
}

func (p *Period) Max() float64 {
	out := math.Inf(-1)
	for _, s := range p.samples {
		out = math.Max(out, s.Value)
	}
	for _, s := range p.sets {
		out = math.Max(out, s.Max)
	}
	if math.IsInf(out, -1) {
		return 0
	}
	return out
}

// Raw returns the period's samples in ascending order of value, and false
// when a statistic set hides values the distribution statistics need.
func (p *Period) Raw() ([]Sample, bool) {
	if len(p.sets) > 0 || len(p.samples) == 0 {
		return nil, false
	}
	if !p.sorted {
		sort.SliceStable(p.samples, func(i, j int) bool { return p.samples[i].Value < p.samples[j].Value })
		p.sorted = true
	}
	return p.samples, true
}

func totalWeight(sorted []Sample) float64 {
	total := 0.0
	for _, s := range sorted {
		total += s.Weight
	}
	return total
}

// Percentile returns the least value that at least pct percent of the
// weight lies at or below, over samples in ascending order.
func Percentile(sorted []Sample, pct float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	target := pct / 100 * totalWeight(sorted)
	cumulative := 0.0
	for _, s := range sorted {
		cumulative += s.Weight
		if cumulative >= target-1e-9*math.Max(1, target) {
			return s.Value
		}
	}
	return sorted[len(sorted)-1].Value
}

// Bound is one end of a range: a percentile of the samples or a value of the
// metric. An unset bound leaves that end open.
type Bound struct {
	Set     bool
	Percent bool
	Value   float64
}

// Range selects samples between two bounds. Percentile bounds cut the
// ordered weight, so a cut through a sample keeps the part of its weight
// inside; value bounds keep the samples above Lo and at or below Hi.
type Range struct {
	Lo, Hi Bound
}

// Trimmed returns the weight and the weighted sum of the samples inside r.
func Trimmed(sorted []Sample, r Range) (count, sum float64) {
	for i, part := range split(sorted, r) {
		count += part.inside
		sum += part.inside * sorted[i].Value
	}
	return count, sum
}

// Winsorized returns the mean of the samples once every value outside r is
// moved to the edge of r it lies beyond.
func Winsorized(sorted []Sample, r Range) float64 {
	total := totalWeight(sorted)
	if total == 0 {
		return 0
	}
	lo, hi := edgeValue(sorted, r.Lo, true), edgeValue(sorted, r.Hi, false)
	sum := 0.0
	for i, part := range split(sorted, r) {
		sum += part.below*lo + part.inside*sorted[i].Value + part.above*hi
	}
	return sum / total
}

// PercentileRank returns the percentage of the weight whose value lies above
// lo and at or below hi; an unset bound leaves that end open.
func PercentileRank(sorted []Sample, lo, hi Bound) float64 {
	total := totalWeight(sorted)
	if total == 0 {
		return 0
	}
	in := 0.0
	for _, s := range sorted {
		if (!lo.Set || s.Value > lo.Value) && (!hi.Set || s.Value <= hi.Value) {
			in += s.Weight
		}
	}
	return 100 * in / total
}

// parts divides a sample's weight among the stretches below, inside and
// above a range.
type parts struct{ below, inside, above float64 }

func split(sorted []Sample, r Range) []parts {
	out := make([]parts, len(sorted))
	if r.Lo.Percent || r.Hi.Percent {
		total := totalWeight(sorted)
		low, high := 0.0, total
		if r.Lo.Set {
			low = r.Lo.Value / 100 * total
		}
		if r.Hi.Set {
			high = r.Hi.Value / 100 * total
		}
		start := 0.0
		for i, s := range sorted {
			end := start + s.Weight
			below := math.Max(0, math.Min(end, low)-start)
			above := math.Max(0, end-math.Max(start, high))
			out[i] = parts{below: below, above: above, inside: math.Max(0, s.Weight-below-above)}
			start = end
		}
		return out
	}
	for i, s := range sorted {
		switch {
		case r.Lo.Set && s.Value <= r.Lo.Value:
			out[i].below = s.Weight
		case r.Hi.Set && s.Value > r.Hi.Value:
			out[i].above = s.Weight
		default:
			out[i].inside = s.Weight
		}
	}
	return out
}

// edgeValue is the value a bound stands for: the percentile it names or its
// own value, or the extreme sample when it is unset.
func edgeValue(sorted []Sample, b Bound, low bool) float64 {
	switch {
	case !b.Set && low:
		return sorted[0].Value
	case !b.Set:
		return sorted[len(sorted)-1].Value
	case b.Percent:
		return Percentile(sorted, b.Value)
	}
	return b.Value
}
