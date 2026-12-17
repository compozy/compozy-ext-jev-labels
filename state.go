package main

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

const recentEventWindow = 800

// errNoFinalReply means the session has no finished agent reply to judge yet.
var errNoFinalReply = errors.New("no final reply")

// SessionView is what the classifiers read about one session.
type SessionView struct {
	Name           string
	Workspace      string
	FirstRequest   string
	LatestRequests []string
	LastToAgent    string
	FinalReply     string
	RequestsTotal  int
}

// OnMeState is the Jev state for the Needs me bank. It holds the last request and the last reply.
type OnMeState struct {
	LastMessageToAgent string `json:"last_message_to_agent"`
	AgentFinalReply    string `json:"agent_final_reply"`
}

// TypeState is the Jev state for the Type question.
type TypeState struct {
	Workspace           string   `json:"workspace"`
	SessionName         string   `json:"session_name"`
	FirstRequest        string   `json:"first_request"`
	LatestRequests      []string `json:"latest_requests"`
	RequestsTotal       int      `json:"requests_total"`
	AgentFinalReplyTail string   `json:"agent_final_reply_tail"`
}

func (v SessionView) OnMe() OnMeState {
	return OnMeState{LastMessageToAgent: head(v.LastToAgent, 400), AgentFinalReply: tail(v.FinalReply, 3000)}
}

func (v SessionView) Type() TypeState {
	return TypeState{
		Workspace:           v.Workspace,
		SessionName:         head(v.Name, 200),
		FirstRequest:        head(v.FirstRequest, 700),
		LatestRequests:      v.LatestRequests,
		RequestsTotal:       v.RequestsTotal,
		AgentFinalReplyTail: tail(v.FinalReply, 1200),
	}
}

// LoadSessionView reads the session through the compozy CLI.
func LoadSessionView(ctx context.Context, cz *Compozy, sessionID string, hint SessionMeta) (SessionView, error) {
	users, err := cz.UserMessages(ctx, sessionID)
	if err != nil {
		return SessionView{}, err
	}
	recent, err := cz.RecentEvents(ctx, sessionID, recentEventWindow)
	if err != nil {
		return SessionView{}, err
	}
	view, err := buildSessionView(users, recent)
	if err != nil {
		return view, err
	}
	// The name and the workspace are optional evidence. A lookup failure leaves them empty.
	meta := hint
	if meta.Name == "" || meta.Workspace == "" {
		if found, err := cz.SessionMeta(ctx, sessionID); err == nil {
			meta.Name = cmp.Or(meta.Name, found.Name)
			meta.Workspace = cmp.Or(meta.Workspace, found.Workspace)
		}
	}
	view.Name, view.Workspace = meta.Name, meta.Workspace
	return view, nil
}

// buildSessionView derives the classifier inputs from user messages and recent events.
func buildSessionView(users, recent []Event) (SessionView, error) {
	var view SessionView
	requests := humanRequests(users)
	view.RequestsTotal = len(requests)
	if len(requests) > 0 {
		view.FirstRequest = requests[0]
		rest := requests[1:]
		if len(rest) > 3 {
			rest = rest[len(rest)-3:]
		}
		for _, r := range rest {
			view.LatestRequests = append(view.LatestRequests, head(r, 500))
		}
	}

	lastUser := -1
	for i, ev := range recent {
		if ev.Type == "user_message" {
			lastUser = i
		}
	}
	after := recent[lastUser+1:]
	lastTool := -1
	for i, ev := range after {
		if ev.Type == "tool_call" {
			lastTool = i
		}
	}
	var reply strings.Builder
	for _, ev := range after[lastTool+1:] {
		if ev.Type == "agent_message" {
			reply.WriteString(ev.Text())
		}
	}
	view.FinalReply = strings.TrimSpace(reply.String())

	if lastUser >= 0 {
		view.LastToAgent = recent[lastUser].Text()
	} else if len(users) > 0 {
		view.LastToAgent = users[len(users)-1].Text()
	}
	if view.FinalReply == "" {
		return view, errNoFinalReply
	}
	return view, nil
}

// humanRequests returns the text of human user messages. Sessions started by
// another session have no human messages, so every user message counts then.
func humanRequests(users []Event) []string {
	var human, all []string
	for _, ev := range users {
		text := strings.TrimSpace(ev.Text())
		if text == "" {
			continue
		}
		all = append(all, text)
		if ev.Human() {
			human = append(human, text)
		}
	}
	if len(human) > 0 {
		return human
	}
	return all
}

func head(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := len(s) - n
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	return s[cut:]
}
