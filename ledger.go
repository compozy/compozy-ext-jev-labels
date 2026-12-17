package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// LedgerRecord remembers the Type this extension left on a session, to detect human edits.
type LedgerRecord struct {
	Seen  bool   `json:"seen"`
	Type  string `json:"type"`
	Human bool   `json:"human,omitempty"`
	// Pending is a new Type option that waits for more runs before the switch.
	Pending     string `json:"pending,omitempty"`
	PendingRuns int    `json:"pending_runs,omitempty"`
	UpdatedAt   string `json:"updated_at"`
}

func ledgerPath() string { return filepath.Join(stateDir(), "ledger.json") }

// lockState takes an exclusive lock so parallel hook runs do not race on labels or the ledger.
func lockState() (func(), error) {
	if err := os.MkdirAll(stateDir(), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(stateDir(), "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, fmt.Errorf("state lock: %w", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

func readLedger() map[string]LedgerRecord {
	out := map[string]LedgerRecord{}
	raw, err := os.ReadFile(ledgerPath())
	if err != nil {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

func writeLedger(l map[string]LedgerRecord) error {
	raw, err := json.MarshalIndent(l, "", " ")
	if err != nil {
		return err
	}
	tmp := ledgerPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, ledgerPath())
}

// logDecision appends one JSON line to decisions.jsonl.
func logDecision(row map[string]any) {
	if err := os.MkdirAll(stateDir(), 0o700); err != nil {
		return
	}
	row["ts"] = time.Now().Format(time.RFC3339)
	raw, err := json.Marshal(row)
	if err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(stateDir(), "decisions.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(raw, '\n'))
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	var perm permanentError
	if errors.As(err, &perm) {
		return perm.msg
	}
	return err.Error()
}
