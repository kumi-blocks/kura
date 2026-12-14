package partition

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const monthSuffixLayout = "_y%04dm%02d"

var monthSuffixPattern = regexp.MustCompile(`^_y([0-9]{4})m([0-9]{2})$`)

func truncateToMonth(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func buildPartitionName(parent string, month time.Time) string {
	return parent + fmt.Sprintf(monthSuffixLayout, month.Year(), int(month.Month()))
}

func parsePartitionMonth(parent, name string) (time.Time, bool) {
	suffix, ok := strings.CutPrefix(name, parent)
	if !ok {
		return time.Time{}, false
	}
	match := monthSuffixPattern.FindStringSubmatch(suffix)
	if match == nil {
		return time.Time{}, false
	}
	year, _ := strconv.Atoi(match[1])
	month, _ := strconv.Atoi(match[2])
	if month < 1 || month > 12 {
		return time.Time{}, false
	}
	return time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC), true
}

func listMissingMonths(existing map[time.Time]bool, now time.Time, horizon int) []time.Time {
	current := truncateToMonth(now)
	var missing []time.Time
	for i := 0; i <= horizon; i++ {
		month := current.AddDate(0, i, 0)
		if !existing[month] {
			missing = append(missing, month)
		}
	}
	return missing
}

// countHorizonMonths says how many months after the current one are covered without a gap; -1 means the current
// month itself has no partition and its rows go to DEFAULT.
func countHorizonMonths(existing map[time.Time]bool, now time.Time) int {
	month := truncateToMonth(now)
	horizon := -1
	for existing[month] {
		horizon++
		month = month.AddDate(0, 1, 0)
	}
	return horizon
}
