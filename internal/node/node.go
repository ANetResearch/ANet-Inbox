// Package node talks to the local anet daemon: capability calls to other
// nodes through its loopback A2A interface, and peer and policy management
// through its control interface (pairing and installation only).
package node

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Client reaches one anet node through the files in its data directory.
type Client struct {
	DataDir string
	http    *http.Client
}

func New(dataDir string) *Client {
	return &Client{DataDir: dataDir, http: &http.Client{Timeout: 60 * time.Second}}
}

func (c *Client) read(rel string) (string, error) {
	b, err := os.ReadFile(filepath.Join(c.DataDir, rel))
	return strings.TrimSpace(string(b)), err
}

// ------------------------------------------------------------- control

func (c *Client) controlEndpoint() (string, string, error) {
	var cfg struct {
		ControlAddr string `json:"control_addr"`
	}
	b, err := os.ReadFile(filepath.Join(c.DataDir, "config.json"))
	if err != nil {
		return "", "", err
	}
	if err := json.Unmarshal(b, &cfg); err != nil || cfg.ControlAddr == "" {
		return "", "", fmt.Errorf("config.json has no control_addr")
	}
	tok, err := c.read("control_token.txt")
	if err != nil {
		return "", "", err
	}
	return cfg.ControlAddr, tok, nil
}

// Control posts to the control interface. The control token is read for
// each call and never kept.
func (c *Client) Control(path string, body any) (map[string]any, error) {
	addr, tok, err := c.controlEndpoint()
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var out map[string]any
	json.Unmarshal(raw, &out)
	if resp.StatusCode != http.StatusOK {
		msg, _ := out["error"].(string)
		if msg == "" {
			msg = strings.TrimSpace(string(raw))
		}
		return out, fmt.Errorf("node %s: %d %s", path, resp.StatusCode, msg)
	}
	return out, nil
}

// Status is what the node reports about itself.
type Status struct {
	AID     string `json:"aid"`
	Version string `json:"version"`
	Name    string `json:"name"`
	HubURL  string `json:"hub_url"`
}

func (c *Client) Status() (Status, error) {
	var s Status
	out, err := c.Control("/status", map[string]any{})
	if err != nil {
		return s, err
	}
	b, _ := json.Marshal(out)
	json.Unmarshal(b, &s)
	if s.AID == "" {
		return s, errors.New("the node reported no identity")
	}
	return s, nil
}

func (c *Client) AllowPeer(aid string) error {
	_, err := c.Control("/peers/allow", map[string]any{"aid": aid})
	return err
}

func (c *Client) RemovePeer(aid string) error {
	_, err := c.Control("/peers/remove", map[string]any{"aid": aid})
	return err
}

// Allowed reports whether an AID is on the node's allow or trust list.
func (c *Client) Allowed(aid string) (bool, error) {
	out, err := c.Control("/peers/list", map[string]any{})
	if err != nil {
		return false, err
	}
	b, _ := json.Marshal(out)
	return bytes.Contains(b, []byte(`"`+aid+`"`)), nil
}

// PublicCapabilities returns the node's public capability list as it runs.
func (c *Client) PublicCapabilities() ([]map[string]any, error) {
	out, err := c.Control("/inbound/policy", map[string]any{})
	if err != nil {
		return nil, err
	}
	var list []map[string]any
	if raw, ok := out["public_capabilities"].([]any); ok {
		for _, v := range raw {
			if m, ok := v.(map[string]any); ok {
				list = append(list, m)
			}
		}
	}
	return list, nil
}

// SetPublicCapabilities replaces the node's public capability list at run
// time (POST /inbound/policy). Callers merge: the list replaces all entries.
func (c *Client) SetPublicCapabilities(list []map[string]any) error {
	if list == nil {
		list = []map[string]any{}
	}
	_, err := c.Control("/inbound/policy", map[string]any{"public_capabilities": list})
	return err
}

// ------------------------------------------------------------- A2A

func (c *Client) a2a() (string, string, error) {
	addr, err := c.read("modules/a2a/a2a_addr.txt")
	if err != nil {
		return "", "", fmt.Errorf("the node's A2A interface is not available: %w", err)
	}
	tok, err := c.read("modules/a2a/a2a_token.txt")
	if err != nil {
		return "", "", err
	}
	return addr, tok, nil
}

func (c *Client) rpc(ctx context.Context, aid string, body any) (json.RawMessage, error) {
	addr, tok, err := c.a2a()
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/a2a/v1/agents/"+aid+"/jsonrpc", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("a2a %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var env struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("a2a: unreadable answer: %w", err)
	}
	if env.Error != nil {
		return nil, &RPCError{Code: env.Error.Code, Message: env.Error.Message}
	}
	return env.Result, nil
}

