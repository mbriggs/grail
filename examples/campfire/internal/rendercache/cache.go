// Package rendercache divides the process budget between linked bodies
// and complete cards. Separate stores keep their key spaces independent.
package rendercache

import (
	"html/template"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/cache/memory"
)

// New gives one store half the configured MiB, including half of an odd MiB.
func New() *memory.Store[template.HTML] {
	mb := 64
	if value, ok := os.LookupEnv("CAMPFIRE_RESPONSE_CACHE_MB"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < 0 || n > math.MaxInt>>20 {
			n = 0
		}
		mb = n
	}
	return memory.New[template.HTML](mb * (1 << 19))
}
