package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// testPolicy holds sample thresholds. apply_min is above 0 to cover the low-confidence case.
var testPolicy = TypePolicy{ApplyMin: 0.6, SwitchMin: 0.7, SwitchCurrentMax: 0.2, OverrideMin: 0.9, OverrideCurrentMax: 0.05, SwitchConfirmRuns: 2}

func TestLoadBank(t *testing.T) {
	if _, err := loadBank(""); err != nil {
		t.Fatalf("embedded bank: %v", err)
	}
	bad := filepath.Join(t.TempDir(), "bank.json")
	raw := `{"single":{"type":{"labels":{"spec":"Spec","fix":"Fix"},"question":{"type":"choice","criteria":{"spec":"s"}}}}}`
	if err := os.WriteFile(bad, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadBank(bad); err == nil {
		t.Fatal("loadBank accepted a bank with a label that has no criterion")
	}
}

func TestDecideType(t *testing.T) {
	tests := []struct {
		name       string
		probs      map[string]float64
		current    string
		human      bool
		wantTarget string
		wantReason string
	}{
		{"first label when sure", map[string]float64{"feature": 0.8, "fix": 0.2}, "", false, "feature", "first"},
		{"no label when unsure", map[string]float64{"feature": 0.4, "fix": 0.35, "setup": 0.25}, "", false, "", "low_confidence"},
		{"keep the same label", map[string]float64{"feature": 0.9, "fix": 0.1}, "feature", false, "feature", "keep"},
		{"switch when work changed", map[string]float64{"spec": 0.85, "fix": 0.05, "feature": 0.1}, "fix", false, "spec", "switch"},
		{"keep when the current label is still likely", map[string]float64{"spec": 0.7, "fix": 0.3}, "fix", false, "fix", "keep_unsure"},
		{"keep a human label on a normal switch", map[string]float64{"spec": 0.85, "fix": 0.05, "feature": 0.1}, "fix", true, "fix", "keep_human"},
		{"override a human label only when certain", map[string]float64{"spec": 0.97, "fix": 0.01, "feature": 0.02}, "fix", true, "spec", "override_human"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, reason := decideType(testPolicy, tt.probs, tt.current, tt.human)
			if target != tt.wantTarget || reason != tt.wantReason {
				t.Fatalf("decideType = (%q, %q), want (%q, %q)", target, reason, tt.wantTarget, tt.wantReason)
			}
		})
	}
}

func TestDecideNeeds(t *testing.T) {
	r := NeedsRule{
		Labels:         map[string]string{"approve": "Approve", "decide": "Decide", "manual": "Manual", "retry": "Retry"},
		VetoQuestion:   "offer_only",
		VetoThreshold:  0.7,
		Threshold:      0.6,
		BannerPatterns: []string{"YOUR ATTENTION IS REQUIRED"},
		BannerFallback: true,
	}
	r.Focus.Question, r.Focus.Threshold = "focus", 0.5
	tests := []struct {
		name      string
		answers   map[string]float64
		reply     string
		wantKinds []string
		wantFocus bool
	}{
		{"one blocking kind", map[string]float64{"decide": 0.8, "approve": 0.2, "offer_only": 0.1}, "Qual opção?", []string{"decide"}, false},
		{"two kinds and a long ask", map[string]float64{"decide": 0.7, "manual": 0.9, "focus": 0.8}, "Rode o setup e escolha.", []string{"decide", "manual"}, true},
		{"focus needs a kind", map[string]float64{"decide": 0.2, "focus": 0.9}, "Pronto.", []string{}, false},
		{"an offer is not a block", map[string]float64{"decide": 0.8, "offer_only": 0.9}, "Se quiser, eu faço X.", []string{}, false},
		{"a banner beats the veto", map[string]float64{"approve": 0.8, "offer_only": 0.9}, "your attention is required", []string{"approve"}, false},
		{"a banner picks the strongest kind but not retry", map[string]float64{"approve": 0.3, "manual": 0.4, "retry": 0.5}, "YOUR ATTENTION IS REQUIRED", []string{"manual"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := decideNeeds(r, tt.answers, nil, nil, tt.reply)
			if !slices.Equal(got.Kinds, tt.wantKinds) || got.Focus != tt.wantFocus {
				t.Fatalf("decideNeeds = kinds %v focus %v, want kinds %v focus %v", got.Kinds, got.Focus, tt.wantKinds, tt.wantFocus)
			}
		})
	}
}

