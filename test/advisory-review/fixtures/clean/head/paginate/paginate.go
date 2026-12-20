// Package paginate returns bounded pages of items.
package paginate

// PageCount returns the number of pages needed for total items of the given
// size. size must be positive.
func PageCount(total, size int) int {
	return (total + size - 1) / size
}
