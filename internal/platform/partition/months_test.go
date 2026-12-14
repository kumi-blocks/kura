package partition

import (
	"slices"
	"testing"
	"time"
)

func month(year int, m time.Month) time.Time {
	return time.Date(year, m, 1, 0, 0, 0, 0, time.UTC)
}

func buildMonths(months ...time.Time) map[time.Time]bool {
	set := make(map[time.Time]bool, len(months))
	for _, m := range months {
		set[m] = true
	}
	return set
}

func TestBuildAndParsePartitionName(t *testing.T) {
	name := buildPartitionName("transactions", month(2028, time.January))
	if name != "transactions_y2028m01" {
		t.Fatalf("buildPartitionName = %q", name)
	}
	got, ok := parsePartitionMonth("transactions", name)
	if !ok || !got.Equal(month(2028, time.January)) {
		t.Errorf("parsePartitionMonth(%q) = %v, %v", name, got, ok)
	}
	for _, rejected := range []string{"transactions_default", "transactions_y2028m13", "entries_y2028m01", "transactions_x_y2028m01", "transactions_y2028m01_old"} {
		if _, ok := parsePartitionMonth("transactions", rejected); ok {
			t.Errorf("parsePartitionMonth(%q): want rejected", rejected)
		}
	}
}

func TestListMissingMonths(t *testing.T) {
	now := time.Date(2027, time.October, 31, 22, 0, 0, 0, time.FixedZone("BRT", -3*3600))
	existing := buildMonths(month(2027, time.November), month(2027, time.December), month(2028, time.February))
	got := listMissingMonths(existing, now, 4)
	want := []time.Time{month(2028, time.January), month(2028, time.March)}
	if !slices.EqualFunc(got, want, time.Time.Equal) {
		t.Errorf("listMissingMonths = %v, want %v", got, want)
	}
	if got := listMissingMonths(existing, now, 1); len(got) != 0 {
		t.Errorf("want nothing missing within one month, got %v", got)
	}
}

func TestCountHorizonMonths(t *testing.T) {
	now := time.Date(2027, time.November, 2, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		existing map[time.Time]bool
		want     int
	}{
		{"current month missing", buildMonths(month(2027, time.December)), -1},
		{"only current month", buildMonths(month(2027, time.November)), 0},
		{"gap stops the count", buildMonths(month(2027, time.November), month(2027, time.December), month(2028, time.February)), 1},
		{"past months ignored", buildMonths(month(2027, time.October), month(2027, time.November), month(2027, time.December), month(2028, time.January)), 2},
	} {
		if got := countHorizonMonths(tc.existing, now); got != tc.want {
			t.Errorf("%s: countHorizonMonths = %d, want %d", tc.name, got, tc.want)
		}
	}
}
