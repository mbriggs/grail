package mcp

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/record"
)

const confirmLife = 30 * time.Minute

// confirmation is what a preview's token is good for.
type confirmation struct {
	Actor, Tool, Ref, Args, Preview, ID string
	// Person is for one that a client returns with the person's answer. An agent can't
	// send it as its own argument.
	Person bool
}

// question is an answer that asks the person, through a client that can.
type question struct{ text, state string }

// confirmed shows what a destructive write would do, or does it once the person agreed.
func (p *pending[C, T, A]) confirmed(ctx context.Context) (any, error) {
	token, _ := p.in.args["confirm"].(string)
	switch {
	case p.in.state != "":
		switch p.in.reply {
		case "accept":
			return p.carryOut(ctx, p.in.state, true)
		case "decline", "cancel":
			return nil, &Error{Code: Declined, Message: "the person didn't agree, so nothing changed"}
		}
		return nil, &Error{Code: InvalidParams, Message: "the person's answer is missing, so nothing changed"}
	case token != "" && p.s.settings.AllowAgentConfirm:
		return p.carryOut(ctx, token, false)
	case !p.in.canAsk && !p.s.settings.AllowAgentConfirm:
		return nil, &Error{Code: Forbidden, Final: true, Message: p.w.Tool + " needs a person to agree, and this client can't ask them. " +
			"Nothing changed. Tell the person what you wanted to do, so that they can do it in the application or with a client that supports form elicitation"}
	}
	db := p.s.settings.DB
	row, err := p.load(ctx, db)
	if err != nil {
		return nil, err
	}
	preview, sum, err := p.look(ctx, db, row)
	if err != nil {
		return nil, err
	}
	return p.offer(row, preview, sum, p.in.canAsk)
}

func (p *pending[C, T, A]) look(ctx context.Context, db record.DB, row T) (preview Preview, sum string, err error) {
	if err = p.check(ctx, db, row); err != nil {
		return preview, "", err
	}
	if preview, err = p.w.Preview(ctx, db, p.who, row, p.args); err != nil {
		return preview, "", err
	}
	if preview.Summary == "" {
		preview.Summary = p.w.Description
	}
	if (p.w.Run == nil) == (preview.Run == nil) {
		return preview, "", fmt.Errorf("mcp: %s needs a Run in the Write or in the Preview it returns, and not in both", p.w.Tool)
	}
	if preview.Run != nil && preview.Targets == nil {
		return preview, "", fmt.Errorf("mcp: the Preview of %s returns a Run, so it needs Targets that say what that changes", p.w.Tool)
	}
	var shown any = preview
	if preview.Targets != nil {
		if err = identify(preview.Targets); err != nil {
			return preview, "", fmt.Errorf("mcp: the Targets of %s %w", p.w.Tool, err)
		}
		shown = []any{preview, preview.Targets}
	}
	sum, err = p.s.digest(shown)
	return preview, sum, err
}

// offer returns what the write would do, with a token that does it. A token for a
// person is no use to an agent alone.
func (p *pending[C, T, A]) offer(row T, preview Preview, sum string, person bool) (any, error) {
	expires := p.s.settings.Now().Add(confirmLife)
	token, err := p.s.confirms.Sign(confirmation{p.who.Actor(), p.w.Tool, p.ref(row), p.asked, sum, newID(), person}, expires)
	if err != nil {
		return nil, err
	}
	if person {
		return question{preview.text(), token}, nil
	}
	return map[string]any{"preview": preview, "confirm": token, "expires_at": expires.UTC().Format(time.RFC3339)}, nil
}

