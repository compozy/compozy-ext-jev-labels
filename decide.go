package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed bank.json
var bankJSON []byte

// Bank holds the Jev questions and the thresholds that combine their answers.
type Bank struct {
	Guard string `json:"guard"`
	OnMe  struct {
		Version        string              `json:"version"`
		Questions      map[string]Question `json:"questions"`
		BannerPatterns []string            `json:"banner_patterns"`
		VetoThreshold  float64             `json:"veto_threshold"`
		OnThreshold    float64             `json:"on_threshold"`
		VetoQuestion   string              `json:"veto_question"`
	} `json:"on_me"`
	Type struct {
		Version  string            `json:"version"`
		Question Question          `json:"question"`
		Labels   map[string]string `json:"labels"`
		Policy   TypePolicy
	} `json:"type"`
}

// TypePolicy sets how sure Jev must be before the Type label changes.
type TypePolicy struct {
	ApplyMin           float64 `json:"apply_min"`
	SwitchMin          float64 `json:"switch_min"`
	SwitchCurrentMax   float64 `json:"switch_current_max"`
	OverrideMin        float64 `json:"override_min"`
	OverrideCurrentMax float64 `json:"override_current_max"`
	// SwitchConfirmRuns is how many runs in a row must pick the same new option before a switch.
	SwitchConfirmRuns int `json:"switch_confirm_runs"`
}

const (
	statusGroup = "Status"
	typeGroup   = "Type"
	onMeLabel   = "On me"
)

func loadBank() (Bank, error) {
	var b Bank
	if err := json.Unmarshal(bankJSON, &b); err != nil {
		return b, fmt.Errorf("bank: %w", err)
	}
	var raw struct {
		Type TypePolicy `json:"type"`
	}
	if err := json.Unmarshal(bankJSON, &raw); err != nil {
		return b, fmt.Errorf("bank policy: %w", err)
	}
	b.Type.Policy = raw.Type
	return b, nil
}

func (b Bank) withGuard(q Question) Question {
	instr := map[string]string{"guard": b.Guard}
	for k, v := range q.Instructions {
		instr[k] = v
	}
	return Question{Type: q.Type, Instructions: instr, Criteria: q.Criteria}
}

// OnMeResult is the combined On me decision.
type OnMeResult struct {
	Answers map[string]float64 `json:"answers"`
	Banner  bool               `json:"banner"`
	Veto    bool               `json:"veto"`
	Score   float64            `json:"score"`
	Label   bool               `json:"label"`
}

// combineOnMe applies the v5 rule: max of the signals, a banner counts 0.9, the veto zeroes it.
func combineOnMe(b Bank, answers map[string]float64, finalReply string) OnMeResult {
	low := strings.ToLower(finalReply)
	banner := false
	for _, p := range b.OnMe.BannerPatterns {
		if strings.Contains(low, strings.ToLower(p)) {
			banner = true
		}
	}
	signal := 0.0
	for id, v := range answers {
		if id != b.OnMe.VetoQuestion && v > signal {
			signal = v
		}
	}
	if banner && signal < 0.9 {
		signal = 0.9
	}
	veto := answers[b.OnMe.VetoQuestion] >= b.OnMe.VetoThreshold
	score := signal
	if veto {
		score = 0
	}
	return OnMeResult{Answers: answers, Banner: banner, Veto: veto, Score: score, Label: score >= b.OnMe.OnThreshold}
}

// TypeResult is the Type decision for one session.
type TypeResult struct {
	Probabilities map[string]float64 `json:"probabilities"`
	Best          string             `json:"best"`
	Current       string             `json:"current"`
	Target        string             `json:"target"`
	Reason        string             `json:"reason"`
	HumanSet      bool               `json:"human_set"`
}

// decideType picks the Type option to keep or set. current is the option on the session now.
// humanSet means a person chose current, so a change needs a higher bar.
func decideType(p TypePolicy, probs map[string]float64, current string, humanSet bool) (target, reason string) {
	best := argmax(probs)
	switch {
	case current == "" && probs[best] >= p.ApplyMin:
		return best, "first"
	case current == "":
		return "", "low_confidence"
	case best == current:
		return current, "keep"
	case humanSet && probs[best] >= p.OverrideMin && probs[current] <= p.OverrideCurrentMax:
		return best, "override_human"
	case humanSet:
		return current, "keep_human"
	case probs[best] >= p.SwitchMin && probs[current] <= p.SwitchCurrentMax:
		return best, "switch"
	default:
		return current, "keep_unsure"
	}
}

