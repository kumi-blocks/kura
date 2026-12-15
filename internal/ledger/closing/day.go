package closing

import "time"

const (
	dayLayout = "2006-01-02"
	// maxMidnightGap bounds the clock jump a zone may make at midnight when daylight saving starts.
	maxMidnightGap = 3 * time.Hour
)

// ReadDayOf returns the civil day of t in loc, kept as midnight UTC of that date.
func ReadDayOf(t time.Time, loc *time.Location) time.Time {
	local := t.In(loc)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

// ComputeDayBounds returns the instants the civil day starts and ends in loc. A day with a daylight
// saving transition lasts 23 or 25 hours, and the end of a day is always the start of the next.
func ComputeDayBounds(day time.Time, loc *time.Location) (startsAt, endsAt time.Time) {
	return findStartOfDay(day, loc), findStartOfDay(AddDays(day, 1), loc)
}

// findStartOfDay returns the first instant of day in loc. Where daylight saving skips midnight, the day starts
// when the clock jumps, which time.Date does not give: it reads the skipped midnight in the zone before the jump.
func findStartOfDay(day time.Time, loc *time.Location) time.Time {
	y, m, d := day.Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, loc)
	if !ReadDayOf(start, loc).Before(day) {
		return start.UTC()
	}
	before, within := start, start.Add(maxMidnightGap)
	for within.Sub(before) > time.Second {
		mid := before.Add(within.Sub(before) / 2).Truncate(time.Second)
		if ReadDayOf(mid, loc).Before(day) {
			before = mid
		} else {
			within = mid
		}
	}
	return within.UTC()
}

func AddDays(day time.Time, n int) time.Time {
	return day.AddDate(0, 0, n)
}

func FormatDay(day time.Time) string {
	return day.Format(dayLayout)
}