func TestDecideNeedsWithKindQuestion(t *testing.T) {
	r := NeedsRule{
		Labels:             map[string]string{"approve": "Approve", "decide": "Decide", "manual": "Manual"},
		KindQuestion:       "kind",
		SecondaryThreshold: 0.95,
		RestQuestion:       "rest",
		Rest:               map[string]string{"done": "Done", "idle": "Idle"},
	}
	r.Focus.Question, r.Focus.Threshold = "focus", 0.8
	idle := map[string]float64{"done": 0.3, "idle": 0.7}
	tests := []struct {
		name      string
		answers   map[string]float64
		kind      map[string]float64
		rest      map[string]float64
		wantKinds []string
		wantRest  string
		wantFocus bool
	}{
		{"none takes the rest state", map[string]float64{"decide": 0.99, "focus": 0.9}, map[string]float64{"none": 0.7, "decide": 0.3}, idle, []string{}, "idle", false},
		{"the main kind wins", map[string]float64{"manual": 0.9}, map[string]float64{"none": 0.1, "decide": 0.6, "manual": 0.3}, idle, []string{"decide"}, "", false},
		{"a sure noul adds a second kind", map[string]float64{"manual": 0.97, "focus": 0.85}, map[string]float64{"decide": 0.8, "manual": 0.2}, idle, []string{"decide", "manual"}, "", true},
		{"no rest answer leaves no rest state", nil, map[string]float64{"none": 0.9}, nil, []string{}, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := decideNeeds(r, tt.answers, tt.kind, tt.rest, "")
			if !slices.Equal(got.Kinds, tt.wantKinds) || got.Rest != tt.wantRest || got.Focus != tt.wantFocus {
				t.Fatalf("decideNeeds = kinds %v rest %q focus %v, want kinds %v rest %q focus %v", got.Kinds, got.Rest, got.Focus, tt.wantKinds, tt.wantRest, tt.wantFocus)
			}
		})
	}
}

func TestTitleOption(t *testing.T) {
	g := SingleGroup{Labels: map[string]string{"spec": "Spec", "fix": "Fix"}, TitlePrefixes: map[string]string{"spec:": "spec", "fix:": "fix"}}
	for title, want := range map[string]string{"Spec: Labels": "spec", "  fix: login": "fix", "Specs for later": "", "": ""} {
		if got := titleOption(g, title); got != want {
			t.Errorf("titleOption(%q) = %q, want %q", title, got, want)
		}
	}
	got := oneHot(map[string]float64{"spec": 0.2, "fix": 0.8}, "spec")
	if got["spec"] != 1 || got["fix"] != 0 {
		t.Errorf("oneHot = %v", got)
	}
}

func TestValidateAnswersRejectsUnknownChoice(t *testing.T) {
	qs := map[string]Question{"type": {Type: "choice", Criteria: map[string]string{"build": "b", "fix": "f"}}}
	bad := map[string]Answer{"type": {Type: "choice", Choice: "ops", Probabilities: map[string]float64{"build": 0, "fix": 1}}}
	if err := validateAnswers(bad, qs); err == nil {
		t.Fatal("validateAnswers accepted a choice outside the options")
	}
	good := map[string]Answer{"type": {Type: "choice", Choice: "fix", Probabilities: map[string]float64{"build": 0, "fix": 1}}}
	if err := validateAnswers(good, qs); err != nil {
		t.Fatalf("validateAnswers rejected a valid answer: %v", err)
	}
}

func TestConfirmSwitch(t *testing.T) {
	p := testPolicy
	var rec GroupRecord

	target, reason := confirmSwitch(p, &rec, "spec", "setup", "switch")
	if target != "spec" || reason != "switch_pending" {
		t.Fatalf("first run = %s %s, want spec switch_pending", target, reason)
	}
	// A keep between two switch runs resets the count.
	confirmSwitch(p, &rec, "spec", "spec", "keep_unsure")
	if target, _ = confirmSwitch(p, &rec, "spec", "setup", "switch"); target != "spec" {
		t.Fatalf("switch after reset = %s, want spec", target)
	}
	// A different new option restarts the count.
	if target, _ = confirmSwitch(p, &rec, "spec", "feature", "switch"); target != "spec" {
		t.Fatalf("other option = %s, want spec", target)
	}
	if target, reason = confirmSwitch(p, &rec, "spec", "feature", "switch"); target != "feature" || reason != "switch" {
		t.Fatalf("second run = %s %s, want feature switch", target, reason)
	}
	if rec.Pending != "" || rec.PendingRuns != 0 {
		t.Fatalf("pending not cleared: %+v", rec)
	}
}