// confirmSwitch holds a switch until SwitchConfirmRuns runs in a row pick the same option.
// One phase of the work, such as a release at the end, then does not change the Type.
func confirmSwitch(p TypePolicy, rec *LedgerRecord, current, target, reason string) (string, string) {
	if reason != "switch" && reason != "override_human" {
		rec.Pending, rec.PendingRuns = "", 0
		return target, reason
	}
	if rec.Pending == target {
		rec.PendingRuns++
	} else {
		rec.Pending, rec.PendingRuns = target, 1
	}
	if rec.PendingRuns < p.SwitchConfirmRuns {
		return current, reason + "_pending"
	}
	rec.Pending, rec.PendingRuns = "", 0
	return target, reason
}

func argmax(probs map[string]float64) string {
	keys := make([]string, 0, len(probs))
	for k := range probs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	best := ""
	for _, k := range keys {
		if best == "" || probs[k] > probs[best] {
			best = k
		}
	}
	return best
}

// Classification is the full result of one run on one session.
type Classification struct {
	SessionID string      `json:"session_id"`
	Type      *TypeResult `json:"type,omitempty"`
	OnMe      *OnMeResult `json:"on_me,omitempty"`
	Changes   []string    `json:"changes,omitempty"`
	Action    string      `json:"action"`
	Cost      float64     `json:"cost"`
	LatencyMS int64       `json:"latency_ms"`
	Errors    []string    `json:"errors,omitempty"`
}

// Classifier runs the Jev questions and applies labels.
type Classifier struct {
	bank Bank
	cfg  Config
	jev  *JevClient
	cz   *Compozy
}

func newClassifier(cfg Config) (*Classifier, error) {
	bank, err := loadBank()
	if err != nil {
		return nil, err
	}
	cz, err := newCompozy()
	if err != nil {
		return nil, err
	}
	return &Classifier{bank: bank, cfg: cfg, jev: newJevClient(cfg.apiKey(), cfg.Model), cz: cz}, nil
}

// Judge asks Jev about one session view. It returns raw answers without touching labels.
func (c *Classifier) Judge(ctx context.Context, view SessionView) (typeProbs map[string]float64, onMe *OnMeResult, cost float64, errs []string) {
	var wg sync.WaitGroup
	var mu sync.Mutex
	addCost := func(d Decision) {
		if d.Cost != nil {
			mu.Lock()
			cost += *d.Cost
			mu.Unlock()
		}
	}
	fail := func(what string, err error) {
		mu.Lock()
		errs = append(errs, what+": "+err.Error())
		mu.Unlock()
	}
	if !c.cfg.DisableType {
		wg.Go(func() {
			q := map[string]Question{"type": c.bank.withGuard(c.bank.Type.Question)}
			d, err := c.jev.Decide(ctx, view.Type(), q)
			if err != nil {
				fail("type", err)
				return
			}
			addCost(d)
			mu.Lock()
			typeProbs = d.Answers["type"].Probabilities
			mu.Unlock()
		})
	}
	if !c.cfg.DisableOnMe {
		wg.Go(func() {
			qs := map[string]Question{}
			for id, q := range c.bank.OnMe.Questions {
				qs[id] = c.bank.withGuard(q)
			}
			d, err := c.jev.Decide(ctx, view.OnMe(), qs)
			if err != nil {
				fail("on_me", err)
				return
			}
			addCost(d)
			answers := map[string]float64{}
			for id, a := range d.Answers {
				answers[id] = *a.Noul
			}
			r := combineOnMe(c.bank, answers, view.FinalReply)
			mu.Lock()
			onMe = &r
			mu.Unlock()
		})
	}
	wg.Wait()
	return typeProbs, onMe, cost, errs
}

