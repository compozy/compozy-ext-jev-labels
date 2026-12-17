// Command jev-labels is a CompozyOS extension. After each agent turn it asks Jev
// for the Type, Business and Money of the session, the Agent-run flag, and what the
// last reply waits for from the operator (Needs me and Focus). Then it updates the
// labels of the root session. When the operator starts a turn, it clears Needs me.
//
// One binary runs in three modes:
//   - extension: the daemon sends JSON-RPC lines on stdin; it serves tools.
//   - hook: the daemon sends one turn.start or turn.end payload on stdin; it starts a detached worker.
//   - cli: `jev-labels state|classify <session-id> [--apply]` for diagnosis and backfill.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	compozysdk "github.com/compozy/compozy/sdk/go"
)

const (
	extensionName  = "jev-labels"
	version        = "0.2.0"
	workerDeadline = 60 * time.Second
)

func main() {
	args := os.Args
	if len(args) > 1 && !slices.Contains(args, "__describe") {
		os.Exit(runCLI(args[1:]))
	}
	input := io.Reader(os.Stdin)
	if !slices.Contains(args, "__describe") {
		// The daemon starts the extension and the hook with the same command. The extension
		// receives JSON-RPC lines. The hook receives one turn.end payload without "jsonrpc".
		reader := bufio.NewReader(os.Stdin)
		first, err := reader.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			os.Exit(0)
		}
		replay := io.MultiReader(bytes.NewReader(first), reader)
		if !isJSONRPC(first) {
			os.Exit(runHook(replay))
		}
		input = replay
	}
	if err := runExtension(input); err != nil {
		fmt.Fprintf(os.Stderr, "run extension: %v\n", err)
		os.Exit(1)
	}
}

// hookPayload holds the turn.end fields this extension reads.
type hookPayload struct {
	Event           string `json:"event"`
	ProfileID       string `json:"profile_id"`
	SessionName     string `json:"session_name"`
	SessionID       string `json:"session_id"`
	ParentSessionID string `json:"parent_session_id"`
	SessionType     string `json:"session_type"`
	TurnID          string `json:"turn_id"`
	Workspace       string `json:"workspace"`
}

// runHook returns at once so the turn never waits on Jev. turn.end runs sync for
// extension hooks, so the hook starts a detached worker and exits 0.
func runHook(stdin io.Reader) int {
	raw, err := io.ReadAll(io.LimitReader(stdin, 1<<20))
	if err != nil {
		return 0
	}
	var p hookPayload
	if err := json.Unmarshal(raw, &p); err != nil || p.SessionID == "" {
		return 0
	}
	// Forks have a parent but own their labels. Run checks the label root.
	if p.SessionType != "user" {
		return 0
	}
	compact, err := json.Marshal(p)
	if err != nil {
		return 0
	}
	if err := startWorker(compact); err != nil {
		logDecision(map[string]any{"source": "hook", "session_id": p.SessionID, "turn_id": p.TurnID,
			"status": "error", "error": "start worker: " + err.Error()})
	}
	return 0
}

// startWorker runs `jev-labels worker <payload>` in a new session without the hook's stdio.
func startWorker(payload []byte) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	devnull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer devnull.Close()
	cmd := exec.Command(self, "worker", string(payload))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devnull, devnull, devnull
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// runWorker handles one hook payload. turn.start clears the Needs me labels, because Pedro
// answered. turn.end classifies the session. Errors go to the decision log.
func runWorker(raw string) int {
	var p hookPayload
	if err := json.Unmarshal([]byte(raw), &p); err != nil || p.SessionID == "" {
		return 0
	}
	cfg, err := loadConfig()
	row := map[string]any{"source": "hook", "event": p.Event, "session_id": p.SessionID, "turn_id": p.TurnID, "workspace": p.Workspace}
	if err != nil {
		row["status"], row["error"] = "error", err.Error()
		logDecision(row)
		return 0
	}
	if cfg.Mode == "off" {
		return 0
	}
	row["mode"] = cfg.Mode
	ctx, cancel := context.WithTimeout(context.Background(), workerDeadline)
	defer cancel()
	cls, err := newClassifier(cfg)
	if err != nil {
		row["status"], row["error"] = "error", err.Error()
		logDecision(row)
		return 0
	}
	if cls.cz.profile == "" {
		cls.cz.profile = cls.cz.ProfileName(ctx, p.ProfileID)
	}
	cls.hint = SessionMeta{Name: p.SessionName, Workspace: workspaceName(p.Workspace)}
	var res Classification
	if p.Event == "turn.start" {
		res, err = cls.ClearNeeds(ctx, p.SessionID, cfg.Mode == "active")
	} else {
		res, err = cls.Run(ctx, p.SessionID, cfg.Mode == "active")
	}
	logResult(row, cls.bank, res, err)
	return 0
}

func logResult(row map[string]any, bank Bank, res Classification, err error) {
	row["bank"] = bank.Version()
	row["status"] = "ok"
	if err != nil {
		row["status"], row["error"] = "error", errString(err)
	}
	row["result"] = res
	logDecision(row)
}

