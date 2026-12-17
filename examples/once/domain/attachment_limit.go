package domain

import (
	"errors"
	"fmt"
	"math/big"
	"regexp"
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

func (l AttachmentLimit) Label() string {
	if l == 0 {
		return "unlimited"
	}
	for i, unit := range []string{"TiB", "GiB", "MiB", "KiB"} {
		size := AttachmentLimit(1) << (40 - i*10)
		if l >= size {
			return fmt.Sprintf("%.3g %s", float64(l)/float64(size), unit)
		}
	}
	return fmt.Sprintf("%d bytes", l)
}
