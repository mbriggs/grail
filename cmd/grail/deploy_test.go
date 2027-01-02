package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestDeploymentCheck(t *testing.T) {
	t.Parallel()
	c := cli{env: map[string]string{"GRAIL_ENV": "production", "GRAIL_ADDR": ":3000", "GRAIL_ALLOWED_HOSTS": "shop.example", "GRAIL_TRUSTED_PROXIES": "127.0.0.1/32", "RESET_KEY": strings.Repeat("ab", 32), "SECRET_KEY_BASE": strings.Repeat("ab", 32), "GRAIL_DEBUG_ERRORS": "", "GRAIL_RELOAD_VIEWS": ""}}
	if err := c.command(t.Context(), []string{"check", "--deploy"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	args := []string{"--deploy", "--json"}
	if err := c.checkDeploy(args, &out); err != nil || out.String() != "{\"passed\":true}\n" {
		t.Fatal(out.String(), err)
	}
	if err := c.checkDeploy(args[:1], &out); err != nil {
		t.Fatal(err)
	}
	if err := c.checkDeploy(nil, &out); err == nil {
		t.Fatal("missing flag")
	}
	out.Reset()
	c.env["GRAIL_ADDR"] = ""
	if err := c.checkDeploy(args, &out); err != nil || !strings.Contains(out.String(), `"warnings":["GRAIL_ADDR`) || !strings.Contains(out.String(), `"passed":true`) {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	if err := c.checkDeploy(args[:1], &out); err != nil || !strings.Contains(out.String(), "Warning: GRAIL_ADDR") {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	c.env["GRAIL_ADDR"], c.env["SECRET_KEY_BASE"] = ":3000", ""
	if err := c.checkDeploy(args, &out); err != nil || !strings.Contains(out.String(), `"warnings":["SECRET_KEY_BASE`) {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	c.env["SECRET_KEY_BASE"] = "private-value"
	if err := c.checkDeploy(args, &out); err == nil || !strings.Contains(err.Error(), "SECRET_KEY_BASE") || strings.Contains(out.String()+err.Error(), "private-value") {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	c.env["SECRET_KEY_BASE"] = strings.Repeat("ab", 32)
	if err := c.checkDeploy(args, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	c.env["RESET_KEY"] = "private-value"
	if err := c.checkDeploy(args, &out); err == nil || !strings.Contains(out.String(), `"passed":false`) || strings.Contains(out.String()+err.Error(), "private-value") {
		t.Fatal(out.String(), err)
	}
}
