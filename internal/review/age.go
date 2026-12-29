package review

import (
	"fmt"
	"time"
)

// Age says how long ago something was, such as "3d ago".
func Age(at, now time.Time) string {
	const (
		day   = 24 * time.Hour
		week  = 7 * day
		month = 30 * day
	)
	units := []struct {
		size time.Duration
		name string
	}{{month, "mo"}, {week, "w"}, {day, "d"}, {time.Hour, "h"}}
	elapsed := now.Sub(at)
	if elapsed < 45*time.Second {
		return "just now"
	}
	for _, unit := range units {
		if elapsed >= unit.size {
			return fmt.Sprintf("%d%s ago", elapsed/unit.size, unit.name)
		}
	}
	return fmt.Sprintf("%dm ago", elapsed/time.Minute)
}
