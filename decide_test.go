package main

import "testing"

func TestDecideType(t *testing.T) {
	bank, err := loadBank()
	if err != nil {
		t.Fatal(err)
	}
	p := bank.Type.Policy
	tests := []struct {
		name       string
		probs      map[string]float64
		current    string
		human      bool
		wantTarget string
		wantReason string
	}{
		{"first label when sure", map[string]float64{"build": 0.8, "fix": 0.2}, "", false, "build", "first"},
		{"no label when unsure", map[string]float64{"build": 0.4, "fix": 0.35, "ops": 0.25}, "", false, "", "low_confidence"},
		{"keep the same label", map[string]float64{"build": 0.9, "fix": 0.1}, "build", false, "build", "keep"},
		{"switch when work changed", map[string]float64{"spec": 0.85, "fix": 0.05, "build": 0.1}, "fix", false, "spec", "switch"},
		{"keep when the current label is still likely", map[string]float64{"spec": 0.7, "fix": 0.3}, "fix", false, "fix", "keep_unsure"},
		{"keep a human label on a normal switch", map[string]float64{"spec": 0.85, "fix": 0.05, "build": 0.1}, "fix", true, "fix", "keep_human"},
		{"override a human label only when certain", map[string]float64{"spec": 0.97, "fix": 0.01, "build": 0.02}, "fix", true, "spec", "override_human"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, reason := decideType(p, tt.probs, tt.current, tt.human)
			if target != tt.wantTarget || reason != tt.wantReason {
				t.Fatalf("decideType = (%q, %q), want (%q, %q)", target, reason, tt.wantTarget, tt.wantReason)
			}
		})
	}
}

func TestCombineOnMe(t *testing.T) {
	bank, err := loadBank()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name      string
		answers   map[string]float64
		reply     string
		wantLabel bool
		wantScore float64
	}{
		{"blocking question", map[string]float64{"blocking_question": 0.8, "manual_action": 0.1, "review_requested": 0.1, "offer_only": 0.1}, "Qual opção?", true, 0.8},
		{"nothing asked", map[string]float64{"blocking_question": 0.1, "manual_action": 0.1, "review_requested": 0.2, "offer_only": 0.9}, "Pronto.", false, 0},
		{"banner lifts the score", map[string]float64{"blocking_question": 0.1, "manual_action": 0.2, "review_requested": 0.1, "offer_only": 0.1}, "# SUA ATENÇÃO É NECESSÁRIA\nreinicie o daemon", true, 0.9},
		{"veto beats a banner", map[string]float64{"blocking_question": 0.1, "manual_action": 0.2, "review_requested": 0.1, "offer_only": 0.8}, "YOUR ATTENTION IS REQUIRED", false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := combineOnMe(bank, tt.answers, tt.reply)
			if got.Label != tt.wantLabel || got.Score != tt.wantScore {
				t.Fatalf("combineOnMe = label %v score %v, want label %v score %v", got.Label, got.Score, tt.wantLabel, tt.wantScore)
			}
		})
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
	p := TypePolicy{SwitchConfirmRuns: 2}
	var rec LedgerRecord

	target, reason := confirmSwitch(p, &rec, "spec", "ops", "switch")
	if target != "spec" || reason != "switch_pending" {
		t.Fatalf("first run = %s %s, want spec switch_pending", target, reason)
	}
	// A keep between two switch runs resets the count.
	confirmSwitch(p, &rec, "spec", "spec", "keep_unsure")
	if target, _ = confirmSwitch(p, &rec, "spec", "ops", "switch"); target != "spec" {
		t.Fatalf("switch after reset = %s, want spec", target)
	}
	// A different new option restarts the count.
	if target, _ = confirmSwitch(p, &rec, "spec", "build", "switch"); target != "spec" {
		t.Fatalf("other option = %s, want spec", target)
	}
	if target, reason = confirmSwitch(p, &rec, "spec", "build", "switch"); target != "build" || reason != "switch" {
		t.Fatalf("second run = %s %s, want build switch", target, reason)
	}
	if rec.Pending != "" || rec.PendingRuns != 0 {
		t.Fatalf("pending not cleared: %+v", rec)
	}
}
