package bootstrap

import "testing"

func TestParseSurfaces(t *testing.T) {
	for _, tc := range []struct {
		values []string
		want   Surfaces
	}{
		{[]string{"write"}, Surfaces{Write: true}},
		{[]string{"query"}, Surfaces{Query: true}},
		{[]string{"write", " query"}, Surfaces{Write: true, Query: true}},
	} {
		got, err := ParseSurfaces(tc.values)
		if err != nil || got != tc.want {
			t.Errorf("ParseSurfaces(%q) = %+v, %v; want %+v", tc.values, got, err, tc.want)
		}
	}
	for _, values := range [][]string{nil, {""}, {"read"}, {"write", "admin"}} {
		if _, err := ParseSurfaces(values); err == nil {
			t.Errorf("ParseSurfaces(%q): want error", values)
		}
	}
}

func TestParseWorkers(t *testing.T) {
	for _, tc := range []struct {
		values []string
		want   Workers
	}{
		{[]string{"relay"}, Workers{Relay: true}},
		{[]string{"projector"}, Workers{Projector: true}},
		{[]string{"relay", "projector"}, Workers{Relay: true, Projector: true}},
		{[]string{"partitions"}, Workers{Partitions: true}},
		{[]string{"relay", "partitions"}, Workers{Relay: true, Partitions: true}},
		{[]string{"holds"}, Workers{Holds: true}},
		{[]string{"scheduler"}, Workers{Scheduler: true}},
		{[]string{"holds", "scheduler"}, Workers{Holds: true, Scheduler: true}},
		{[]string{"closing"}, Workers{Closing: true}},
		{[]string{"holds", "closing"}, Workers{Holds: true, Closing: true}},
	} {
		got, err := ParseWorkers(tc.values)
		if err != nil || got != tc.want {
			t.Errorf("ParseWorkers(%q) = %+v, %v; want %+v", tc.values, got, err, tc.want)
		}
	}
	for _, values := range [][]string{nil, {"fees"}} {
		if _, err := ParseWorkers(values); err == nil {
			t.Errorf("ParseWorkers(%q): want error", values)
		}
	}
}
