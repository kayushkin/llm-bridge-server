package messages

import "fmt"

// pageLimit is the number of rows a list returns: requested, or defaultRows
// when the caller sent none. A limit above maximumRows is an error that names
// the maximum, never a quiet cap: a caller that pages until a short page would
// read a capped page as the last one and stop with rows unread.
func pageLimit(requested, defaultRows, maximumRows int) (int, error) {
	if requested <= 0 {
		return defaultRows, nil
	}
	if requested > maximumRows {
		return 0, fmt.Errorf("%w: limit must be at most %d, got %d", ErrInvalid, maximumRows, requested)
	}
	return requested, nil
}
