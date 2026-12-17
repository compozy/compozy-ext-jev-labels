package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// The extension reads sessions and writes labels through the public compozy CLI.
// The Host API has no label methods.

const compozyBinEnv = "JEV_LABELS_COMPOZY"

func compozyBin() (string, error) {
	candidates := []string{os.Getenv(compozyBinEnv)}
	if p, err := exec.LookPath("compozy"); err == nil {
		candidates = append(candidates, p)
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates,
			filepath.Join(home, ".compozy", "bin", "compozy"),
			filepath.Join(home, ".local", "bin", "compozy"))
	}
	candidates = append(candidates, "/opt/homebrew/bin/compozy", "/usr/local/bin/compozy")
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if info, err := os.Stat(c); err == nil && info.Mode().IsRegular() {
			return c, nil
		}
	}
	return "", errors.New("compozy binary not found")
}

// Compozy runs compozy CLI commands with JSON output.
type Compozy struct {
	bin string
	// profile is passed as --profile when JEV_LABELS_PROFILE is set.
	profile string
}

func newCompozy() (*Compozy, error) {
	bin, err := compozyBin()
	if err != nil {
		return nil, err
	}
	return &Compozy{bin: bin, profile: strings.TrimSpace(os.Getenv("JEV_LABELS_PROFILE"))}, nil
}

func (c *Compozy) run(ctx context.Context, out any, args ...string) error {
	args = append(c.withProfile(args), "-o", "json")
	cmd := exec.CommandContext(ctx, c.bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stdout.String())
		if msg == "" {
			msg = lastLine(stderr.String())
		}
		return fmt.Errorf("compozy %s: %w: %s", strings.Join(args[:min(3, len(args))], " "), err, truncate(msg, 300))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(stdout.Bytes(), out); err != nil {
		return fmt.Errorf("compozy %s: decode: %w", strings.Join(args[:min(3, len(args))], " "), err)
	}
	return nil
}

// ProfileName returns the profile name for a profile ID. The --profile flag takes a name,
// but hook payloads carry the ID. It lists one session per profile, because a session row
// holds both values, and it keeps the map in profiles.json in the state directory.
// It returns "" when no profile matches. The CLI then uses the current profile.
func (c *Compozy) ProfileName(ctx context.Context, id string) string {
	if id == "" {
		return ""
	}
	cachePath := filepath.Join(stateDir(), "profiles.json")
	cache := map[string]string{}
	if raw, err := os.ReadFile(cachePath); err == nil {
		_ = json.Unmarshal(raw, &cache)
	}
	if name, ok := cache[id]; ok {
		return name
	}
	var profiles []struct {
		Name string `json:"name"`
	}
	saved := c.profile
	c.profile = ""
	defer func() { c.profile = saved }()
	if err := c.run(ctx, &profiles, "profile", "list"); err != nil {
		return ""
	}
	for _, p := range profiles {
		var page struct {
			Sessions []struct {
				ProfileID string `json:"profile_id"`
			} `json:"sessions"`
		}
		c.profile = p.Name
		if err := c.run(ctx, &page, "session", "list", "--all", "--all-workspaces", "--limit", "1"); err != nil || len(page.Sessions) == 0 {
			continue
		}
		cache[page.Sessions[0].ProfileID] = p.Name
	}
	if raw, err := json.Marshal(cache); err == nil {
		_ = os.MkdirAll(stateDir(), 0o700)
		_ = os.WriteFile(cachePath, raw, 0o600)
	}
	return cache[id]
}

func (c *Compozy) withProfile(args []string) []string {
	if c.profile == "" {
		return args
	}
	return append(args, "--profile", c.profile)
}

func (c *Compozy) runLines(ctx context.Context, args ...string) ([][]byte, error) {
	args = append(c.withProfile(args), "-o", "jsonl")
	cmd := exec.CommandContext(ctx, c.bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("compozy %s: %w: %s", strings.Join(args[:min(3, len(args))], " "), err,
			truncate(lastLine(stderr.String()+stdout.String()), 300))
	}
	var lines [][]byte
	for _, line := range bytes.Split(stdout.Bytes(), []byte("\n")) {
		if len(bytes.TrimSpace(line)) > 0 {
			lines = append(lines, line)
		}
	}
	return lines, nil
}

// Event is one stored session event.
type Event struct {
	Sequence int64           `json:"sequence"`
	TurnID   string          `json:"turn_id"`
	Type     string          `json:"type"`
	Content  json.RawMessage `json:"content"`
}

type eventContent struct {
	Text    string `json:"text"`
	Content any    `json:"content"`
	Delta   any    `json:"delta"`
	Origin  *struct {
		Kind string `json:"kind"`
	} `json:"origin"`
}

