package node

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Offer is a capability the Inbox serves through the node's service module.
type Offer struct {
	ID          string
	Route       string // path on the Inbox's service socket
	Description string
	Public      map[string]any // the inbound.public_capabilities entry, nil when not offered by default
}

// The node's config.json has one writer per machine for modules.service and
// inbound.public_capabilities. When the Inbox is that writer it follows the
// same discipline as ANet Local: it edits only its own entries (recognised
// by its socket path), checks that every other section comes out exactly as
// it went in, keeps the first original and the version it replaced, and
// restores the previous version if the node does not start.

func (c *Client) configPath() string { return filepath.Join(c.DataDir, "config.json") }

func readJSON(path string) (map[string]any, []byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // keep numbers exactly as written
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, nil, err
	}
	return m, raw, nil
}

func canonical(v any) string {
	b, _ := json.Marshal(v) // map keys are sorted
	return string(b)
}

// ForeignWriter reports another program that owns the service declarations
// of the node in dataDir (ANet Local), or "". ANet Local writes only the
// node in the default data directory (~/.anet); an Inbox on a node elsewhere
// declares its capabilities itself.
func ForeignWriter(dataDir string) string {
	home, _ := os.UserHomeDir()
	if !sameDir(dataDir, filepath.Join(home, ".anet")) {
		return ""
	}
	for _, p := range []string{
		filepath.Join(home, "Library", "Application Support", "ANetLocal"),
		filepath.Join(home, ".anet-local", "run", "anet-local.sock"),
	} {
		if _, err := os.Stat(p); err == nil {
			return "ANet Local"
		}
	}
	return ""
}

// Declare writes the Inbox's capabilities into modules.service of
// config.json. It returns whether the file changed (the node must then be
// restarted).
func (c *Client) Declare(offers []Offer, socket, tokenFile string) (bool, error) {
	if strings.ContainsAny(socket, " \t") {
		return false, errors.New("the service socket path must not contain spaces")
	}
	cfg, _, err := readJSON(c.configPath())
	if err != nil {
		return false, fmt.Errorf("read the node configuration: %w", err)
	}
	prefix := "unix://" + socket + ":"
	modules, _ := cfg["modules"].(map[string]any)
	if modules == nil {
		modules = map[string]any{}
	}
	service, _ := modules["service"].(map[string]any)
	if service == nil {
		service = map[string]any{}
	}
	var caps []any
	others := map[string]bool{}
	if list, ok := service["capabilities"].([]any); ok {
		for _, e := range list {
			m, _ := e.(map[string]any)
			url, _ := m["url"].(string)
			if strings.HasPrefix(url, prefix) {
				continue // ours: rewritten below
			}
			if id, _ := m["id"].(string); id != "" {
				others[id] = true
			}
			caps = append(caps, e)
		}
	}
	for _, e := range Entries(offers, socket, tokenFile) {
		if others[e["id"].(string)] {
			return false, fmt.Errorf("another service on this node already provides %s", e["id"])
		}
		caps = append(caps, e)
	}
	before := canonical(cfg)
	service["capabilities"] = caps
	modules["service"] = service
	cfg["modules"] = modules
	if canonical(cfg) == before {
		return false, nil
	}
	return true, c.writeConfig(cfg, map[string]bool{"modules": true})
}

// Entries are the modules.service.capabilities entries of the offers.
func Entries(offers []Offer, socket, tokenFile string) []map[string]any {
	var out []map[string]any
	for _, o := range offers {
		out = append(out, map[string]any{
			"id": o.ID, "url": "unix://" + socket + ":" + o.Route, "description": o.Description,
			"token_file": tokenFile, "timeout_ms": json.Number("30000"),
		})
	}
	return out
}

