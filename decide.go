package main

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed bank.json
var bankJSON []byte

// Bank holds the Jev questions and the rules that turn their answers into labels.
type Bank struct {
	Guard string `json:"guard"`
	// Single are the groups with one label per session, such as Type, Business and Money.
	Single map[string]SingleGroup `json:"single"`
	// Flags are labels that Jev decides once per session, such as Agent-run.
	Flags map[string]FlagRule `json:"flags"`
	Needs NeedsRule           `json:"needs"`
}

// SingleGroup is one single-mode label group that a Jev choice question decides.
type SingleGroup struct {
	Version  string            `json:"version"`
	Group    string            `json:"group"`
	Question Question          `json:"question"`
	Labels   map[string]string `json:"labels"`
	Policy   TypePolicy        `json:"policy"`
	// TitlePrefixes maps a lower-case title prefix such as "spec:" to an option.
	// A session title with that prefix sets the option without the Jev answer.
	TitlePrefixes map[string]string `json:"title_prefixes,omitempty"`
}

// FlagRule is one label in a multiple-mode group that a Jev yes/no question decides.
type FlagRule struct {
	Version   string   `json:"version"`
	Group     string   `json:"group"`
	Label     string   `json:"label"`
	Question  Question `json:"question"`
	Threshold float64  `json:"threshold"`
}

// NeedsRule decides the Status of a session: what the last agent reply waits for from
// Pedro, or a rest state when nothing waits on him.
type NeedsRule struct {
	Version   string              `json:"version"`
	Group     string              `json:"group"`
	Labels    map[string]string   `json:"labels"`
	Questions map[string]Question `json:"questions"`
	// RestQuestion is a choice question with one option per Rest label, such as done
	// and idle. Its best option becomes the status when no kind waits on Pedro.
	// Empty leaves the group without a label in that case.
	RestQuestion string            `json:"rest_question,omitempty"`
	Rest         map[string]string `json:"rest,omitempty"`
	// KindQuestion is a choice question with the option "none" and one option per kind.
	// When it is set, its best option is the main kind and the noul questions only add
	// secondary kinds at SecondaryThreshold or more. Zero turns secondary kinds off.
	KindQuestion       string   `json:"kind_question,omitempty"`
	SecondaryThreshold float64  `json:"secondary_threshold,omitempty"`
	VetoQuestion       string   `json:"veto_question"`
	VetoThreshold      float64  `json:"veto_threshold"`
	Threshold          float64  `json:"threshold"`
	BannerPatterns     []string `json:"banner_patterns"`
	BannerFallback     bool     `json:"banner_fallback"`
	Focus              struct {
		Question  string  `json:"question"`
		Group     string  `json:"group"`
		Label     string  `json:"label"`
		Threshold float64 `json:"threshold"`
	} `json:"focus"`
}

// TypePolicy sets how sure Jev must be before a single-group label changes.
type TypePolicy struct {
	ApplyMin           float64 `json:"apply_min"`
	SwitchMin          float64 `json:"switch_min"`
	SwitchCurrentMax   float64 `json:"switch_current_max"`
	OverrideMin        float64 `json:"override_min"`
	OverrideCurrentMax float64 `json:"override_current_max"`
	// SwitchConfirmRuns is how many runs in a row must pick the same new option before a switch.
	SwitchConfirmRuns int `json:"switch_confirm_runs"`
}

// loadBank reads the bank at path, or the embedded bank when path is empty.
func loadBank(path string) (Bank, error) {
	var b Bank
	raw := bankJSON
	if path != "" {
		var err error
		if raw, err = os.ReadFile(path); err != nil {
			return b, fmt.Errorf("bank: %w", err)
		}
	}
	if err := json.Unmarshal(raw, &b); err != nil {
		return b, fmt.Errorf("bank %s: %w", cmp.Or(path, "embedded"), err)
	}
	if err := b.validate(); err != nil {
		return b, fmt.Errorf("bank %s: %w", cmp.Or(path, "embedded"), err)
	}
	return b, nil
}

