package main

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func ev(kind string, content map[string]any) Event {
	raw, _ := json.Marshal(content)
	return Event{Type: kind, Content: raw}
}

func TestBuildSessionView(t *testing.T) {
	swarmWake := map[string]any{"text": "[swarm] new messages", "origin": map[string]any{"kind": "session"}}
	users := []Event{
		ev("user_message", map[string]any{"text": "crie a spec de labels"}),
		ev("user_message", swarmWake),
		ev("user_message", map[string]any{"text": "agora implemente", "origin": map[string]any{"kind": "human"}}),
	}
	recent := []Event{
		ev("user_message", map[string]any{"text": "agora implemente"}),
		ev("agent_message", map[string]any{"text": "Vou ler o código."}),
		ev("tool_call", map[string]any{}),
		ev("agent_message", map[string]any{"text": "Implementei "}),
		ev("agent_message", map[string]any{"text": "a feature."}),
	}
	view, err := buildSessionView(users, recent)
	if err != nil {
		t.Fatal(err)
	}
	if view.FirstRequest != "crie a spec de labels" || !reflect.DeepEqual(view.LatestRequests, []string{"agora implemente"}) {
		t.Fatalf("requests = %q %q, want the human requests only", view.FirstRequest, view.LatestRequests)
	}
	if view.FinalReply != "Implementei a feature." {
		t.Fatalf("final reply = %q, want the text after the last tool call", view.FinalReply)
	}
	if view.LastToAgent != "agora implemente" {
		t.Fatalf("last message = %q", view.LastToAgent)
	}
}

func TestBuildSessionViewWithoutFinalReply(t *testing.T) {
	recent := []Event{ev("user_message", map[string]any{"text": "faça"}), ev("tool_call", map[string]any{})}
	_, err := buildSessionView(nil, recent)
	if !errors.Is(err, errNoFinalReply) {
		t.Fatalf("err = %v, want errNoFinalReply", err)
	}
}

func TestHumanRequestsFallsBackToAllMessages(t *testing.T) {
	users := []Event{ev("user_message", map[string]any{"text": "handoff from maestro", "origin": map[string]any{"kind": "session"}})}
	if got := humanRequests(users); !reflect.DeepEqual(got, []string{"handoff from maestro"}) {
		t.Fatalf("humanRequests = %q, want the session message when no human message exists", got)
	}
}

func TestWorkspaceName(t *testing.T) {
	for path, want := range map[string]string{
		"/Users/p/Dev/worqio/platform":   "worqio/platform",
		"/Users/p/Dev/protohq/platform":  "protohq/platform",
		"/Users/p/Dev/worqio-platform":   "worqio-platform",
		"/Users/p/Dev/courses/reloaddev": "reloaddev",
		"":                               "",
	} {
		if got := workspaceName(path); got != want {
			t.Errorf("workspaceName(%q) = %q, want %q", path, got, want)
		}
	}
}
