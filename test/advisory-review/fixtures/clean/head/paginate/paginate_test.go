package paginate

import "testing"

func TestPageCount(t *testing.T) {
	tests := []struct {
		name  string
		total int
		size  int
		want  int
	}{
		{name: "partial page", total: 10, size: 3, want: 4},
		{name: "exact multiple", total: 9, size: 3, want: 3},
		{name: "size one", total: 5, size: 1, want: 5},
		{name: "empty", total: 0, size: 10, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := PageCount(tt.total, tt.size); got != tt.want {
				t.Fatalf("PageCount(%d, %d) = %d, want %d", tt.total, tt.size, got, tt.want)
			}
		})
	}
}