// Text returns the visible text of a message event.
func (e Event) Text() string {
	var c eventContent
	if err := json.Unmarshal(e.Content, &c); err != nil {
		return ""
	}
	if c.Text != "" {
		return c.Text
	}
	for _, v := range []any{c.Content, c.Delta} {
		switch t := v.(type) {
		case string:
			return t
		case map[string]any:
			if s, ok := t["text"].(string); ok {
				return s
			}
		}
	}
	return ""
}

// Human reports whether a user_message came from a person, not from another session or an extension.
func (e Event) Human() bool {
	var c eventContent
	if err := json.Unmarshal(e.Content, &c); err != nil {
		return false
	}
	return c.Origin == nil || c.Origin.Kind == "" || c.Origin.Kind == "human"
}

func decodeEvents(lines [][]byte) ([]Event, error) {
	events := make([]Event, 0, len(lines))
	for _, line := range lines {
		var ev Event
		if err := json.Unmarshal(line, &ev); err != nil {
			return nil, fmt.Errorf("decode event: %w", err)
		}
		events = append(events, ev)
	}
	return events, nil
}

// RecentEvents returns the last n message and tool events of a session, oldest first.
func (c *Compozy) RecentEvents(ctx context.Context, sessionID string, n int) ([]Event, error) {
	lines, err := c.runLines(ctx, "session", "events", sessionID, "--archive", "all", "--last", strconv.Itoa(n))
	if err != nil {
		return nil, err
	}
	return decodeEvents(lines)
}

// UserMessages returns every user_message of a session, oldest first.
func (c *Compozy) UserMessages(ctx context.Context, sessionID string) ([]Event, error) {
	lines, err := c.runLines(ctx, "session", "events", sessionID, "--archive", "all", "--type", "user_message")
	if err != nil {
		return nil, err
	}
	return decodeEvents(lines)
}

// Catalog is the label catalog of the active profile.
type Catalog struct {
	Revision string `json:"revision"`
	Groups   []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Mode string `json:"mode"`
	} `json:"groups"`
	Labels []struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		GroupID  string `json:"group_id"`
		Archived bool   `json:"archived"`
	} `json:"labels"`
}

func (cat Catalog) groupID(group string) string {
	for _, g := range cat.Groups {
		if strings.EqualFold(g.Name, group) {
			return g.ID
		}
	}
	return ""
}

// AllGroupLabelIDs lists the IDs of every label of one group, archived labels included.
func (cat Catalog) AllGroupLabelIDs(group string) []string {
	groupID := cat.groupID(group)
	var out []string
	for _, l := range cat.Labels {
		if groupID != "" && l.GroupID == groupID {
			out = append(out, l.ID)
		}
	}
	return out
}

// GroupLabels maps label name to label ID for one group. It skips archived labels.
func (cat Catalog) GroupLabels(group string) map[string]string {
	groupID := cat.groupID(group)
	out := map[string]string{}
	if groupID == "" {
		return out
	}
	for _, l := range cat.Labels {
		if l.GroupID == groupID && !l.Archived {
			out[l.Name] = l.ID
		}
	}
	return out
}

func (c *Compozy) Catalog(ctx context.Context) (Catalog, error) {
	var cat Catalog
	err := c.run(ctx, &cat, "session", "label", "list")
	return cat, err
}

// RootLabels is the label state of one root session.
type RootLabels struct {
	RootID          string   `json:"root_id"`
	Revision        string   `json:"revision"`
	CatalogRevision string   `json:"catalog_revision"`
	LabelIDs        []string `json:"label_ids"`
}

// errNotLabelRoot means the session shares the labels of its root session.
var errNotLabelRoot = errors.New("session is not a label root")

func (c *Compozy) Labels(ctx context.Context, sessionID string) (RootLabels, error) {
	var out RootLabels
	err := c.run(ctx, &out, "session", "labels", "get", sessionID)
	if err != nil && strings.Contains(err.Error(), "session_label_root_required") {
		return out, errNotLabelRoot
	}
	return out, err
}

// UpdateLabels applies one compare-and-set label change.
func (c *Compozy) UpdateLabels(ctx context.Context, sessionID string, cur RootLabels, add, remove []string) error {
	args := []string{"session", "labels", "update", sessionID}
	for _, id := range remove {
		args = append(args, "--remove", id)
	}
	for _, id := range add {
		args = append(args, "--add", id)
	}
	args = append(args, "--if-revision", cur.Revision, "--catalog-revision", cur.CatalogRevision)
	return c.run(ctx, nil, args...)
}