// validate checks that every label has a question option and every rule names a question.
func (b Bank) validate() error {
	var errs []error
	for _, key := range sortedKeys(b.Single) {
		g := b.Single[key]
		if len(g.Labels) != len(g.Question.Criteria) {
			errs = append(errs, fmt.Errorf("single %s: %d labels, %d criteria", key, len(g.Labels), len(g.Question.Criteria)))
		}
		for _, opt := range sortedKeys(g.Labels) {
			if _, ok := g.Question.Criteria[opt]; !ok {
				errs = append(errs, fmt.Errorf("single %s: label %q has no criterion", key, opt))
			}
		}
		for _, prefix := range sortedKeys(g.TitlePrefixes) {
			if _, ok := g.Labels[g.TitlePrefixes[prefix]]; !ok {
				errs = append(errs, fmt.Errorf("single %s: title prefix %q names unknown option %q", key, prefix, g.TitlePrefixes[prefix]))
			}
		}
	}
	n := b.Needs
	for _, kind := range sortedKeys(n.Labels) {
		if _, ok := n.Questions[kind]; !ok {
			errs = append(errs, fmt.Errorf("needs: kind %q has no question", kind))
		}
	}
	for _, key := range []string{n.VetoQuestion, n.Focus.Question} {
		if _, ok := n.Questions[key]; !ok {
			errs = append(errs, fmt.Errorf("needs: question %q is missing", key))
		}
	}
	if n.KindQuestion != "" {
		crit := n.Questions[n.KindQuestion].Criteria
		if _, ok := crit["none"]; !ok || len(crit) != len(n.Labels)+1 {
			errs = append(errs, fmt.Errorf("needs: kind question options %v must be none plus the kinds", sortedKeys(crit)))
		}
		for _, kind := range sortedKeys(n.Labels) {
			if _, ok := crit[kind]; !ok {
				errs = append(errs, fmt.Errorf("needs: kind question has no option %q", kind))
			}
		}
	}
	if n.RestQuestion != "" || len(n.Rest) > 0 {
		q, ok := n.Questions[n.RestQuestion]
		if !ok || q.Type != "choice" || len(q.Criteria) != len(n.Rest) {
			errs = append(errs, fmt.Errorf("needs: rest question %q must be a choice with one option per rest label", n.RestQuestion))
		}
		for _, opt := range sortedKeys(n.Rest) {
			if _, ok := q.Criteria[opt]; !ok {
				errs = append(errs, fmt.Errorf("needs: rest question has no option %q", opt))
			}
			if _, ok := n.Labels[opt]; ok {
				errs = append(errs, fmt.Errorf("needs: %q is both a kind and a rest option", opt))
			}
		}
	}
	return errors.Join(errs...)
}

// Version names every bank part, for the decision log.
func (b Bank) Version() string {
	var parts []string
	for _, key := range sortedKeys(b.Single) {
		parts = append(parts, b.Single[key].Version)
	}
	for _, key := range sortedKeys(b.Flags) {
		parts = append(parts, b.Flags[key].Version)
	}
	return strings.Join(append(parts, b.Needs.Version), "+")
}

func (b Bank) withGuard(q Question) Question {
	instr := map[string]string{"guard": b.Guard}
	for k, v := range q.Instructions {
		instr[k] = v
	}
	return Question{Type: q.Type, Instructions: instr, Criteria: q.Criteria}
}

// NeedsResult is the decision about what waits on Pedro.
type NeedsResult struct {
	Answers map[string]float64 `json:"answers"`
	Kind    map[string]float64 `json:"kind,omitempty"`
	Banner  bool               `json:"banner"`
	Veto    bool               `json:"veto"`
	Kinds   []string           `json:"kinds"`
	Rest    string             `json:"rest,omitempty"`
	Focus   bool               `json:"focus"`
}

// decideNeeds turns the needs answers into the kinds that block on Pedro. When no kind
// blocks, it takes the best rest option. answers holds the noul answers. kindProbs and
// restProbs hold the probabilities of KindQuestion and RestQuestion.
func decideNeeds(r NeedsRule, answers, kindProbs, restProbs map[string]float64, finalReply string) NeedsResult {
	low := strings.ToLower(finalReply)
	banner := false
	for _, p := range r.BannerPatterns {
		if strings.Contains(low, strings.ToLower(p)) {
			banner = true
		}
	}
	res := NeedsResult{Answers: answers, Kind: kindProbs, Banner: banner, Kinds: []string{}}
	if r.KindQuestion != "" {
		res.Kinds = mainKinds(r, answers, kindProbs)
	} else {
		res.Veto, res.Kinds = noulKinds(r, answers, banner)
	}
	res.Focus = len(res.Kinds) > 0 && answers[r.Focus.Question] >= r.Focus.Threshold
	if len(res.Kinds) == 0 && len(r.Rest) > 0 {
		if best := argmax(restProbs); r.Rest[best] != "" {
			res.Rest = best
		}
	}
	return res
}

