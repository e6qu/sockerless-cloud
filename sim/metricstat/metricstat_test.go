package metricstat

import (
	"math"
	"testing"
)

func oneTo(n int) *Period {
	var p Period
	for i := n; i >= 1; i-- {
		p.Add(float64(i), 1)
	}
	return &p
}

func near(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("%s = %v, want %v", name, got, want)
	}
}

func raw(t *testing.T, p *Period) []Sample {
	t.Helper()
	sorted, ok := p.Raw()
	if !ok {
		t.Fatal("the period's raw values are hidden")
	}
	return sorted
}

func TestPeriodCombinesSamplesAndSets(t *testing.T) {
	var p Period
	p.Add(4, 1)
	p.Add(10, 3)
	p.AddSet(Set{Count: 2, Sum: 3, Min: 1, Max: 2})
	near(t, "Count", p.Count(), 6)
	near(t, "Sum", p.Sum(), 37)
	near(t, "Mean", p.Mean(), 37.0/6)
	near(t, "Min", p.Min(), 1)
	near(t, "Max", p.Max(), 10)
	if _, ok := p.Raw(); ok {
		t.Fatal("a set of unequal values must hide the raw values")
	}
}

func TestASetOfEqualValuesJoinsTheRawSamples(t *testing.T) {
	var p Period
	p.AddSet(Set{Count: 3, Sum: 15, Min: 5, Max: 5})
	p.AddSet(Set{Count: 1, Sum: 2, Min: 2, Max: 2})
	sorted := raw(t, &p)
	if len(sorted) != 2 || sorted[0] != (Sample{Value: 2, Weight: 1}) || sorted[1] != (Sample{Value: 5, Weight: 3}) {
		t.Fatalf("raw samples %+v", sorted)
	}
}

func TestEmptyPeriodHasNoRawValues(t *testing.T) {
	var p Period
	if !p.Empty() {
		t.Fatal("a new period is empty")
	}
	if _, ok := p.Raw(); ok {
		t.Fatal("an empty period has no raw values")
	}
	near(t, "Mean", p.Mean(), 0)
}

func TestPercentileIsTheLeastValueCoveringTheShare(t *testing.T) {
	sorted := raw(t, oneTo(100))
	near(t, "p99", Percentile(sorted, 99), 99)
	near(t, "p50", Percentile(sorted, 50), 50)
	near(t, "p100", Percentile(sorted, 100), 100)
	near(t, "p0", Percentile(sorted, 0), 1)
	near(t, "p99.5", Percentile(sorted, 99.5), 100)

	var weighted Period
	weighted.Add(1, 9)
	weighted.Add(1000, 1)
	near(t, "p90 weighted", Percentile(raw(t, &weighted), 90), 1)
	near(t, "p91 weighted", Percentile(raw(t, &weighted), 91), 1000)
}

func TestTrimmedByPercentile(t *testing.T) {
	sorted := raw(t, oneTo(10))
	count, sum := Trimmed(sorted, Range{Hi: Bound{Set: true, Percent: true, Value: 90}})
	near(t, "tc90", count, 9)
	near(t, "ts90", sum, 45)

	count, sum = Trimmed(sorted, Range{Hi: Bound{Set: true, Percent: true, Value: 95}})
	near(t, "tc95", count, 9.5)
	near(t, "ts95", sum, 45+5)

	count, sum = Trimmed(raw(t, oneTo(100)), Range{Lo: Bound{Set: true, Percent: true, Value: 2}, Hi: Bound{Set: true, Percent: true, Value: 98}})
	near(t, "TC(2%:98%)", count, 96)
	near(t, "TM(2%:98%)", sum/count, 50.5)
}

func TestTrimmedByValueExcludesTheLowerBound(t *testing.T) {
	var p Period
	for _, v := range []float64{100, 150, 151, 1000, 1001} {
		p.Add(v, 1)
	}
	count, sum := Trimmed(raw(t, &p), Range{Lo: Bound{Set: true, Value: 150}, Hi: Bound{Set: true, Value: 1000}})
	near(t, "TC(150:1000)", count, 2)
	near(t, "TS(150:1000)", sum, 1151)
}

func TestWinsorizedMovesOutliersToTheEdges(t *testing.T) {
	sorted := raw(t, oneTo(10))
	r := Range{Lo: Bound{Set: true, Percent: true, Value: 10}, Hi: Bound{Set: true, Percent: true, Value: 90}}
	near(t, "WM(10%:90%)", Winsorized(sorted, r), (1+44+9)/10.0)

	near(t, "wm90", Winsorized(sorted, Range{Hi: Bound{Set: true, Percent: true, Value: 90}}), (45+9)/10.0)

	byValue := Range{Lo: Bound{Set: true, Value: 3}, Hi: Bound{Set: true, Value: 8}}
	near(t, "WM(3:8)", Winsorized(sorted, byValue), (3*3+4+5+6+7+8+8*2)/10.0)
}

func TestPercentileRankIsExclusiveBelowAndInclusiveAbove(t *testing.T) {
	sorted := raw(t, oneTo(10))
	near(t, "PR(:3)", PercentileRank(sorted, Bound{}, Bound{Set: true, Value: 3}), 30)
	near(t, "PR(3:5)", PercentileRank(sorted, Bound{Set: true, Value: 3}, Bound{Set: true, Value: 5}), 20)
	near(t, "PR(9:)", PercentileRank(sorted, Bound{Set: true, Value: 9}, Bound{}), 10)
}
