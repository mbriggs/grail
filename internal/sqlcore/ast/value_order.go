package ast

import (
	"errors"
	"strconv"
)

func InvalidOrderNode(c *Compiler, _ string) { c.err = errors.New("arel: invalid value order") }

type PriorityGroup struct {
	Params []Node
	Null   bool
}

func matchPriorityGroup(expr Node, group PriorityGroup) PredCore {
	isNull := PredCore{Write: Comparison(expr, " IS NULL", nil)}
	if group.Null && len(group.Params) == 0 {
		return isNull
	}
	var condition PredCore
	if len(group.Params) == 1 {
		condition = PredCore{Write: Comparison(expr, " = ", group.Params[0])}
	} else {
		condition = InParamsPred(expr, false, group.Params)
	}
	if group.Null {
		return condition.Combine(" OR ", isNull)
	}
	return condition
}

func rankLiteral(rank int) Node {
	text := strconv.Itoa(rank)
	return func(c *Compiler, _ string) { c.writeString(text) }
}

func PriorityClauses(expr Node, groups []PriorityGroup, keep, local bool) ([]PredCore, []OrderCore) {
	if len(groups) > 0 && expr == nil {
		return []PredCore{{Write: InvalidOrderNode}}, nil
	}
	// Share parameter nodes between the membership filter and CASE.
	var filters []PredCore
	if !keep {
		var all PriorityGroup
		for _, group := range groups {
			all.Params = append(all.Params, group.Params...)
			all.Null = all.Null || group.Null
		}
		match := matchPriorityGroup(expr, all)
		match.Local = local
		filters = []PredCore{match}
	}
	if len(groups) == 0 {
		return filters, nil
	}
	branches := make([]Node, len(groups))
	for i, group := range groups {
		branches[i] = CaseWhen(matchPriorityGroup(expr, group).Write, rankLiteral(i+1))
	}
	var other Node
	if keep {
		other = rankLiteral(len(groups) + 1)
	}
	return filters, []OrderCore{{Write: CaseFinishNode(branches, other), Dir: " ASC"}}
}
