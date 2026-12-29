package review_test

import (
	"testing"
	"time"

	"github.com/ek-hystax/porthole/internal/review"
)

func TestAge(t *testing.T) {
	t.Parallel()
	const day = 24 * time.Hour
	tests := []struct {
		elapsed time.Duration
		want    string
	}{
		{-time.Minute, "just now"}, // the clock of GitHub may be ahead
		{0, "just now"},
		{45*time.Second - 1, "just now"},
		{45 * time.Second, "0m ago"},
		{time.Hour - 1, "59m ago"},
		{time.Hour, "1h ago"},
		{day - 1, "23h ago"},
		{day, "1d ago"},
		{7*day - 1, "6d ago"},
		{7 * day, "1w ago"},
		{30*day - 1, "4w ago"},
		{30 * day, "1mo ago"},
		{400 * day, "13mo ago"},
	}
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	for _, tt := range tests {
		t.Run(tt.elapsed.String(), func(t *testing.T) {
			t.Parallel()
			if got := review.Age(now.Add(-tt.elapsed), now); got != tt.want {
				t.Errorf("Age() = %q, want %q", got, tt.want)
			}
		})
	}
}