// RPCError is a JSON-RPC error from the A2A interface.
type RPCError struct {
	Code    int
	Message string
}

func (e *RPCError) Error() string { return fmt.Sprintf("a2a error %d: %s", e.Code, e.Message) }

// Permanent reports whether retrying cannot help (invalid request or
// parameters, unknown agent).
func (e *RPCError) Permanent() bool { return e.Code == -32600 || e.Code == -32602 || e.Code == -32001 }

// File is an attachment of a capability call.
type File struct {
	Name string
	Mime string
	Data []byte
}

// Task is the state of a task as the A2A interface reports it.
type Task struct {
	ID       string
	State    string          // submitted, working, completed, failed, rejected, canceled, input-required, ...
	Observed json.RawMessage // the provider's JSON answer, for a completed capability call
	Reason   string
}

// Terminal reports whether the task has ended.
func (t Task) Terminal() bool {
	switch t.State {
	case "completed", "failed", "rejected", "canceled", "cancelled":
		return true
	}
	return false
}

// Invoke sends a capability call to the node aid and returns at once with
// the task (the call is delivered and answered later; see Get).
func (c *Client) Invoke(ctx context.Context, aid, capability string, args any, files []File, messageID string) (Task, error) {
	parts := []any{map[string]any{"data": map[string]any{"skill": capability, "args": args}}}
	for _, f := range files {
		parts = append(parts, map[string]any{"raw": base64.StdEncoding.EncodeToString(f.Data), "filename": f.Name, "mediaType": f.Mime})
	}
	body := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "SendMessage", "params": map[string]any{
		"message":       map[string]any{"role": "ROLE_USER", "messageId": messageID, "parts": parts},
		"configuration": map[string]any{"historyLength": 0, "returnImmediately": true},
	}}
	res, err := c.rpc(ctx, aid, body)
	if err != nil {
		return Task{}, err
	}
	return parseResult(res)
}

// Get reads a task back.
func (c *Client) Get(ctx context.Context, aid, taskID string) (Task, error) {
	body := map[string]any{"jsonrpc": "2.0", "id": 2, "method": "GetTask", "params": map[string]any{"id": taskID, "historyLength": 0}}
	res, err := c.rpc(ctx, aid, body)
	if err != nil {
		return Task{}, err
	}
	return parseResult(res)
}

func parseResult(res json.RawMessage) (Task, error) {
	var wrap struct {
		Task    json.RawMessage `json:"task"`
		Message json.RawMessage `json:"message"`
	}
	json.Unmarshal(res, &wrap)
	raw := wrap.Task
	if len(raw) == 0 {
		raw = res // GetTask answers with the task itself
	}
	var t struct {
		ID     string `json:"id"`
		Status struct {
			State   string `json:"state"`
			Message struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"message"`
		} `json:"status"`
		Artifacts []struct {
			Parts []struct {
				Data map[string]any `json:"data"`
				Text string         `json:"text"`
			} `json:"parts"`
		} `json:"artifacts"`
		Metadata map[string]any `json:"metadata"`
	}
	if err := json.Unmarshal(raw, &t); err != nil || t.ID == "" {
		return Task{}, fmt.Errorf("a2a: answer without a task")
	}
	out := Task{ID: t.ID, State: shortState(t.Status.State)}
	for _, a := range t.Artifacts {
		for _, p := range a.Parts {
			if p.Data == nil {
				continue
			}
			// The requester's view of a capability call carries the
			// provider's JSON answer as the data part itself; a deliverable
			// seen elsewhere carries it as evidence.observed_state (text).
			if ev, ok := p.Data["evidence"].(map[string]any); ok {
				if s, ok := ev["observed_state"].(string); ok && json.Valid([]byte(s)) {
					out.Observed = json.RawMessage(s)
				}
			} else if out.Observed == nil {
				if b, err := json.Marshal(p.Data); err == nil {
					out.Observed = b
				}
			}
			if st, ok := p.Data["status"].(string); ok && st != "" && st != "OK" && out.Reason == "" {
				out.Reason = st
			}
		}
	}
	if r, ok := t.Metadata["anet.reason"].(string); ok && r != "" {
		out.Reason = r
	}
	if out.Reason == "" && out.Terminal() && out.State != "completed" {
		for _, p := range t.Status.Message.Parts {
			if p.Text != "" {
				out.Reason = p.Text
				break
			}
		}
	}
	return out, nil
}

func shortState(s string) string {
	s = strings.ToLower(strings.TrimPrefix(s, "TASK_STATE_"))
	return strings.ReplaceAll(s, "_", "-")
}