// SessionMeta is the title and the workspace name of a session.
type SessionMeta struct {
	Name      string
	Workspace string
}

// genericNames are folder names that many projects share, such as "platform" or "app".
var genericNames = map[string]bool{"platform": true, "app": true, "apps": true, "web": true, "api": true, "server": true,
	"client": true, "frontend": true, "backend": true, "site": true, "repo": true, "monorepo": true, "main": true, "core": true}

// workspaceName returns the last element of a workspace path. When that element is a
// generic name, as in ~/Dev/worqio/platform, it returns "worqio/platform", because the
// last element alone is the same for many projects.
func workspaceName(path string) string {
	path = filepath.Clean(path)
	if path == "." || path == "/" {
		return ""
	}
	base := filepath.Base(path)
	if parent := filepath.Base(filepath.Dir(path)); genericNames[strings.ToLower(base)] && parent != "/" && parent != "." {
		return parent + "/" + base
	}
	return base
}

// workspaceRoot returns the root directory of a workspace, or "" when the lookup fails.
func (c *Compozy) workspaceRoot(ctx context.Context, workspaceID string) string {
	var info struct {
		Workspace struct {
			RootDir string `json:"root_dir"`
		} `json:"workspace"`
	}
	if err := c.run(ctx, &info, "workspace", "info", workspaceID); err != nil {
		return ""
	}
	return info.Workspace.RootDir
}

// SessionMeta returns the title and workspace of a live session. It returns empty values when
// the session is not found.
func (c *Compozy) SessionMeta(ctx context.Context, sessionID string) (SessionMeta, error) {
	cursor := ""
	for range 20 {
		args := []string{"session", "list", "--all", "--all-workspaces", "--include-later", "--limit", "100"}
		if cursor != "" {
			args = append(args, "--cursor", cursor)
		}
		var page listPage
		if err := c.run(ctx, &page, args...); err != nil {
			return SessionMeta{}, err
		}
		for _, s := range page.Sessions {
			if s.ID == sessionID {
				path := s.WorkspacePath
				if path == "" && s.WorkspaceID != "" {
					// Rows of another profile can have no workspace_path.
					path = c.workspaceRoot(ctx, s.WorkspaceID)
				}
				return SessionMeta{Name: s.Name, Workspace: workspaceName(path)}, nil
			}
		}
		if !page.Page.HasMore || page.Page.NextCursor == "" {
			return SessionMeta{}, nil
		}
		cursor = page.Page.NextCursor
	}
	return SessionMeta{}, nil
}

// Busy reports whether the session runs a prompt now or has queued input.
func (c *Compozy) Busy(ctx context.Context, sessionID string) (bool, error) {
	var st struct {
		ActivePrompt bool `json:"active_prompt"`
		Queue        struct {
			Entries int `json:"entries"`
		} `json:"queue"`
	}
	if err := c.run(ctx, &st, "session", "status", sessionID); err != nil {
		return false, err
	}
	return st.ActivePrompt || st.Queue.Entries > 0, nil
}

// LiveRoot is one non-archived root session.
type LiveRoot struct {
	ID   string
	Name string
}

type listPage struct {
	Sessions []struct {
		ID            string `json:"id"`
		Name          string `json:"name"`
		Type          string `json:"type"`
		ArchivedAt    string `json:"archived_at"`
		LabelRootID   string `json:"label_root_id"`
		WorkspacePath string `json:"workspace_path"`
		WorkspaceID   string `json:"workspace_id"`
	} `json:"sessions"`
	Page struct {
		NextCursor string `json:"next_cursor"`
		HasMore    bool   `json:"has_more"`
	} `json:"page"`
}

// LiveRoots lists every non-archived user root session in the active profile.
func (c *Compozy) LiveRoots(ctx context.Context) ([]LiveRoot, error) {
	var roots []LiveRoot
	cursor := ""
	for range 100 {
		// label_root_id is only present with --include-labels.
		args := []string{"session", "list", "--all", "--all-workspaces", "--include-later", "--include-labels", "--limit", "100"}
		if cursor != "" {
			args = append(args, "--cursor", cursor)
		}
		var page listPage
		if err := c.run(ctx, &page, args...); err != nil {
			return nil, err
		}
		for _, s := range page.Sessions {
			if s.ArchivedAt != "" || s.Type != "user" {
				continue
			}
			if s.LabelRootID != "" && s.LabelRootID != s.ID {
				continue
			}
			roots = append(roots, LiveRoot{ID: s.ID, Name: s.Name})
		}
		if !page.Page.HasMore || page.Page.NextCursor == "" {
			return roots, nil
		}
		cursor = page.Page.NextCursor
	}
	return roots, errors.New("session list: too many pages")
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}
