package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
	"github.com/ANetResearch/ANet-Inbox/internal/routing"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// policyKeys are the session switches of contract 1.2 that `policy`
// sets.
var policyKeys = []string{"sessions", "prompts", "transcripts", "transcripts_tool_output", "resume"}

const policyUsage = "usage: anet-inbox policy [show] | policy set KEY VALUE [--class card|phone|desktop | --device NAME]\n" +
	"  KEY: sessions, prompts, transcripts (off or compact), transcripts_tool_output, resume\n" +
	"  VALUE: true or false (transcripts: off or compact); null restores the default"

// policyCmd shows or sets the session switches of the routing policy: for
// the Inbox, a class of devices, or one device.
func policyCmd(lay paths.Layout, args []string) error {
	cl := client(lay)
	if len(args) == 0 || args[0] == "show" {
		var p routing.Policy
		if err := cl.Do(ctx(), "GET", "/v1/routing", nil, &p); err != nil {
			return err
		}
		var ds struct {
			Devices []store.Device `json:"devices"`
		}
		cl.Do(ctx(), "GET", "/v1/devices", nil, &ds)
		fmt.Printf("Inbox: sessions=%v prompts=%v transcripts=%s transcripts_tool_output=%v resume=%v\n",
			p.Sessions, p.Prompts, orOff(string(p.Transcripts)), p.TranscriptsToolOutput, p.Resume)
		for _, d := range ds.Devices {
			if d.Kind == contract.DeviceRegistrar {
				continue
			}
			a := p.Access(routing.Device{AID: d.AID, Kind: d.Kind})
			fmt.Printf("%s (%s): sessions=%v prompts=%v transcripts=%s transcripts_tool_output=%v resume=%v\n",
				d.Name, d.Kind, a.Sessions, a.Prompts, orOff(a.Transcripts), a.ToolOutput, a.Resume)
		}
		return nil
	}
	if args[0] != "set" || len(args) < 3 {
		return errors.New(policyUsage)
	}
	fs := flag.NewFlagSet("policy set", flag.ContinueOnError)
	class := fs.String("class", "", "a class of devices: card, phone or desktop")
	name := fs.String("device", "", "one device, by its name or AID")
	if err := fs.Parse(args[3:]); err != nil || fs.NArg() > 0 {
		return errors.New(policyUsage)
	}
	aid := ""
	if *name != "" {
		var ds struct {
			Devices []store.Device `json:"devices"`
		}
		if err := cl.Do(ctx(), "GET", "/v1/devices", nil, &ds); err != nil {
			return err
		}
		for _, d := range ds.Devices {
			if d.AID == *name || strings.EqualFold(d.Name, *name) {
				if aid != "" {
					return fmt.Errorf("several devices are named %q; name it by its AID", *name)
				}
				aid = d.AID
			}
		}
		if aid == "" {
			return fmt.Errorf("no device %q", *name)
		}
	}
	patch, err := policyPatch(args[1], args[2], *class, aid)
	if err != nil {
		return err
	}
	var out json.RawMessage
	if err := cl.Do(ctx(), "POST", "/v1/routing", json.RawMessage(patch), &out); err != nil {
		return err
	}
	fmt.Printf("Set %s.\n", strings.TrimSuffix(string(patch), "\n"))
	return nil
}

func orOff(s string) string {
	if s == "" {
		return routing.TranscriptsOff
	}
	return s
}

// policyPatch makes the JSON merge patch of one session switch: for the
// Inbox, a class (card, phone, desktop) or a device (by AID).
// "transcripts.tool_output" is accepted for transcripts_tool_output.
func policyPatch(key, value, class, aid string) ([]byte, error) {
	if key == "transcripts.tool_output" {
		key = "transcripts_tool_output"
	}
	if !slices.Contains(policyKeys, key) {
		return nil, fmt.Errorf("unknown switch %q; the switches are %s", key, strings.Join(policyKeys, ", "))
	}
	if class != "" && aid != "" {
		return nil, errors.New("--class and --device exclude each other")
	}
	if class != "" && !slices.Contains([]string{contract.DeviceCard, contract.DevicePhone, contract.DeviceDesktop}, class) {
		return nil, fmt.Errorf("unknown class %q: card, phone or desktop", class)
	}
	var val any
	switch v := strings.ToLower(value); {
	case v == "null":
		val = nil
	case key == "transcripts" && (v == routing.TranscriptsOff || v == routing.TranscriptsCompact):
		val = v
	case key == "transcripts" && (v == "true" || v == "false"):
		val = map[bool]string{true: routing.TranscriptsCompact, false: routing.TranscriptsOff}[v == "true"]
	case key != "transcripts" && (v == "true" || v == "false"):
		val = v == "true"
	case key == "transcripts":
		return nil, fmt.Errorf("transcripts is off or compact, not %q", value)
	default:
		return nil, fmt.Errorf("%s is true or false, not %q", key, value)
	}
	var doc map[string]any
	switch {
	case class != "":
		doc = map[string]any{"classes": map[string]any{class: map[string]any{key: val}}}
	case aid != "":
		doc = map[string]any{"devices": map[string]any{aid: map[string]any{key: val}}}
	default:
		doc = map[string]any{key: val}
	}
	return json.Marshal(doc)
}
