package calendar

import (
	"errors"
	"math/big"
	"strings"
	"time"
)

// Decompose splits elapsed time into calendar units for display. It uses
// average years and months and 24-hour days. Use Elapsed for timer arithmetic.
func Decompose(elapsed time.Duration) Duration {
	var d Duration
	for _, u := range units {
		if elapsed == 0 {
			break
		}
		if u.name == "nanoseconds" {
			d.parts = append(d.parts, part{u.name, int64(elapsed)})
			break
		}
		size := time.Duration(u.seconds) * time.Second
		if n := elapsed / size; n != 0 {
			d.parts = append(d.parts, part{u.name, int64(n) * scale})
			elapsed %= size
		}
	}
	return d
}

// Approximate converts to elapsed time using the same averages as Decompose.
// For an actual date, apply Since to the start and subtract the start.
func (d Duration) Approximate() (time.Duration, error) {
	var total big.Int
	if err := d.addNanoseconds(&total); err != nil {
		return 0, err
	}
	if !total.IsInt64() {
		return 0, errors.New("calendar: duration exceeds time.Duration range")
	}
	return time.Duration(total.Int64()), nil
}

// Compare returns -1, 0 or 1 according to the durations' average lengths,
// using the same unit values as Approximate without its time.Duration limit.
// Equal lengths can produce different deadlines. Compare the results of
// Since instead when the starting date matters.
func (d Duration) Compare(other Duration) (int, error) {
	var left, right big.Int
	if err := d.addNanoseconds(&left); err != nil {
		return 0, err
	}
	if err := other.addNanoseconds(&right); err != nil {
		return 0, err
	}
	return left.Cmp(&right), nil
}

func (d Duration) addNanoseconds(total *big.Int) error {
	if d.overflow {
		return errors.New("calendar: duration overflow")
	}
	// A year count can exceed 292 years before an opposing part cancels
	// it. Accumulate exact nanoseconds and range check only the final sum.
	var term big.Int
	for _, p := range d.parts {
		if err := p.validate(); err != nil {
			return err
		}
		term.Mul(big.NewInt(p.amount), big.NewInt(p.definition().seconds))
		total.Add(total, &term)
	}
	return nil
}

// String describes the original parts in descending unit order, as in
// ActiveSupport::Duration#inspect. Use Decompose for a compact elapsed time.
func (d Duration) String() string {
	if d.overflow {
		return "duration overflow"
	}
	if len(d.parts) == 0 {
		return "0 seconds"
	}
	words := make([]string, 0, len(d.parts))
	for _, u := range units {
		for _, p := range d.parts {
			if p.unit != u.name {
				continue
			}
			label := u.name
			if label == "nanoseconds" {
				label = "seconds"
			}
			if p.amount == scale {
				label = strings.TrimSuffix(label, "s")
			}
			words = append(words, decimal(p.amount, -1)+" "+label)
			break
		}
	}
	if len(words) <= 2 {
		return strings.Join(words, " and ")
	}
	last := len(words) - 1
	return strings.Join(words[:last], ", ") + ", and " + words[last]
}
