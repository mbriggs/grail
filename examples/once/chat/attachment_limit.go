package chat

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

type AttachmentLimit int64

var sizePattern = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*([kmgt]?b)?$`)

// AttachmentSize accepts Once's binary units. Keep the one MiB default
// unless the operator explicitly chooses zero for unrestricted uploads.
func AttachmentSize(value string) (AttachmentLimit, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 1 << 20, nil
	}
	if m := sizePattern.FindStringSubmatch(strings.ToLower(value)); m != nil {
		n, _ := new(big.Rat).SetString(m[1])
		if n.Sign() == 0 {
			return 0, nil
		}
		shift := map[string]uint{"kb": 10, "mb": 20, "gb": 30, "tb": 40}
		bytes := new(big.Int).Lsh(n.Num(), shift[m[2]])
		bytes.Quo(bytes, n.Denom())
		if bytes.Sign() > 0 && bytes.IsInt64() && bytes.Int64() <= 1<<53-1 {
			return AttachmentLimit(bytes.Int64()), nil
		}
	}
	return 0, errors.New("invalid MAX_ATTACHMENT_SIZE: use bytes or a size such as 25MB")
}

// Label uses binary unit names in the browser.
func (l AttachmentLimit) Label() string {
	return l.label("iB")
}

// BotLabel matches Once's bot upload and webhook response units.
func (l AttachmentLimit) BotLabel() string {
	return l.label("B")
}

func (l AttachmentLimit) label(suffix string) string {
	if l == 0 {
		return "unlimited"
	}
	if l == 1 {
		return "1 byte"
	}
	if l < 1024 {
		return fmt.Sprintf("%d bytes", l)
	}
	size, unit := float64(l)/1024, 0
	for size >= 1024 {
		size /= 1024
		unit++
	}
	// Active Support rounds ties up to three significant digits.
	scale := math.Pow10(2 - int(math.Log10(size)))
	rounded := math.Round(size*scale) / scale
	return strconv.FormatFloat(rounded, 'f', -1, 64) + " " + string("KMGTPE"[unit]) + suffix
}
