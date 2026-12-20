package paginate

import "testing"

func TestPageCount(t *testing.T) {
	if got := PageCount(10, 3); got != 4 {
		t.Fatalf("PageCount(10, 3) = %d, want 4", got)
	}
}
