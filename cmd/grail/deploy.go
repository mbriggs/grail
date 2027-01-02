package main

import (
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/mbriggs/grail/web"
)

func (c cli) checkDeploy(args []string, w io.Writer) error {
	structured := slices.Equal(args, []string{"--deploy", "--json"})
	if !structured && !slices.Equal(args, []string{"--deploy"}) {
		return errors.New("usage: grail check --deploy [--json]")
	}
	_, err := web.Production(c.getenv)
	if key := c.getenv("RESET_KEY"); key != "" {
		if raw, e := hex.DecodeString(key); e != nil || len(raw) != 32 {
			err = errors.Join(err, errors.New("RESET_KEY must be a hex-encoded 32-byte key"))
		}
	}
	var warnings []string
	if key := c.getenv(secretEnv); key == "" {
		warnings = append(warnings, secretEnv+" isn't set. An app with generated sign-in, live updates or agents won't start without it")
	} else if len(key) < 32 {
		err = errors.Join(err, errors.New(secretEnv+" must have at least 32 bytes"))
	}
	err = errors.Join(err, checkPreviousSecrets(c.getenv(secretEnv), c.getenv(previousSecretEnv)))
	if c.getenv("GRAIL_ADDR") == "" {
		warnings = append(warnings, web.LocalAddressWarning)
	}
	if structured {
		result := struct {
			Error    string   `json:"error,omitempty"`
			Warnings []string `json:"warnings,omitempty"`
			Passed   bool     `json:"passed"`
		}{Passed: err == nil, Warnings: warnings}
		if err != nil {
			result.Error = err.Error()
		}
		data, e := json.Marshal(result)
		if e != nil {
			return e
		}
		_, e = w.Write(append(data, '\n'))
		return errors.Join(err, e)
	}
	if err == nil {
		_, err = fmt.Fprintln(w, "Deployment settings passed.")
	}
	for _, warning := range warnings {
		_, e := fmt.Fprintln(w, "Warning: "+warning)
		err = errors.Join(err, e)
	}
	return err
}

// A repeated secret stops the server, as it can't tell which one signs.
func checkPreviousSecrets(current, previous string) error {
	seen := map[string]bool{current: true}
	for _, secret := range strings.Fields(previous) {
		switch {
		case current == "":
			return errors.New(previousSecretEnv + " is set without " + secretEnv)
		case len(secret) < 32:
			return errors.New("each secret in " + previousSecretEnv + " must have at least 32 bytes")
		case seen[secret]:
			return errors.New(previousSecretEnv + " repeats a secret, or has the one in " + secretEnv)
		}
		seen[secret] = true
	}
	return nil
}