func TestLedgerMigratesTheV01Record(t *testing.T) {
	old := LedgerRecord{Seen: true, LegacyType: "build", LegacyHuman: true, LegacyPending: "build", LegacyPendingRuns: 1}
	got := old.migrate()
	want := GroupRecord{Value: "feature", Human: true, Pending: "feature", PendingRuns: 1}
	if got.Groups["type"] != want {
		t.Fatalf("migrated type = %+v, want %+v", got.Groups["type"], want)
	}
	if got.LegacyType != "" || got.LegacyHuman || got.LegacyPending != "" || got.LegacyPendingRuns != 0 {
		t.Fatalf("legacy fields not cleared: %+v", got)
	}
	// A v2 record keeps its groups.
	v2 := LedgerRecord{Seen: true, Groups: map[string]GroupRecord{"type": {Value: "spec"}}}
	if got := v2.migrate(); got.Groups["type"].Value != "spec" {
		t.Fatalf("v2 record changed: %+v", got)
	}
}

func TestDecideSingleRemovesRetiredLabel(t *testing.T) {
	var cat Catalog
	raw := `{"groups":[{"id":"g1","name":"Type","mode":"single"}],"labels":[
		{"id":"l-spec","name":"Spec","group_id":"g1"},
		{"id":"l-ops","name":"Ops","group_id":"g1","archived":true}]}`
	if err := json.Unmarshal([]byte(raw), &cat); err != nil {
		t.Fatal(err)
	}
	g := SingleGroup{Group: "Type", Labels: map[string]string{"spec": "Spec"}, Policy: testPolicy}
	var p plan
	c := &Classifier{}
	r, _ := c.decideSingle(&p, cat, []string{"l-ops"}, g, "type", map[string]float64{"spec": 0.9}, GroupRecord{}, false)
	if r.Target != "spec" || !slices.Equal(p.add, []string{"l-spec"}) || !slices.Equal(p.remove, []string{"l-ops"}) {
		t.Fatalf("target %q add %v remove %v, want spec add [l-spec] remove [l-ops]", r.Target, p.add, p.remove)
	}
}

func TestPlanNeedsMapsKindsToSharedLabels(t *testing.T) {
	var cat Catalog
	raw := `{"groups":[{"id":"g1","name":"Status","mode":"single"}],"labels":[
		{"id":"l-needs","name":"Needs me","group_id":"g1"},
		{"id":"l-stuck","name":"Stuck","group_id":"g1"},
		{"id":"l-done","name":"Done","group_id":"g1"},
		{"id":"l-decide","name":"Decide","group_id":"g1"}]}`
	if err := json.Unmarshal([]byte(raw), &cat); err != nil {
		t.Fatal(err)
	}
	c := &Classifier{bank: Bank{Needs: NeedsRule{
		Group:  "Status",
		Labels: map[string]string{"approve": "Needs me", "decide": "Needs me", "retry": "Stuck"},
		Rest:   map[string]string{"done": "Done", "idle": "Stuck"},
	}}}
	tests := []struct {
		name        string
		cur         []string
		kinds       []string
		rest        string
		add, remove []string
	}{
		{"two kinds give one label and drop a retired one", []string{"l-decide"}, []string{"approve", "decide"}, "", []string{"l-needs"}, []string{"l-decide"}},
		{"a rest option shares the label of a kind", []string{"l-done"}, nil, "idle", []string{"l-stuck"}, []string{"l-done"}},
		{"no change when the label is already set", []string{"l-stuck"}, []string{"retry"}, "", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var p plan
			c.planNeeds(&p, cat, tt.cur, tt.kinds, tt.rest, false)
			if !slices.Equal(p.add, tt.add) || !slices.Equal(p.remove, tt.remove) {
				t.Fatalf("add %v remove %v, want add %v remove %v", p.add, p.remove, tt.add, tt.remove)
			}
		})
	}
}