// Undeclare removes the Inbox's capabilities from modules.service.
func (c *Client) Undeclare(socket string) (bool, error) {
	cfg, _, err := readJSON(c.configPath())
	if err != nil {
		return false, err
	}
	prefix := "unix://" + socket + ":"
	modules, _ := cfg["modules"].(map[string]any)
	service, _ := modules["service"].(map[string]any)
	list, _ := service["capabilities"].([]any)
	var keep []any
	for _, e := range list {
		m, _ := e.(map[string]any)
		if url, _ := m["url"].(string); !strings.HasPrefix(url, prefix) {
			keep = append(keep, e)
		}
	}
	if len(keep) == len(list) {
		return false, nil
	}
	if keep == nil {
		keep = []any{}
	}
	service["capabilities"] = keep
	return true, c.writeConfig(cfg, map[string]bool{"modules": true})
}

func (c *Client) writeConfig(cfg map[string]any, editable map[string]bool) error {
	path := c.configPath()
	original, raw, err := readJSON(path)
	if err != nil {
		return err
	}
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	// Every section the Inbox does not edit must come out exactly as it went in.
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	var reparsed map[string]any
	if err := dec.Decode(&reparsed); err != nil {
		return fmt.Errorf("refused to write config.json: %w", err)
	}
	keys := map[string]bool{}
	for k := range original {
		keys[k] = true
	}
	for k := range reparsed {
		keys[k] = true
	}
	for k := range keys {
		if editable[k] {
			continue
		}
		if canonical(original[k]) != canonical(reparsed[k]) {
			return fmt.Errorf("refused to write config.json: section %s would change", k)
		}
	}
	backup := path + ".anetinbox-backup"
	if _, err := os.Stat(backup); errors.Is(err, os.ErrNotExist) {
		if err := os.WriteFile(backup, raw, 0o600); err != nil {
			return err
		}
	}
	if err := os.WriteFile(path+".anetinbox-prev", raw, 0o600); err != nil {
		return err
	}
	tmp := path + ".anetinbox-tmp"
	if err := os.WriteFile(tmp, append(out, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Publish merges the Inbox's public capability entries into the node's
// running list (and so into config.json, which the node rewrites).
func (c *Client) Publish(entries []map[string]any, remove []string) error {
	current, err := c.PublicCapabilities()
	if err != nil {
		return err
	}
	drop := map[string]bool{}
	for _, id := range remove {
		drop[id] = true
	}
	for _, e := range entries {
		drop[e["id"].(string)] = true
	}
	var list []map[string]any
	for _, e := range current {
		if id, _ := e["id"].(string); !drop[id] {
			list = append(list, e)
		}
	}
	list = append(list, entries...)
	sort.Slice(list, func(i, j int) bool { return fmt.Sprint(list[i]["id"]) < fmt.Sprint(list[j]["id"]) })
	if canonical(list) == canonical(current) {
		return nil
	}
	return c.SetPublicCapabilities(list)
}

// Restart stops and starts the node with the anet binary given, then waits
// for its control interface. When the node does not come back, the previous
// config.json is restored and the node started again.
func (c *Client) Restart(anet string) error {
	env := append(os.Environ(), "ANET_DATA_DIR="+c.DataDir)
	run := func(args ...string) (string, error) {
		cmd := exec.Command(anet, args...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	run("stop")
	if out, err := run("up"); err == nil && c.waitControl(20*time.Second) {
		return nil
	} else {
		prev := c.configPath() + ".anetinbox-prev"
		if raw, rerr := os.ReadFile(prev); rerr == nil {
			os.WriteFile(c.configPath(), raw, 0o600)
			run("stop")
			run("up")
		}
		return fmt.Errorf("the node did not start with the new configuration; the previous one was restored: %s", firstLine(out))
	}
}

func (c *Client) waitControl(d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if _, err := c.Status(); err == nil {
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// sameDir reports whether two paths name the same directory (after cleaning
// and resolving symbolic links where they exist).
func sameDir(a, b string) bool {
	norm := func(p string) string {
		p = filepath.Clean(p)
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	return norm(a) == norm(b)
}
