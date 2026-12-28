package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

const (
	oauthRoutesSource = "web/oauth.go"
	oauthController   = "web/controllers/oauth_controller.go"
)

// mcp lets agents work the application for users who allow it. Each edit stands alone,
// as in oauth.
func (c cli) mcp(ctx context.Context, dir string, args []string) (result error) {
	lite := slices.Equal(args, []string{"--sqlite"})
	if len(args) > 0 && !lite {
		return errors.New("usage: grail generate mcp [--sqlite]")
	}
	if err := c.checkBootDatabase(lite); err != nil {
		return err
	}
	r, err := c.authenticationResource(lite)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(c.path("."))
	if err != nil {
		return err
	}
	defer closeResource(root, &result)
	if src, readErr := readOptional(root, oauthController); readErr != nil {
		return readErr
	} else if len(src) == 0 {
		return errors.New("agents need access tokens. Run bin/grail generate oauth first")
	}
	files, err := r.renderResourceFiles(root, map[string]string{
		"web/agents/agents.go":  "mcp_agents",
		"web/agents/account.go": "mcp_account",
		"web/mcp.go":            "mcp_routes",
		"web/mcp_test.go":       "mcp_test",
	})
	if err != nil {
		return err
	}
	update, notes, err := mcpEdits(root, r.Module)
	if err != nil {
		return err
	}
	if err := c.addPackage(ctx, dir, root, "mcp", lite, files, update, notes); err != nil {
		return err
	}
	fmt.Println("Run bin/grail db:prepare, then add your records and changes in web/agents. Agents connect to /mcp at the address in OAUTH_ISSUER.")
	fmt.Println("To let agents in, set ClientDocuments to true for those that describe themselves on their own site, as Claude and ChatGPT do, and Registration for the others, in " + oauthController + ".")
	return nil
}

func mcpEdits(root *os.Root, module string) (scaffoldUpdate, []string, error) {
	const queue = "job.MaintenancePoll(mcp.Sweep(db))"
	const api, agents = "{Path: APIPath, Scopes: Scopes}", "{Path: agents.Path, Scopes: agents.Scopes}"
	const mounted = "\tpublic.Handle(controllers.APIPath+\"/\", server.Protect(controllers.APIPath, calls))\n"
	// change replaces a passage, unless the file has the new code already.
	change := func(present, place, text, imported string) func([]byte) ([]byte, error) {
		return func(src []byte) ([]byte, error) {
			if strings.Contains(string(src), present) {
				return src, nil
			}
			return replaceOnce(src, place, text, imported)
		}
	}
	return wirePages(root, []wiredPage{
		{change("mountMCP(", mounted+"\treturn nil\n", mounted+"\treturn mountMCP(public, app, server)\n", ""),
			oauthRoutesSource, "at the end of mountOAuth, return mountMCP(public, app, server)"},
		{change("agents.Path", api, api+", "+agents, `"`+module+`/web/agents"`), oauthController, "after the API in NewOAuth's Resources, add\n  " + agents},
		{func(src []byte) ([]byte, error) { return addMaintenance(src, "mcp", `"github.com/mbriggs/grail/mcp"`) }, workerQueues,
			"to delete old requests, append " + queue + " to the runtime's Worker.Queues in cmd/worker/queues.go"},
	})
}