// mainKinds takes the best option of the kind question, plus the secondary kinds.
func mainKinds(r NeedsRule, answers, kindProbs map[string]float64) []string {
	main := argmax(kindProbs)
	if _, ok := r.Labels[main]; !ok {
		return []string{}
	}
	kinds := []string{}
	for _, kind := range sortedKeys(r.Labels) {
		if kind == main || (r.SecondaryThreshold > 0 && answers[kind] >= r.SecondaryThreshold) {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

// noulKinds keeps each kind over the threshold. The offer veto clears the kinds unless
// an attention banner is present. With a banner and no kind over the threshold, the
// strongest kind other than retry wins.
func noulKinds(r NeedsRule, answers map[string]float64, banner bool) (bool, []string) {
	if answers[r.VetoQuestion] >= r.VetoThreshold && !(r.BannerFallback && banner) {
		return true, []string{}
	}
	kinds := []string{}
	for _, kind := range sortedKeys(r.Labels) {
		if answers[kind] >= r.Threshold {
			kinds = append(kinds, kind)
		}
	}
	if len(kinds) == 0 && r.BannerFallback && banner {
		best := ""
		for _, kind := range sortedKeys(r.Labels) {
			if kind != "retry" && (best == "" || answers[kind] > answers[best]) {
				best = kind
			}
		}
		if best != "" {
			kinds = []string{best}
		}
	}
	return false, kinds
}

// titleOption returns the option that the session title names, or "".
func titleOption(g SingleGroup, title string) string {
	low := strings.ToLower(strings.TrimSpace(title))
	for _, prefix := range sortedKeys(g.TitlePrefixes) {
		if strings.HasPrefix(low, prefix) {
			return g.TitlePrefixes[prefix]
		}
	}
	return ""
}

// oneHot gives probability 1 to option and 0 to the others.
func oneHot(probs map[string]float64, option string) map[string]float64 {
	out := make(map[string]float64, len(probs))
	for k := range probs {
		out[k] = 0
	}
	out[option] = 1
	return out
}

// ChoiceResult is the decision for one single group.
type ChoiceResult struct {
	Probabilities map[string]float64 `json:"probabilities"`
	Best          string             `json:"best"`
	Current       string             `json:"current"`
	Target        string             `json:"target"`
	Reason        string             `json:"reason"`
	HumanSet      bool               `json:"human_set"`
}

// decideType picks the option to keep or set. current is the option on the session now.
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
// One phase of the work, such as a release at the end, then does not change the label.
func confirmSwitch(p TypePolicy, rec *GroupRecord, current, target, reason string) (string, string) {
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
	best := ""
	for _, k := range sortedKeys(probs) {
		if best == "" || probs[k] > probs[best] {
			best = k
		}
	}
	return best
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Classification is the full result of one run on one session.
type Classification struct {
	SessionID string                   `json:"session_id"`
	Single    map[string]*ChoiceResult `json:"single,omitempty"`
	Flags     map[string]float64       `json:"flags,omitempty"`
	Needs     *NeedsResult             `json:"needs,omitempty"`
	Changes   []string                 `json:"changes,omitempty"`
	Action    string                   `json:"action"`
	Cost      float64                  `json:"cost"`
	LatencyMS int64                    `json:"latency_ms"`
	Errors    []string                 `json:"errors,omitempty"`
}

// Judgement holds the raw Jev answers for one session.
type Judgement struct {
	Choices map[string]map[string]float64
	Flags   map[string]float64
	Needs   *NeedsResult
	Cost    float64
	Errors  []string
}

// Classifier runs the Jev questions and applies labels.
type Classifier struct {
	bank Bank
	cfg  Config
	jev  *JevClient
	cz   *Compozy
	// hint is the session name and workspace from a hook payload. It saves a session lookup.
	hint SessionMeta
}

func newClassifier(cfg Config) (*Classifier, error) {
	bank, err := loadBank(cfg.BankFile)
	if err != nil {
		return nil, err
	}
	cz, err := newCompozy()
	if err != nil {
		return nil, err
	}
	return &Classifier{bank: bank, cfg: cfg, jev: newJevClient(cfg.apiKey(), cfg.Model), cz: cz}, nil
}

// Judge asks Jev about one session view in two parallel calls. It does not touch labels.
// The work call reads the goal of the session. The reply call reads the last agent reply.
func (c *Classifier) Judge(ctx context.Context, view SessionView) Judgement {
	j := Judgement{Choices: map[string]map[string]float64{}, Flags: map[string]float64{}}
	var wg sync.WaitGroup
	var mu sync.Mutex
	fail := func(what string, err error) {
		mu.Lock()
		j.Errors = append(j.Errors, what+": "+err.Error())
		mu.Unlock()
	}
	work := map[string]Question{}
	if !c.cfg.DisableType {
		for key, g := range c.bank.Single {
			work[key] = c.bank.withGuard(g.Question)
		}
		for key, f := range c.bank.Flags {
			work[key] = c.bank.withGuard(f.Question)
		}
	}
	if len(work) > 0 {
		wg.Go(func() {
			d, err := c.jev.Decide(ctx, view.Type(), work)
			if err != nil {
				fail("work", err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if d.Cost != nil {
				j.Cost += *d.Cost
			}
			for key, g := range c.bank.Single {
				probs := d.Answers[key].Probabilities
				if opt := titleOption(g, view.Name); opt != "" && len(probs) > 0 {
					probs = oneHot(probs, opt)
				}
				j.Choices[key] = probs
			}
			for key := range c.bank.Flags {
				if a := d.Answers[key]; a.Noul != nil {
					j.Flags[key] = *a.Noul
				}
			}
		})
	}
	if !c.cfg.DisableOnMe && len(c.bank.Needs.Questions) > 0 {
		wg.Go(func() {
			qs := map[string]Question{}
			for id, q := range c.bank.Needs.Questions {
				qs[id] = c.bank.withGuard(q)
			}
			d, err := c.jev.Decide(ctx, view.OnMe(), qs)
			if err != nil {
				fail("needs", err)
				return
			}
			answers := map[string]float64{}
			for id, a := range d.Answers {
				if a.Noul != nil {
					answers[id] = *a.Noul
				}
			}
			n := c.bank.Needs
			r := decideNeeds(n, answers, d.Answers[n.KindQuestion].Probabilities, d.Answers[n.RestQuestion].Probabilities, view.FinalReply)
			mu.Lock()
			defer mu.Unlock()
			if d.Cost != nil {
				j.Cost += *d.Cost
			}
			j.Needs = &r
		})
	}
	wg.Wait()
	return j
}

// plan collects the label changes of one run.
type plan struct {
	add, remove []string
	changes     []string
	errors      []string
}

// toggle adds or removes one label so that its presence matches want.
func (p *plan) toggle(cur []string, id string, want bool, name string) {
	has := slices.Contains(cur, id)
	switch {
	case want && !has:
		p.add = append(p.add, id)
		p.changes = append(p.changes, name+" +")
	case !want && has:
		p.remove = append(p.remove, id)
		p.changes = append(p.changes, name+" -")
	}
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
	view, err := LoadSessionView(ctx, c.cz, sessionID, c.hint)
	if err != nil {
		if err == errNoFinalReply {
			return c.retryEmptyReply(ctx, sessionID, view, apply)
		}
		return out, err
	}
	j := c.Judge(ctx, view)
	out.Cost, out.Errors, out.Needs = j.Cost, j.Errors, j.Needs

	unlock, err := lockState()
	if err != nil {
		return out, err
	}
	defer unlock()
	ledger := readLedger()
	rec := ledger[sessionID]
	if rec.Groups == nil {
		rec.Groups = map[string]GroupRecord{}
	}

	cat, err := c.cz.Catalog(ctx)
	if err != nil {
		return out, err
	}
	cur, err := c.cz.Labels(ctx, sessionID)
	if err != nil {
		return out, err
	}
	var p plan
	applied := map[string]string{}
	for _, key := range sortedKeys(c.bank.Single) {
		probs := j.Choices[key]
		if probs == nil {
			continue
		}
		g := c.bank.Single[key]
		r, gr := c.decideSingle(&p, cat, cur.LabelIDs, g, key, probs, rec.Groups[key], rec.Seen)
		if out.Single == nil {
			out.Single = map[string]*ChoiceResult{}
		}
		out.Single[key] = r
		rec.Groups[key] = gr
		applied[key] = r.Target
	}
	for _, key := range sortedKeys(c.bank.Flags) {
		v, ok := j.Flags[key]
		if !ok {
			continue
		}
		if out.Flags == nil {
			out.Flags = map[string]float64{}
		}
		out.Flags[key] = v
		// A flag is decided once. Later runs leave it to Pedro.
		if _, decided := rec.Groups[key]; decided {
			continue
		}
		f := c.bank.Flags[key]
		id, ok := cat.GroupLabels(f.Group)[f.Label]
		if !ok {
			p.errors = append(p.errors, key+": label "+f.Label+" is missing from the "+f.Group+" group")
			continue
		}
		want := v >= f.Threshold
		if want {
			p.toggle(cur.LabelIDs, id, true, key)
		}
		rec.Groups[key] = GroupRecord{Value: fmt.Sprint(want)}
	}
	if j.Needs != nil {
		c.planNeeds(&p, cat, cur.LabelIDs, j.Needs.Kinds, j.Needs.Rest, j.Needs.Focus)
	}
	out.Changes, out.Errors = p.changes, append(out.Errors, p.errors...)

	switch {
	case len(p.add)+len(p.remove) == 0:
		out.Action = "unchanged"
	case !apply:
		out.Action = "dry_run"
	default:
		if err := c.cz.UpdateLabels(ctx, sessionID, cur, p.add, p.remove); err != nil {
			return out, err
		}
		out.Action = "applied"
	}
	if apply {
		for key, target := range applied {
			gr := rec.Groups[key]
			if target != "" && target != gr.Value {
				// This run set the label, so a person did not choose it.
				gr.Human = false
			}
			if target != "" {
				gr.Value = target
			}
			rec.Groups[key] = gr
		}
		rec.Seen, rec.UpdatedAt = true, time.Now().UTC().Format(time.RFC3339)
		ledger[sessionID] = rec
		if err := writeLedger(ledger); err != nil {
			out.Errors = append(out.Errors, "ledger: "+err.Error())
		}
	}
	out.LatencyMS = time.Since(start).Milliseconds()
	return out, nil
}

// decideSingle plans the change for one single group and returns the updated ledger record.
func (c *Classifier) decideSingle(p *plan, cat Catalog, cur []string, g SingleGroup, key string,
	probs map[string]float64, gr GroupRecord, seen bool) (*ChoiceResult, GroupRecord) {
	ids := cat.GroupLabels(g.Group)
	optionByID := map[string]string{}
	for option, name := range g.Labels {
		if id, ok := ids[name]; ok {
			optionByID[id] = option
		}
	}
	current := ""
	for _, id := range cur {
		if opt, ok := optionByID[id]; ok {
			current = opt
		}
	}
	// A person changed the label since the last run when it differs from what this extension left.
	if seen && gr.Value != current {
		gr.Human = true
	}
	target, reason := decideType(g.Policy, probs, current, gr.Human)
	target, reason = confirmSwitch(g.Policy, &gr, current, target, reason)
	r := &ChoiceResult{Probabilities: probs, Best: argmax(probs), Current: current, Target: target, Reason: reason, HumanSet: gr.Human}
	if target != "" && target != current {
		id, ok := ids[g.Labels[target]]
		if !ok {
			p.errors = append(p.errors, key+": label "+g.Labels[target]+" is missing from the "+g.Group+" group")
			r.Target = current
			return r, gr
		}
		p.add = append(p.add, id)
		// Remove every other label of the group, also a retired one such as Ops.
		for _, other := range cat.AllGroupLabelIDs(g.Group) {
			if other != id && slices.Contains(cur, other) {
				p.remove = append(p.remove, other)
			}
		}
		p.changes = append(p.changes, fmt.Sprintf("%s %s -> %s", key, orNone(current), target))
	}
	return r, gr
}

// planNeeds makes the Status labels match kinds or the rest option, and sets Focus.
// Several kinds and rest options can share one label, such as Needs me. Every other
// label of the group is removed, so a retired label does not stay on the session.
func (c *Classifier) planNeeds(p *plan, cat Catalog, cur []string, kinds []string, rest string, focus bool) {
	r := c.bank.Needs
	ids := cat.GroupLabels(r.Group)
	want := map[string]bool{}
	for _, kind := range kinds {
		want[r.Labels[kind]] = true
	}
	if rest != "" {
		want[r.Rest[rest]] = true
	}
	names := map[string]bool{}
	for _, m := range []map[string]string{r.Labels, r.Rest} {
		for _, name := range m {
			names[name] = true
		}
	}
	known := map[string]bool{}
	for _, name := range sortedKeys(names) {
		id, ok := ids[name]
		if !ok {
			p.errors = append(p.errors, "needs: label "+name+" is missing from the "+r.Group+" group")
			continue
		}
		known[id] = true
		p.toggle(cur, id, want[name], "status_"+strings.ToLower(strings.ReplaceAll(name, " ", "_")))
	}
	for _, id := range cat.AllGroupLabelIDs(r.Group) {
		if !known[id] {
			p.toggle(cur, id, false, "status_retired")
		}
	}
	if r.Focus.Label != "" {
		if id, ok := cat.GroupLabels(r.Focus.Group)[r.Focus.Label]; ok {
			p.toggle(cur, id, focus, "focus")
		} else {
			p.errors = append(p.errors, "focus: label "+r.Focus.Label+" is missing from the "+r.Focus.Group+" group")
		}
	}
}

// emptyReplyKind is the Status kind for a stopped turn with no final reply.
const emptyReplyKind = "retry"

// retryEmptyReply handles a session with no final reply. A session that runs or has
// queued input is skipped. A session with no request is skipped too, because an
// always-on agent only posts reports. A stopped session with a request ended its turn
// on an error, a stop or an interruption, so it gets the Retry status with no Jev call.
func (c *Classifier) retryEmptyReply(ctx context.Context, sessionID string, view SessionView, apply bool) (Classification, error) {
	out := Classification{SessionID: sessionID, Action: "no_final_reply"}
	if _, ok := c.bank.Needs.Labels[emptyReplyKind]; !ok || view.LastToAgent == "" {
		return out, nil
	}
	busy, err := c.cz.Busy(ctx, sessionID)
	if err != nil || busy {
		return out, err
	}
	cur, err := c.cz.Labels(ctx, sessionID)
	if err != nil {
		return out, err
	}
	cat, err := c.cz.Catalog(ctx)
	if err != nil {
		return out, err
	}
	var p plan
	c.planNeeds(&p, cat, cur.LabelIDs, []string{emptyReplyKind}, "", false)
	out.Action, out.Changes = "empty_reply_retry", p.changes
	if len(p.add)+len(p.remove) == 0 {
		return out, nil
	}
	if !apply {
		out.Action = "dry_run"
		return out, nil
	}
	if err := c.cz.UpdateLabels(ctx, sessionID, cur, p.add, p.remove); err != nil {
		return out, err
	}
	return out, nil
}

// ClearNeeds removes the Status and Focus labels. It runs when Pedro starts a new turn,
// because his message answers what the session waited for.
func (c *Classifier) ClearNeeds(ctx context.Context, sessionID string, apply bool) (Classification, error) {
	out := Classification{SessionID: sessionID, Action: "unchanged"}
	cur, err := c.cz.Labels(ctx, sessionID)
	if err != nil {
		if errors.Is(err, errNotLabelRoot) {
			out.Action = "not_label_root"
			return out, nil
		}
		return out, err
	}
	cat, err := c.cz.Catalog(ctx)
	if err != nil {
		return out, err
	}
	var p plan
	c.planNeeds(&p, cat, cur.LabelIDs, nil, "", false)
	out.Changes = p.changes
	if len(p.remove) == 0 {
		return out, nil
	}
	if !apply {
		out.Action = "dry_run"
		return out, nil
	}
	if err := c.cz.UpdateLabels(ctx, sessionID, cur, nil, p.remove); err != nil {
		return out, err
	}
	out.Action = "cleared"
	return out, nil
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
