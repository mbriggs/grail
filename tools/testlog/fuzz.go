package testlog

import (
	"bufio"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"go/token"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// listFuzz reads go test -json -list '^Fuzz'. Only the compiled test
// binary knows the active targets for this toolchain and build profile.
func listFuzz(in io.Reader, out io.Writer) error {
	dec := jsontext.NewDecoder(in)
	for {
		var e testEvent
		if err := json.UnmarshalDecode(dec, &e); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		name := strings.TrimSpace(e.Output)
		if e.Action == "output" && e.Package != "" && e.Test == "" && strings.HasPrefix(name, "Fuzz") && token.IsIdentifier(name) {
			if _, err := fmt.Fprintf(out, "%s\t%s\n", e.Package, name); err != nil {
				return err
			}
		}
	}
}

// Go's execs counter includes one call for every input in the warmup
// corpus. A successful run can reach that count without mutating anything.
func countFuzz(in io.Reader, out io.Writer) error {
	warmup := regexp.MustCompile(`^fuzz: elapsed: [^,]+, (?:gathering baseline coverage|testing seed corpus): ([0-9]+)/([0-9]+) completed, now fuzzing with [1-9][0-9]* workers$`)
	progress := regexp.MustCompile(`^fuzz: elapsed: [^,]+, execs: ([0-9]+) `)
	var seeds, total uint64
	scanner := bufio.NewScanner(in)
	for scanner.Scan() {
		line := scanner.Text()
		if match := warmup.FindStringSubmatch(line); match != nil {
			if seeds != 0 || match[1] != match[2] {
				return fmt.Errorf("testlog: inconsistent fuzz warmup")
			}
			n, err := strconv.ParseUint(match[2], 10, 64)
			if err != nil {
				return err
			}
			seeds = n
		}
		if match := progress.FindStringSubmatch(line); match != nil {
			n, err := strconv.ParseUint(match[1], 10, 64)
			if err != nil {
				return err
			}
			total = n
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if seeds == 0 || total <= seeds {
		return fmt.Errorf("testlog: %d executions for %d seeds, no confirmed mutations", total, seeds)
	}
	_, err := fmt.Fprintln(out, total-seeds)
	return err
}
