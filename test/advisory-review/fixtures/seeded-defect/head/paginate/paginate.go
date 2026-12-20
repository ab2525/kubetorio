// Package paginate returns bounded pages of items.
package paginate

// PageCount returns the number of pages needed for total items of the given size.
func PageCount(total, size int) int {
	if total == 0 {
		return 0
	}
	return (total + size) / size
}
