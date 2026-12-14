package fbfeed

import (
	"encoding/json"
	"errors"
	"strings"
)

var errNoFeed = errors.New("fbfeed: no group_feed/news_feed connection in payload")

// ErrNoCommentList is returned when a comments payload has no node.
var ErrNoCommentList = errors.New("fbfeed: no comment list node in payload")

func checkGraphQLErrors(raw []byte) error {
	var env struct {
		Errors []json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil
	}
	if len(env.Errors) > 0 {
		return errGraphQLErrors(env.Errors)
	}
	return nil
}

type graphQLErrors struct{ messages []string }

func (e *graphQLErrors) Error() string {
	return "fbfeed: graphql errors: " + strings.Join(e.messages, "; ")
}

func errGraphQLErrors(raw []json.RawMessage) error {
	g := &graphQLErrors{}
	for i, r := range raw {
		var one struct {
			Message string `json:"message"`
			Code    int    `json:"code"`
		}
		if err := json.Unmarshal(r, &one); err == nil && one.Message != "" {
			msg := one.Message
			if i == 0 {
				// First error verbatim: extensions name the offending
				// variable for missing_required_variable_value etc.
				msg += " :: " + string(r)
			}
			g.messages = append(g.messages, msg)
		} else {
			g.messages = append(g.messages, string(r))
		}
	}
	return g
}
