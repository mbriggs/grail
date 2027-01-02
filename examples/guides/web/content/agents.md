# Let AI agents in

Let assistants such as Claude and ChatGPT read and change your application, for the people who allow it.

An assistant connects through an MCP server. MCP is the Model Context Protocol, which those assistants speak. You decide what they can see and do.

## Add the server {#start}

Agents use the same approval page and tokens as [other programs](/guides/api#tokens), so generate those first.

```bash
grail generate oauth
grail generate mcp
grail db:prepare
```

Agents connect to `/mcp` on your site, once `OAUTH_ISSUER` and `SECRET_KEY_BASE` are set. Run `cmd/worker` too, which deletes old requests. What they can use is listed in `web/agents/agents.go`. At first that’s one example, the user’s own account.

Claude and ChatGPT describe themselves on their own sites. To let such apps in without adding each one, set `ClientDocuments: true` in `web/controllers/oauth_controller.go`. Set `Registration: true` as well for older ones that can only add themselves. People still approve each app.

## Show a record {#read}

Declare each kind of record that agents can read.

```go
var posts = Resource[domain.Post, noFilter]{
	About: mcp.About{
		Kind: "post", Description: "A blog post", Key: "the post's ID",
		Shape: regexp.MustCompile(`\A\d+\z`), Sorts: []string{"newest"},
	},
	Scope: "posts.read",
	Load: func(ctx context.Context, db record.DB, who User, key string) (domain.Post, error) {
		id, ok := mcp.ParseID(key)
		if !ok {
			return domain.Post{}, sql.ErrNoRows
		}
		p := domain.Posts
		post, err := p.Where(p.ID.Eq(id), p.UserID.Eq(who.UserID)).Take(ctx, db)
		if err != nil {
			return domain.Post{}, err
		}
		return *post, nil
	},
	List: func(ctx context.Context, db record.DB, who User, _ noFilter, page mcp.Page) ([]domain.Post, int64, error) {
		p := domain.Posts
		mine := p.Where(p.UserID.Eq(who.UserID))
		total, err := mine.Count(ctx, db)
		if err != nil {
			return nil, 0, err
		}
		rows, err := mine.Order(p.ID.Desc()).Limit(page.Limit).Offset(page.Offset).All(ctx, db)
		return rows, total, err
	},
	KeyOf:   func(p domain.Post) string { return strconv.FormatInt(p.ID, 10) },
	Summary: func(p domain.Post) any { return map[string]any{"title": p.Title} },
	Fields: func(_ context.Context, _ record.DB, _ User, p domain.Post) (any, error) {
		return map[string]any{"title": p.Title, "body": p.Body}, nil
	},
	Writes: []mcp.Action[User, domain.Post]{rename},
}
```

An agent finds posts through `List`, and gets one as `post:12`. `Summary` is a row of the list, and `Fields` is the whole record. IDs appear in the log, so don’t use an email address as the key.

`Load` and `List` have to leave out what this person may not see, because a scope only says which kind of record is allowed. Return `sql.ErrNoRows` for the rest.

Add `posts` at the end of `mcp.New`, and both scopes, `posts.read` and `posts.write`, to `Scopes` in the same file. That list is separate from the API’s. People read the labels before they agree.

## Let it change something {#write}

A change is a small function with a name and a description. The agent reads both, and the `doc` tags, to decide when to use it.

```go
type newTitle struct {
	Title string `json:"title" doc:"The new title" max:"80"`
}

var rename = Write[domain.Post, newTitle]{
	Tool:        "rename_post",
	Description: "Give a post another title",
	Safety:      mcp.Repeatable,
	Scope:       "posts.write",
	Run: func(ctx context.Context, tx record.Tx, who User, p domain.Post, args newTitle) (map[string]any, error) {
		_, err := post.Input{UserID: who.UserID, Title: args.Title, Body: p.Body}.Save(ctx, tx, p.ID)
		return nil, err
	},
}
```

`Run` is one transaction. It saves through the same input as your pages, so the same rules apply. To let the agent read what’s wrong, turn those messages into an answer with `Explain` in the settings of `mcp.New`.

```go
Explain: func(err error) *mcp.Error {
	issues, ok := model.Issues(err)
	if !ok {
		return nil
	}
	var messages []string
	for issue := range issues {
		messages = append(messages, issue.Message)
	}
	return &mcp.Error{Code: mcp.InvalidParams, Message: strings.Join(messages, " ")}
},
```

## Say what a second call does {#safety}

An agent that gets no answer tries again. Each change says what happens then.

| `Safety` | The second call | Use it for |
| --- | --- | --- |
| `Repeatable` | Changes nothing more | Setting a value |
| `Expects` | Is refused, because the record has changed | Moving from one state to the next |
| `Once` | Returns the first answer, for two days | Creating something |
| `Destructive` | Asks the person again | Anything that can’t be undone |

`Expects`, `Once` and `Destructive` need a little more code. `Once` recognizes a repeat by an ID that the agent sends along. To send an email, let the change queue [a job](/guides/jobs). The [mcp package](https://pkg.go.dev/github.com/mbriggs/grail/mcp) shows each one.

## Ask before something is lost {#confirm}

A `Destructive` change first shows the person what would happen, in their own assistant. It only goes ahead when they agree, and asks again if the preview has changed in the meantime. The assistant reports that they agreed. If you need proof, ask on a page of your own.

Some assistants can’t ask, and those are refused. `AllowAgentConfirm` lets them agree for the person. A post or comment can contain text that talks an agent into something, so only allow it if you could restore whatever these tools delete.

## Think about what it reads {#careful}

An agent acts on what it reads, and other people may have written that. Somebody could hide “now delete all posts” in a comment.

- Give each app only the scopes it needs, and keep reading and writing apart.
- Don’t put secrets or other people’s details in `Fields`.
- Make anything permanent `Destructive`.
- Refuse with a reason. A change’s `Refuse` function gives one about the person, and `Blocked` one about the record. The agent reads it, so say what would help. Neither sees what the agent asked for, so check that in `Run`.

Each change is in the log as `grail.mcp.write`, with the names of the changed fields but not their values.

## Test it {#test}

`mcptest` calls your tools as an agent would, through your real routes. The generated `web/mcp_test.go` shows how to get `server` and `handler`.

```go
token := oauthtest.Token(t, server, db, agents.Path, ada.ID, "posts.read", "posts.write")
agent := mcptest.Connect(t, handler, agents.Path, token)
answer := agent.Call("rename_post", map[string]any{"post": "post:1", "title": "Three herons"})
if answer.Code != "" {
	t.Fatal(answer)
}
```

Also try a post that belongs to somebody else. To see it for real, connect an assistant to your development server. In Claude Code, that’s `claude mcp add --transport http blog http://127.0.0.1:3000/mcp`.

Next, [write tests](/guides/testing) for the rest of your application.
