package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"go/token"
	"io"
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
