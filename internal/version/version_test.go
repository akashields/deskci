package version

import (
	"testing"
	"time"
)

func TestFormatBuildNumber(t *testing.T) {
	counters := map[string]int{}
	nextRev := func(key string) (int, error) {
		counters[key]++
		return counters[key], nil
	}

	day1 := time.Date(2026, 12, 28, 15, 30, 0, 0, time.UTC)
	day2 := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)

	vars := map[string]string{"Major": "27", "Minor": "1"}
	tmpl := "$(Major).$(Minor).$(Date:yyyyMMdd)$(Rev:r)"

	bn1, r1, err := Format(tmpl, vars, day1, nextRev)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if bn1 != "27.1.202612281" || r1 != 1 {
		t.Fatalf("got %q (rev %d), want 27.1.202612281 (rev 1)", bn1, r1)
	}

	bn2, r2, err := Format(tmpl, vars, day1, nextRev)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if bn2 != "27.1.202612282" || r2 != 2 {
		t.Fatalf("got %q (rev %d), want 27.1.202612282 (rev 2)", bn2, r2)
	}

	// Next day should reset revision back to 1
	bn3, r3, err := Format(tmpl, vars, day2, nextRev)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if bn3 != "27.1.202612291" || r3 != 1 {
		t.Fatalf("got %q (rev %d), want 27.1.202612291 (rev 1)", bn3, r3)
	}

	// Padded revision $(Rev:rrr)
	bn4, _, err := Format("1.0.$(Date:yyyyMMdd).$(Rev:rrr)", nil, day2, nextRev)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if bn4 != "1.0.20261229.001" {
		t.Fatalf("got %q, want 1.0.20261229.001", bn4)
	}
}
