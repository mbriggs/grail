package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestPreviewServer(t *testing.T) {
	if os.Getenv("GRAIL_TEST_PREVIEW") == "1" {
		main()
		return
	}
	t.Run("missing icon", func(t *testing.T) {
		t.Chdir(t.TempDir())
		if _, err := previews(); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	})
	t.Run("render all account previews", func(t *testing.T) {
		t.Chdir("../..")
		messages, err := previews()
		if err != nil {
			t.Fatal(err)
		}
		for _, action := range []string{"reset", "existing_account", "email_verification"} {
			if messages[action] == nil {
				t.Fatal("missing preview", action)
			}
			msg, renderErr := messages[action]()
			if renderErr != nil || msg.ID != "preview-"+action+"@campfire.example" || len(msg.Attachments) != 1 || len(msg.Attachments[0].Data) == 0 {
				t.Fatal(action, msg.ID, renderErr)
			}
			if _, encodeErr := msg.Encode(time.Now()); encodeErr != nil {
				t.Fatal(action, encodeErr)
			}
		}
	})
	t.Setenv("GRAIL_TEST_PREVIEW", "1")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	//nolint:gosec // Run only this test executable.
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestPreviewServer$")
	cmd.Dir = "../.."
	logs, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	line, err := bufio.NewReader(logs).ReadString('\n')
	_, addr, ok := strings.Cut(line, "Mail previews at ")
	if err != nil || !ok {
		t.Fatal(line, err)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimSpace(addr), nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := res.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	data, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 || !strings.Contains(string(data), "?message=") {
		t.Fatal(string(data), err)
	}

}
