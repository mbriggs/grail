package helper

import (
	"errors"
	"fmt"
	"html/template"
	"slices"
	"strings"
)

// TurboStreamOptions choose how a change reaches the page.
type TurboStreamOptions struct {
	// Targets is a CSS selector for many elements, in place of an ID. Never build it
	// from what a visitor sent.
	Targets string
	// Method: "morph" changes only what differs, which keeps focus and scroll.
	Method string
	Attrs
}

// TurboStream writes one change to the page that has no content: remove, refresh, or an
// update that empties an element. Give refresh a blank ID.
//
//	{{ TurboStream("remove", "review_7") }}
func (Base) TurboStream(action, target string, options ...TurboStreamOptions) (template.HTML, error) {
	switch action {
	case "remove", "refresh":
		return turboStream(action, target, "", first(options))
	case "update":
		return turboStream(action, target, "<template></template>", first(options))
	case "append", "prepend", "before", "after", "replace":
		return "", fmt.Errorf("helper: TurboStream %s needs its content in a do ... end block", action)
	}
	return "", unknownStream(action)
}

// TurboStreamBlock writes one change to the page, with the new content in a do ... end
// block.
//
//	{% TurboStream("replace", "status") do %}{% render "status", data %}{% end %}
func (Base) TurboStreamBlock(action, target string, options TurboStreamOptions, block Block) (template.HTML, error) {
	switch action {
	case "append", "prepend", "before", "after", "replace", "update":
	case "remove", "refresh":
		return "", fmt.Errorf("helper: TurboStream %s takes no content", action)
	default:
		return "", unknownStream(action)
	}
	body, err := block()
	if err != nil {
		return "", err
	}
	return turboStream(action, target, "<template>"+body+"</template>", options)
}

func unknownStream(action string) error {
	return fmt.Errorf("helper: Turbo has no %q stream. Write a custom action's element in the template", action)
}

func turboStream(action, target string, body template.HTML, o TurboStreamOptions) (template.HTML, error) {
	own := []string{"action", action}
	switch {
	case action == "refresh":
		if target != "" || o.Targets != "" {
			return "", errors.New("helper: TurboStream refresh reloads the whole page, so its ID stays blank")
		}
	case (target == "") == (o.Targets == ""):
		return "", fmt.Errorf("helper: TurboStream %s needs either an ID or a targets: selector", action)
	case strings.ContainsAny(target, "# \t\n\f\r"):
		return "", fmt.Errorf("helper: TurboStream takes an ID without # or spaces, not %q", target)
	case target != "":
		own = append(own, "target", target)
	default:
		own = append(own, "targets", o.Targets)
	}
	if o.Method != "" {
		if o.Method != "morph" || !slices.Contains([]string{"replace", "update", "refresh"}, action) {
			return "", fmt.Errorf("helper: TurboStream %s has no method %q", action, o.Method)
		}
		own = append(own, "method", o.Method)
	}
	return Element("turbo-stream", body, o.Attrs, own...)
}
