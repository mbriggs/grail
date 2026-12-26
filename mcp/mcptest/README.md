# Test what agents can do

`mcptest.Connect` calls an application's tools through its real routes.

```go
token := oauthtest.Token(t, server, db, agents.Path, ada.ID, "orders.read", "orders.write")
agent := mcptest.Connect(t, handler, agents.Path, token)
answer := agent.Call("set_note", map[string]any{"order": "order:12", "note": "Ring twice"})
if answer.Code != "" {
    t.Fatal(answer)
}
```

`ConnectPerson` stands in for a client that can ask someone, and takes the function that
answers a preview. `Agent.Size` fails if the list of tools grows past a number of bytes,
since agents read it all first. `Agent.Docs` compares the tools with a file that you
commit. Run the test with `UPDATE_MCP_DOCS=1` to write it again.

[The MCP guide](../README.md) covers the rest.