// identify refuses targets that would look the same whatever they are.
func identify(targets any) error {
	raw, err := encode(targets)
	if err != nil {
		return fmt.Errorf("can't be written as JSON: %w", err)
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	if value == nil || blank(value) {
		return errors.New("have nothing to compare. They are compared as JSON, which leaves out unexported fields")
	}
	return nil
}

// blank reports an object without fields anywhere inside.
func blank(value any) bool {
	switch v := value.(type) {
	case []any:
		return slices.ContainsFunc(v, blank)
	case map[string]any:
		return len(v) == 0 || slices.ContainsFunc(slices.Collect(maps.Values(v)), blank)
	}
	return false
}

// text is a preview for a person to read.
func (v Preview) text() string {
	var b strings.Builder
	b.WriteString(v.Summary)
	for _, name := range sortedKeys(v.Counts) {
		fmt.Fprintf(&b, "\n%s: %v", strings.ReplaceAll(name, "_", " "), v.Counts[name])
	}
	if len(v.Irreversible) > 0 {
		b.WriteString("\nThis can't be undone:")
	}
	for _, line := range v.Irreversible {
		b.WriteString("\n- " + line)
	}
	return b.String()
}

func (p *pending[C, T, A]) again(person bool, why string) error {
	how := " again, so that the person is asked again"
	if p.s.settings.AllowAgentConfirm && !person {
		how = " without confirm for a new preview"
	}
	return &Error{Code: ConfirmRequired, Message: why + "; call " + p.w.Tool + how, Fix: []Call{{p.w.Tool, p.ask}}}
}

func (p *pending[C, T, A]) carryOut(ctx context.Context, token string, person bool) (any, error) {
	now := p.s.settings.Now()
	// A token that did its work gives the answer again for as long as that is kept.
	given, err := p.s.confirms.VerifyAt(token, now.Add(-requestLife))
	if err != nil {
		return nil, p.again(person, "the token is wrong") //nolint:nilerr // Why doesn't matter.
	}
	if given.Actor != p.who.Actor() || given.Tool != p.w.Tool || given.Args != p.asked || given.Person != person {
		return nil, p.again(person, "the token is for another call")
	}
	_, late := p.s.confirms.VerifyAt(token, now)
	var done written
	var other any
	err = p.s.settings.DB.Transaction(ctx, func(tx record.Tx) (err error) {
		c, saved, err := p.request("confirm", given.ID).take(ctx, tx, now, 0)
		if err != nil {
			return err
		}
		if saved != "" {
			// Its answer was lost on the way, so give it again.
			other, err = p.replay(ctx, tx, saved)
			return err
		}
		if late != nil {
			return p.again(person, "the token has expired")
		}
		row, err := p.hold(ctx, tx)
		if err != nil {
			return err
		}
		if p.ref(row) != given.Ref {
			name, _ := p.ask[p.on.kind].(string)
			return p.again(person, strconv.Quote(name)+" names another record now")
		}
		preview, sum, err := p.look(ctx, tx, row)
		if err != nil {
			return err
		}
		if sum != given.Preview {
			if other, err = p.offer(row, preview, sum, person || p.in.canAsk); err != nil {
				return err
			}
			return errMoved
		}
		if done, err = p.run(ctx, tx, row, func() (map[string]any, error) {
			if preview.Run != nil {
				return preview.Run(ctx, tx)
			}
			return p.w.Run(ctx, tx, p.who, row, p.args)
		}); err != nil {
			return err
		}
		return c.save(ctx, tx, done.answer)
	})
	if err == errMoved { //nolint:errorlint // A failed rollback comes with it otherwise.
		return p.moved(other)
	}
	if err != nil || other != nil {
		return other, err
	}
	p.log(ctx, done)
	return done.answer, nil
}

var errMoved = &Error{Code: PreviewChanged}

// moved shows the new preview. A person who can be asked is asked about that one.
func (p *pending[C, T, A]) moved(fresh any) (any, error) {
	if asked, person := fresh.(question); person {
		// What moved may not show in the text, so the same question could look like a slip.
		asked.text = "What this would change has moved since you were asked, so please read it again.\n" + asked.text
		return asked, nil
	}
	details, _ := fresh.(map[string]any)
	return nil, &Error{Code: PreviewChanged, Message: "what " + p.w.Tool + " would change has moved since the preview; read the new one and confirm that", Details: details}
}
