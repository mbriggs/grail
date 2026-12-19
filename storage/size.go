package storage

import (
	"math"
	"strconv"
)

// HumanSize formats a byte count like Rails' English number_to_human_size.
// Units start at powers of 1024. Scaled values use three significant digits.
func HumanSize(bytes int64) string {
	if bytes == 1 {
		return "1 Byte"
	}
	n := float64(bytes)
	// Choose the unit before float rounding can cross a power of 1024.
	units := [...]string{"Bytes", "KB", "MB", "GB", "TB", "PB", "EB"}
	unit := 0
	for bytes <= -1024 || bytes >= 1024 {
		bytes /= 1024
		n /= 1024
		unit++
	}
	if unit == 0 {
		return strconv.FormatInt(bytes, 10) + " " + units[unit]
	}
	scale := math.Pow10(2 - int(math.Log10(math.Abs(n))))
	return strconv.FormatFloat(math.Round(n*scale)/scale, 'f', -1, 64) + " " + units[unit]
}
