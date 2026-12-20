// Command fixture simulates process boundaries without external services.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func main() {
	args := os.Args[1:]
	name := filepath.Base(os.Args[0])
	if os.Getenv("VERIFY_BREAK_STATIC") == "1" && (name == "golangci-lint" || name == "govulncheck" || name == "go" && args[0] == "vet") {
		fmt.Fprintln(os.Stderr, "fixture failure", name)
		os.Exit(1)
	}
	if name == "initdb" || name == "pg_ctl" {
		fmt.Println("setup chatter")
	}

	if name == "git" && slices.Contains(args, "rev-parse") {
		if strings.Contains(args[1], "prior") {
			fmt.Println("f77fbe824621e128f32f4d1d5ddad9c4cfc54263")
		} else {
			fmt.Println("42190d22ec60ffbf2933fad32e89fe8b04b11fcf")
		}
		return
	}
	if name == "java" {
		cfg := args[slices.Index(args, "-config")+1]
		if strings.TrimSuffix(cfg, ".cfg") != strings.TrimSuffix(args[len(args)-1], ".tla") {
			invariant := "Matches"
			if strings.Contains(cfg, "Fence") {
				invariant = "Owned"
			}
			fmt.Println("Invariant " + invariant + " is violated.")
			os.Exit(12)
		}
		fmt.Println("Model checking completed. No error has been found.\n1 distinct states found, 0 states left on queue")
		return
	}
	if name == "pgbouncer" {
		time.Sleep(time.Minute)
		return
	}
	if name == "psql" {
		fmt.Println("15")
		return
	}
	if name != "go" {
		return
	}
	if slices.Contains(args, "-list=^Fuzz") {
		fmt.Println(`{"Action":"output","Package":"p","Output":"FuzzOne"}`)
		return
	}
	if slices.Contains(args, "-fuzz=^FuzzOne$") {
		fmt.Println("fuzz: elapsed: 0s, gathering baseline coverage: 1/1 completed, now fuzzing with 1 workers\nfuzz: elapsed: 5s, execs: 20 (4/sec)")
		return
	}
	if args[0] == "list" {
		fmt.Println("github.com/mbriggs/grail/cache")
		return
	}
	if args[0] == "build" && slices.Contains(args, "-o") {
		if err := os.WriteFile(args[slices.Index(args, "-o")+1], []byte("binary"), 0600); err != nil {
			panic(err)
		}
	}
	if !slices.Contains(args, "-json") && !slices.Contains(args, "test2json") {
		return
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "-overlay=") {
			fmt.Println(`{"Action":"output","Test":"TestExample","Output":"bad state"}`)
			fmt.Println(`{"Action":"fail","Test":"TestExample"}`)
			os.Exit(1)
		}
	}
	if os.Getenv("PHASE") == "old" {
		for _, suite := range []string{"TestUpgrade", "TestPostgresUpgrade"} {
			if slices.Contains(args, "-test.run=^"+suite+"$") {
				if err := os.WriteFile(suite+".ready", nil, 0600); err != nil {
					panic(err)
				}
				time.Sleep(200 * time.Millisecond)
			}
		}
	}
	data, err := os.ReadFile(os.Getenv("EVENTS"))
	if err != nil {
		panic(err)
	}
	fmt.Print(string(data))
}
