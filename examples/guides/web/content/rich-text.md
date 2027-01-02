# Rich text

Let people write with headings, links and lists, and keep the HTML safe.

The examples give the blog’s posts an editor. It’s called [Lexxy](https://github.com/basecamp/lexxy), and it saves HTML.

## Add the editor {#install}

It needs the JavaScript from `grail generate javascript`, which live updates brought along.

```bash
grail generate lexxy
```

This copies the editor into `web/assets`, and writes a small Stimulus controller that puts it into your forms. Nothing loads it yet. Use it on a text field, here in `web/views/posts/edit.html.grail`.

```grail
{{ StylesheetLinkTag("lexxy-editor.css") }}
{{ StylesheetLinkTag("lexxy-content.css") }}
{% FormWith(data) do |f| %}
	{{ f.Row("title") }}
	{{ f.Row("body", data: {controller: "rich-text"}) }}
	{{ f.Submit("Save post") }}
{% end %}
```

The column stays a `text`. The text area is still there, only hidden, and gets the HTML that the editor writes. Without JavaScript it shows up with the HTML in it, and saving still works.

The editor is a large script of 675 KB. Only pages with such a field load it.

## Decide what may be saved {#policy}

A request doesn’t have to come from your editor, so anything can be in it. Say what you allow, and clean the text before you save it. This policy matches the buttons that the editor starts with. Put this in `domain/post/input.go`.

```go
var bodyPolicy = richtext.Policy{
	Formats: richtext.AllFormats &^ (richtext.Tables | richtext.Code | richtext.Attachments),
}

// Clean removes what a post can't have, and says what it was.
func (in *Input) Clean() (richtext.Formats, error) {
	body, removed, err := bodyPolicy.Clean(in.Body)
	if err != nil {
		return 0, err
	}
	in.Body = string(body.HTML)
	return removed, nil
}
```

Call it in the controller, before you check the input.

```go
f, in := postFields(c.Form(id), domain.Post{}, c.Request)
in.UserID = c.UserID
removed, err := in.Clean()
if err != nil {
	return nil, err
}
errs := in.Validate()
errs.Check(domain.Posts.Body, removed == 0, "format", "Body can’t have "+removed.String()+".")
f.AddErrors(errs)
```

The words stay when a format goes. A table becomes paragraphs. Scripts and styles go with everything in them. Here the person gets an error and can change the text. If you’d rather save the cleaned text without a word, leave out the error.

## Offer fewer tools {#tools}

Nobody should see a button whose result you refuse. The settings are at the top of `web/assets/controllers/rich_text_controller.js`.

| Setting | In the policy |
| --- | --- |
| `tables` | `richtext.Tables` |
| `"code-blocks"`, `"inline-code"` | `richtext.Code` |
| `headings`, such as `["h2", "h3"]` | `richtext.Headings` |

To change them for one field, pass them along.

```grail
{{ f.Row("body", data: {controller: "rich-text", rich_text_options_value: "{\"headings\": [\"h2\"]}"}) }}
```

Other buttons, such as highlighting, have no setting. Hide them with CSS. All of this only changes what the editor offers. People can still paste a heading or type one as Markdown, so the policy has the last word.

### Keep a field to paragraphs {#paragraphs}

Without more, people who paste a list into a field that can’t have one find out when they save. You can turn what they paste into paragraphs right away. Mark the field with `data: {controller: "rich-text", paragraphs: "true"}`, and import this from `web/assets/application.js`.

```js
document.addEventListener("rich-text:ready", ({ target, detail }) => {
  if (!target.hasAttribute("data-paragraphs")) return
  const { Lexical } = detail.lexxy

  // The lines of a heading, a list, a quote or a table.
  const lines = block => {
    const found = []
    let line
    for (const node of Lexical.$isElementNode(block) ? block.getChildren() : []) {
      if (Lexical.$isElementNode(node) && !node.isInline()) {
        found.push(...lines(node))
        line = null
      } else {
        if (!line) found.push(line = [])
        line.push(node)
      }
    }
    return found
  }

  detail.editor.editor.registerNodeTransform(Lexical.RootNode, root => {
    for (const block of root.getChildren()) {
      if (Lexical.$isParagraphNode(block)) continue
      const [first = [], ...rest] = lines(block)
      const typing = Lexical.$getSelection()?.getNodes().some(node => block.isParentOf(node))
      let last = Lexical.$createParagraphNode()
      block.replace(last.append(...first))
      if (typing && !first.length) last.select() // An empty list item had the caret.
      for (const line of rest) last = last.insertAfter(Lexical.$createParagraphNode().append(...line))
    }
  })
})
```

Bold words and links stay, and one undo takes back the whole paste. [Lexical](https://lexical.dev/docs/concepts/transforms), the library under Lexxy, runs this after each change. It runs on saved text too, so only use it to drop a format, never to give words a meaning.

## Show it {#show}

`{{ }}` shows HTML as text, which is right for everything else. Parse the saved text again, and hand the page what comes out. Add a method to the controller.

```go
func (*PostsController) Body(post domain.Post) (template.HTML, error) {
	body, err := richtext.Parse(post.Body)
	return body.HTML, err
}
```

```grail
{{ StylesheetLinkTag("lexxy-content.css") }}
<div class="lexxy-content">{{ view.Body(data.Post) }}</div>
```

Never write `template.HTML(post.Body)`. It would run whatever once got into the column, for example through an import. `grail lint` points at such lines.

Posts from before the editor are plain text, so their line breaks would disappear. Turn them into paragraphs once, in [a migration](/guides/database#data) or a command.

## Use the words alone {#text}

A search, a preview or an email’s subject needs the text without the tags. `richtext.Parse` gives you that too.

```go
func Summary(post Post) (string, error) {
	body, err := richtext.Parse(post.Body)
	return richtext.Truncate(body.Text, 200, "…"), err
}
```

A search in the HTML would find “strong” in every other post. Save `body.Text` in a second column if you [search](/guides/find-records#pages).

## Add pictures {#pictures}

Store the picture [like any other file](/guides/files), and put a reference to it into the text. The policy then has to ask whether this person may use that picture, every time the text is saved. The [richtext package](https://github.com/mbriggs/grail/blob/main/richtext/README.md#mentions-and-attachments) describes how. If one picture at the top is enough, a file field next to the text is much simpler.

## Change the editor {#change}

The controller is your file. When the editor is ready, it sends an event from the text area.

```js
document.addEventListener("rich-text:ready", event => {
  event.detail.editor.addEventListener("lexxy:focus", () => console.log("writing"))
})
```

After each change, the text area sends an ordinary `input` event, so a preview or a word count works as with any field. `event.detail.lexxy` has what the script exports, for example to add a key of your own. [Lexxy’s documentation](https://basecamp.github.io/lexxy/) lists the rest.

Lexxy writes HTML its own way. It drops classes and `<div>`. A text that nobody edits stays exactly as it was, but one change rewrites all of it. Keep the plain field for HTML that needs such things.

## Test it {#test}

Test what the policy does, since that’s what protects you.

```go
func TestPostFormats(t *testing.T) {
	in := post.Input{Body: `<h2>Herons</h2><p onclick="x()">Two <strong>gray</strong> ones</p><script>x()</script>`}
	removed, err := in.Clean()
	if err != nil || removed != 0 || in.Body != "<h2>Herons</h2><p>Two <strong>gray</strong> ones</p>" {
		t.Error(removed, err, in.Body)
	}
	in.Body = "<table><tr><td>Two</td></tr></table>"
	if removed, err := in.Clean(); err != nil || removed != richtext.Tables || in.Body != "<p>Two</p>" {
		t.Error(removed, err, in.Body)
	}
}
```