// Run classifies one session and, in active mode, writes the label changes.
func (c *Classifier) Run(ctx context.Context, sessionID string, apply bool) (Classification, error) {
	start := time.Now()
	out := Classification{SessionID: sessionID, Action: "none"}
	// A child session shares the labels of its root. Skip it before Jev runs.
	if _, err := c.cz.Labels(ctx, sessionID); err != nil {
		if errors.Is(err, errNotLabelRoot) {
			out.Action = "not_label_root"
			return out, nil
		}
		return out, err
	}
	view, err := LoadSessionView(ctx, c.cz, sessionID)
	if err != nil {
		if err == errNoFinalReply {
			out.Action = "no_final_reply"
			return out, nil
		}
		return out, err
	}
	typeProbs, onMe, cost, errs := c.Judge(ctx, view)
	out.Cost, out.Errors, out.OnMe = cost, errs, onMe

	unlock, err := lockState()
	if err != nil {
		return out, err
	}
	defer unlock()
	ledger := readLedger()
	rec := ledger[sessionID]

	cat, err := c.cz.Catalog(ctx)
	if err != nil {
		return out, err
	}
	cur, err := c.cz.Labels(ctx, sessionID)
	if err != nil {
		return out, err
	}
	typeIDs := cat.GroupLabels(typeGroup)
	optionByID := map[string]string{}
	for option, name := range c.bank.Type.Labels {
		if id, ok := typeIDs[name]; ok {
			optionByID[id] = option
		}
	}
	currentType := ""
	for _, id := range cur.LabelIDs {
		if opt, ok := optionByID[id]; ok {
			currentType = opt
		}
	}
	// A person changed the Type since the last run when the label differs from what this extension left.
	if rec.Seen && rec.Type != currentType {
		rec.Human = true
	}

	var add, remove []string
	if typeProbs != nil {
		target, reason := decideType(c.bank.Type.Policy, typeProbs, currentType, rec.Human)
		target, reason = confirmSwitch(c.bank.Type.Policy, &rec, currentType, target, reason)
		out.Type = &TypeResult{Probabilities: typeProbs, Best: argmax(typeProbs), Current: currentType,
			Target: target, Reason: reason, HumanSet: rec.Human}
		if target != "" && target != currentType {
			id, ok := typeIDs[c.bank.Type.Labels[target]]
			if !ok {
				out.Errors = append(out.Errors, "type: label "+c.bank.Type.Labels[target]+" is missing from the catalog")
			} else {
				add = append(add, id)
				if currentType != "" {
					remove = append(remove, typeIDs[c.bank.Type.Labels[currentType]])
				}
				out.Changes = append(out.Changes, fmt.Sprintf("type %s -> %s", orNone(currentType), target))
			}
		}
	}
	if onMe != nil {
		if id, ok := cat.GroupLabels(statusGroup)[onMeLabel]; ok {
			has := slices.Contains(cur.LabelIDs, id)
			switch {
			case onMe.Label && !has:
				add = append(add, id)
				out.Changes = append(out.Changes, "on_me +")
			case !onMe.Label && has:
				remove = append(remove, id)
				out.Changes = append(out.Changes, "on_me -")
			}
		} else {
			out.Errors = append(out.Errors, "on_me: label On me is missing from the Status group")
		}
	}

	finalType := currentType
	switch {
	case len(add)+len(remove) == 0:
		out.Action = "unchanged"
	case !apply:
		out.Action = "dry_run"
	default:
		if err := c.cz.UpdateLabels(ctx, sessionID, cur, add, remove); err != nil {
			return out, err
		}
		out.Action = "applied"
		if out.Type != nil && out.Type.Target != "" {
			if out.Type.Target != currentType {
				rec.Human = false
			}
			finalType = out.Type.Target
		}
	}
	if apply {
		rec.Seen, rec.Type, rec.UpdatedAt = true, finalType, time.Now().UTC().Format(time.RFC3339)
		ledger[sessionID] = rec
		if err := writeLedger(ledger); err != nil {
			out.Errors = append(out.Errors, "ledger: "+err.Error())
		}
	}
	out.LatencyMS = time.Since(start).Milliseconds()
	return out, nil
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
