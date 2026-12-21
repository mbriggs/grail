package reporttest

import (
	"testing"
	"time"
)

// Exercise each set of expected IDs using simple half-open instant comparisons.
func TestProductIntervals(t *testing.T) {
	for name, run := range map[string]func(Products, *testing.T){
		"weeks":    Products.WeeklyProductReports,
		"calendar": Products.CalendarProductReports,
		"handoff":  Products.FridayHandoff,
		"weekend":  Products.WeekendArrivals,
	} {
		t.Run(name, func(t *testing.T) {
			var instants []time.Time
			run(Products{
				Insert: func(at time.Time) int64 {
					instants = append(instants, at)
					return int64(len(instants))
				},
				Query: func(start, end time.Time) []int64 {
					var ids []int64
					for i, at := range instants {
						if !at.Before(start) && at.Before(end) {
							ids = append(ids, int64(i+1))
						}
					}
					return ids
				},
			}, t)
		})
	}
}
