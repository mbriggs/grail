package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestJobHelpNeverConnects(t *testing.T) {
	for _, op := range []string{"jobs:pause", "jobs:resume", "jobs:clear-ready", "jobs:retry"} {
		var out bytes.Buffer
		if err := jobs(t.Context(), "invalid connection string", []string{op, "--help"}, &out); err != nil || !strings.Contains(out.String(), op) {
			t.Errorf("%s: %v %q", op, err, out.String())
		}
	}
}

func TestServerAddress(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	t.Setenv("GRAIL_ADDR", "localhost:4567")
	for name, data := range map[string]string{"go.mod": "module testapp\n", "main.go": `package main
import "os"
func main(){if err:=os.WriteFile("listen",[]byte(os.Getenv("GRAIL_ADDR")),0600);err!=nil{panic(err)}}`} {
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		args []string
		want string
	}{{nil, "localhost:4567"}, {[]string{"-p", "8000"}, "localhost:8000"}, {[]string{"-b", "::1"}, "[::1]:4567"}} {
		if err := run(t.Context(), append([]string{"s"}, tc.args...)); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile("listen")
		if err != nil || string(got) != tc.want {
			t.Errorf("%v: %q, %v", tc.args, got, err)
		}
	}
}
