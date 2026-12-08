package main

import "testing"

// cwSlotsOldestFirst reads a row of the documentation's tables, oldest period
// first: 0 is a non-breaching datapoint, X a breaching one, - a missing one.
func cwSlotsOldestFirst(row string) []cwSlot {
	var out []cwSlot
	for i := len(row) - 1; i >= 0; i-- {
		switch row[i] {
		case '0':
			out = append(out, cwSlot{present: true})
		case 'X':
			out = append(out, cwSlot{present: true, breaches: true})
		case '-':
			out = append(out, cwSlot{})
		}
	}
	return out
}

// TestCWEvaluateSlotsDocumentedTables runs both tables of the
// cloudwatch-alarms-and-missing-data page: three evaluation periods over a
// five-period range, with 3 and with 2 datapoints to alarm.
func TestCWEvaluateSlotsDocumentedTables(t *testing.T) {
	const retained = "retained"
	rows := []struct {
		datapoints                               string
		m                                        int
		missing, ignore, breaching, notBreaching string
	}{
		{"0-X-X", 3, "OK", "OK", "OK", "OK"},
		{"0----", 3, "OK", "OK", "OK", "OK"},
		{"-----", 3, "INSUFFICIENT_DATA", retained, "ALARM", "OK"},
		{"0XX-X", 3, "ALARM", "ALARM", "ALARM", "ALARM"},
		{"--X--", 3, "ALARM", retained, "ALARM", "OK"},
		{"0-X-X", 2, "ALARM", "ALARM", "ALARM", "ALARM"},
		{"00X0X", 2, "ALARM", "ALARM", "ALARM", "ALARM"},
		{"0-X--", 2, "OK", "OK", "ALARM", "OK"},
		{"----0", 2, "OK", "OK", "ALARM", "OK"},
		{"---X-", 2, "ALARM", retained, "ALARM", "OK"},
	}
	for _, r := range rows {
		for treat, want := range map[string]string{
			"missing": r.missing, "ignore": r.ignore,
			"breaching": r.breaching, "notBreaching": r.notBreaching,
		} {
			if got, _, _ := cwEvaluateSlots(cwSlotsOldestFirst(r.datapoints), 3, r.m, treat, retained); got != want {
				t.Errorf("%s with M=%d under %s: state %s, want %s", r.datapoints, r.m, treat, got, want)
			}
		}
	}
}
