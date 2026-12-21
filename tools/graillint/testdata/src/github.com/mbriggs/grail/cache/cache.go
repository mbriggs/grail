package cache

import "context"

func check(ctx context.Context, live bool, n int) {
	if live {
		panic("oops") // want "engine-panic"
	}
	//grail:panic documented constructor misuse
	panic("invalid")
}
func run(ctx context.Context, live bool, n int) {
	for live { // want "unbounded-loop"
		for i := 0; i < n; i++ {
		}
	}
	for { // want "unbounded-loop"
		select {
		case <-ctx.Done():
			continue
		}
	}
	//grail:loop daemon
	for {
		for { // want "unbounded-loop"
			func() { <-ctx.Done() }()
		}
	}
}
func exits(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		}
	}
}

var callback = func() {
	for { // want "unbounded-loop"
	}
}

func conditions(ctx context.Context, n int, live bool, ch chan int) {
	for n > 0 && live {
		n--
	}
	for n != 0 {
		n--
	}
	for n < 8 || live { // want "unbounded-loop"
		n++
	}
	for ctx.Err() == nil {
	}
	for {
		if err := ctx.Err(); err != nil {
			return
		}
	}
	for {
		if ctx.Err() != nil {
			return
		}
	}
	for { // want "unbounded-loop"
		if live {
			return
		}
		select {
		default:
		}
	}
	for range ch { // want "unbounded-loop"
	}
	//grail:loop daemon
	for range ch {
	}
}
