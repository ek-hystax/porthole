package review_test

import (
	"testing"

	"github.com/ek-hystax/porthole/internal/review"
)

func TestTotalOfFiles(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		files review.Files
		want  int
	}{
		"every file is listed":   {review.Files{Viewed: 1, Listed: 3, Changed: 4}, 3},
		"some files are missing": {review.Files{Viewed: 1, Listed: 1000, Changed: 1500, More: true}, 1500},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := tt.files.Total(); got != tt.want {
				t.Errorf("got %d, want %d", got, tt.want)
			}
		})
	}
}