func runCLI(args []string) int {
	usage := "usage: jev-labels state <session-id> | classify <session-id> [--apply] | backfill [--apply]"
	cmd := args[0]
	rest := args[1:]
	apply := slices.Contains(rest, "--apply")
	rest = slices.DeleteFunc(slices.Clone(rest), func(s string) bool { return strings.HasPrefix(s, "--") })
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	ctx := context.Background()
	switch {
	case cmd == "hook":
		return runHook(os.Stdin)
	case cmd == "worker" && len(args) == 2:
		return runWorker(args[1])
	case cmd == "state" && len(rest) == 1:
		cz, err := newCompozy()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		view, err := LoadSessionView(ctx, cz, rest[0], SessionMeta{})
		if err != nil && err != errNoFinalReply {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		_ = enc.Encode(map[string]any{"session_id": rest[0], "type_state": view.Type(), "on_me_state": view.OnMe(),
			"no_final_reply": err == errNoFinalReply})
		return 0
	case cmd == "classify" && len(rest) == 1:
		cls, err := newClassifier(cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		res, err := cls.Run(ctx, rest[0], apply)
		logResult(map[string]any{"source": "cli", "session_id": rest[0], "apply": apply}, cls.bank, res, err)
		_ = enc.Encode(res)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	case cmd == "backfill":
		cls, err := newClassifier(cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		sum, err := cls.Backfill(ctx, apply)
		_ = enc.Encode(sum)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	default:
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
}

// BackfillSummary reports one pass over every live root session.
type BackfillSummary struct {
	Sessions int              `json:"sessions"`
	Changed  int              `json:"changed"`
	Errors   int              `json:"errors"`
	Results  []Classification `json:"results"`
}

// Backfill classifies every live root session once.
func (c *Classifier) Backfill(ctx context.Context, apply bool) (BackfillSummary, error) {
	roots, err := c.cz.LiveRoots(ctx)
	if err != nil {
		return BackfillSummary{}, err
	}
	sum := BackfillSummary{Sessions: len(roots)}
	for _, root := range roots {
		sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		res, err := c.Run(sctx, root.ID, apply)
		cancel()
		logResult(map[string]any{"source": "backfill", "session_id": root.ID, "apply": apply}, c.bank, res, err)
		if err != nil {
			res.Errors = append(res.Errors, errString(err))
		}
		if len(res.Errors) > 0 {
			sum.Errors++
		}
		if len(res.Changes) > 0 {
			sum.Changed++
		}
		sum.Results = append(sum.Results, res)
	}
	return sum, nil
}

type classifyInput struct {
	ID    string `json:"id"`
	Apply bool   `json:"apply"`
}

type backfillInput struct {
	Apply bool `json:"apply"`
}

func runExtension(input io.Reader) error {
	ext := compozysdk.NewExtension(compozysdk.ExtensionDefinition{
		Name:        extensionName,
		Version:     version,
		Description: "Jev sets the Type, Business, Money, Needs me and Flags labels of a session after each agent turn.",
		Subprocess: compozysdk.DescribeSubprocess{
			Command: "./bin",
			Env:     map[string]string{compozyBinEnv: "{{compozy_executable}}"},
		},
		SupportedHookEvents: []compozysdk.DescribeHookEvent{{Event: "turn.start"}, {Event: "turn.end"}},
	}, compozysdk.WithStdio(input, os.Stdout))
	if err := compozysdk.Tool[classifyInput](ext, "classify", compozysdk.ToolOptions{
		Description: "Ask Jev for the labels of one root session. With apply true, write the label changes.",
		Risk:        compozysdk.RiskMutating,
		InputSchema: map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"id"},
			"properties": map[string]any{
				"id":    map[string]any{"type": "string", "description": "Root session ID."},
				"apply": map[string]any{"type": "boolean", "description": "Write the label changes. Default false."},
			},
		},
		Command: &compozysdk.ExtensionCommandSpec{Verb: "classify", Summary: "Classify one session",
			Example: "compozy extension exec jev-labels --cmd classify --id sess-123 --apply",
			Flags:   map[string]string{"id": "id", "apply": "apply"}},
	}, handleClassify); err != nil {
		return err
	}
	if err := compozysdk.Tool[backfillInput](ext, "backfill", compozysdk.ToolOptions{
		Description: "Ask Jev for the labels of every non-archived root session. With apply true, write the label changes.",
		Risk:        compozysdk.RiskMutating,
		InputSchema: map[string]any{
			"type": "object", "additionalProperties": false,
			"properties": map[string]any{
				"apply": map[string]any{"type": "boolean", "description": "Write the label changes. Default false."},
			},
		},
		Command: &compozysdk.ExtensionCommandSpec{Verb: "backfill", Summary: "Classify every live session",
			Flags: map[string]string{"apply": "apply"}},
	}, handleBackfill); err != nil {
		return err
	}
	return ext.Run(context.Background())
}

func handleClassify(ctx context.Context, req compozysdk.ToolRequest[classifyInput]) (compozysdk.ToolResult, error) {
	cfg, err := loadConfig()
	if err != nil {
		return compozysdk.ToolResult{}, err
	}
	cls, err := newClassifier(cfg)
	if err != nil {
		return compozysdk.ToolResult{}, err
	}
	res, err := cls.Run(ctx, req.Input.ID, req.Input.Apply)
	logResult(map[string]any{"source": "tool", "session_id": req.Input.ID, "apply": req.Input.Apply}, cls.bank, res, err)
	if err != nil {
		return compozysdk.ToolResult{}, err
	}
	return compozysdk.StructuredResult(res)
}

func handleBackfill(ctx context.Context, req compozysdk.ToolRequest[backfillInput]) (compozysdk.ToolResult, error) {
	cfg, err := loadConfig()
	if err != nil {
		return compozysdk.ToolResult{}, err
	}
	cls, err := newClassifier(cfg)
	if err != nil {
		return compozysdk.ToolResult{}, err
	}
	sum, err := cls.Backfill(ctx, req.Input.Apply)
	if err != nil {
		return compozysdk.ToolResult{}, err
	}
	return compozysdk.StructuredResult(sum)
}

// isJSONRPC reports whether a stdin line is a JSON-RPC message from the daemon.
func isJSONRPC(line []byte) bool {
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(line), &msg); err != nil {
		return false
	}
	_, ok := msg["jsonrpc"]
	return ok
}
