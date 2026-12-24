// Command anet-inbox runs ANet Inbox: the layer between people's devices
// (ANet Card, ANetHi, desktops) and the agents on a machine that runs the
// anet daemon.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/hooks"
	"github.com/ANetResearch/ANet-Inbox/internal/localapi"
	"github.com/ANetResearch/ANet-Inbox/internal/mcp"
	"github.com/ANetResearch/ANet-Inbox/internal/node"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
	"github.com/ANetResearch/ANet-Inbox/internal/ring"
	"github.com/ANetResearch/ANet-Inbox/internal/scheduler"
	"github.com/ANetResearch/ANet-Inbox/internal/service"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

var version = "0.4.1"

const usage = `anet-inbox: the layer between the owner's devices and the agents on this machine

Usage:
  anet-inbox install [--anet PATH] [--name NAME] [--lang en|zh] [--yes]
                                   declare the Inbox's capabilities on the anet node
  anet-inbox uninstall [--anet PATH] [--yes]
  anet-inbox serve                 run the Inbox (keep it running)
  anet-inbox status                node, devices, pending requests, delivery queue

  anet-inbox notify [--pri 0|1|2] [--title T] [--thread T] TEXT
  anet-inbox send TEXT             a plain message to every device
  anet-inbox ask [--risk 0|1|2] [--category C] [--option O]... [--choice | --question | --multi]
                 [--free N] [--task ID] [--ttl S] [--no-wait] TEXT
                                   exit status: 0 allowed or chosen, 1 denied,
                                   2 expired, 3 no device can answer, 4 error
  anet-inbox inbox [--thread T] [--follow]
  anet-inbox tasks [list] [--state open|ended|all]
  anet-inbox tasks next [--wait S] [--thread T]
  anet-inbox tasks input ID
  anet-inbox tasks progress ID [STEP]
  anet-inbox tasks finish ID [--failed] TEXT
  anet-inbox task start [--thread T] TITLE       declare a task; prints its id
  anet-inbox task step ID [--n N --of M] TEXT    a milestone
  anet-inbox task say ID TEXT                    a message to the owner
  anet-inbox task finish ID [--failed | --cancelled] TEXT
  anet-inbox task cancel ID
  anet-inbox task followup ID                    start the messages held for an
                                                 ended turn as a new task
  anet-inbox messages [--wait S] ID              the owner's messages to a task

  anet-inbox routing               show the routing policy
  anet-inbox routing set KEY=VALUE...
                                   change it, for example quiet.card.on=false,
                                   classes.card.progress=true, card_budget.alerting=10
  anet-inbox routing reset         restore the defaults
  anet-inbox policy                the session switches, for the Inbox and each device
  anet-inbox policy set KEY VALUE [--class card|phone|desktop | --device NAME]
                                   sessions, prompts, transcripts (off|compact),
                                   transcripts_tool_output, resume; null restores the default
  anet-inbox grants [--all]        the owner's grants: scope grants (allow for a task or a
                                   time) and collaborator grants
  anet-inbox grants add AID --label L --thread T [--thread T]... --may view,answer,message,submit
                        [--days N]   let another person's Inbox work with these threads
                                   (low risk at most, 1 to 30 days, 7 by default)
  anet-inbox grants revoke ID

  anet-inbox upstreams             the Inboxes this computer belongs to as a desktop
  anet-inbox upstreams join TEXT   join another Inbox of the owner's with its pairing text
  anet-inbox upstreams add AID [--name N] [--peer]
                                   record an upstream (--peer: another person's Inbox
                                   that gave this computer a collaborator grant)
  anet-inbox upstreams remove AID  leave it and drop its mirror
  anet-inbox upstreams hello AID   declare this Inbox to it as a member (contract 1.2)
  anet-inbox upstreams tasks [AID] [--state open|ended|all] [--refresh]
  anet-inbox upstreams task AID ID [--refresh]
                                   a mirrored task with its conversation

  anet-inbox computers             list the owner's other computers and whether this one accepts work from their agents
  anet-inbox computers accept NAME|AID on|off
                                  accept subtasks from the agents on that computer, or stop (off by default)
  anet-inbox pair [--minutes N]    open a pairing window and show the pairing text
  anet-inbox devices               list the owner's devices
  anet-inbox devices add AID --kind card|phone|desktop [--name N] [--features ask,result]
  anet-inbox devices remove AID

  anet-inbox hooks install claude [--profile decisions,progress,messages] [--settings PATH]
                                  [--dry-run] [--json] [--yes]
  anet-inbox hooks uninstall claude [--settings PATH] [--dry-run] [--json] [--yes]
  anet-inbox hooks status claude [--settings PATH] [--json]
  anet-inbox hook EVENT            (called by Claude Code)
  anet-inbox mcp                   MCP server on stdio
  anet-inbox mcp install claude [--scope user|project] [--file PATH] [--claude PATH]
                                [--dry-run] [--json] [--yes]
  anet-inbox mcp uninstall claude [--scope user|project] [--file PATH] [--claude PATH]
                                  [--dry-run] [--json] [--yes]

Environment: ANET_INBOX_DIR (default ~/.anet-inbox), ANET_DATA_DIR (the anet node's data directory).
`

func main() {
	log.SetFlags(0)
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	lay, err := paths.Default()
	if err != nil {
		log.Fatal(err)
	}
	cmd, args := os.Args[1], os.Args[2:]
	switch cmd {
	case "serve":
		err = serve(lay)
	case "install":
		err = install(lay, args)
	case "uninstall":
		err = uninstall(lay, args)
	case "status":
		err = status(lay)
	case "notify", "send":
		err = notify(lay, cmd, args)
	case "ask":
		os.Exit(ask(lay, args))
	case "inbox":
		err = inbox(lay, args)
	case "tasks":
		err = tasks(lay, args)
	case "pair":
		err = pair(lay, args)
	case "devices":
		err = devices(lay, args)
	case "routing":
		err = routingCmd(lay, args)
	case "policy":
		err = policyCmd(lay, args)
	case "grants":
		err = grantsCmd(lay, args)
	case "upstreams":
		err = upstreamsCmd(lay, args)
	case "computers":
		err = computersCmd(lay, args)
	case "task":
		err = taskCmd(lay, args)
	case "messages":
		err = messagesCmd(lay, args)
	case "hook":
		if len(args) < 1 {
			log.Fatal("usage: anet-inbox hook EVENT (called by Claude Code)")
		}
		os.Exit(hooks.Run(args[0], args[1:], lay, os.Stdin, os.Stdout, os.Stderr))
	case "hooks":
		err = hooksCmd(lay, args, os.Stdin, os.Stdout)
	case "mcp":
		if len(args) > 0 && (args[0] == "install" || args[0] == "uninstall") {
			err = mcpCmd(lay, args, os.Stdin, os.Stdout)
			break
		}
		err = mcp.Serve(localapi.NewClient(lay.LocalSocket()), os.Stdin, os.Stdout, version)
	case "version", "--version", "-v":
		fmt.Println("anet-inbox", version)
	case "help", "--help", "-h":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		var api *localapi.APIError
		if errors.As(err, &api) {
			log.Fatalf("anet-inbox: %s", api.Error())
		}
		log.Fatalf("anet-inbox: %v", err)
	}
}

func client(lay paths.Layout) *localapi.Client { return localapi.NewClient(lay.LocalSocket()) }

func ctx() context.Context {
	c, _ := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	return c
}

// ------------------------------------------------------------- serve

func serve(lay paths.Layout) error {
	if err := lay.Ensure(); err != nil {
		return err
	}
	cfg, err := lay.LoadConfig()
	if err != nil {
		return err
	}
	logger := log.New(os.Stderr, "", log.LstdFlags)
	logf := func(f string, a ...any) { logger.Printf(f, a...) }
	st, err := store.Open(lay.DB())
	if err != nil {
		return err
	}
	defer st.Close()
	nc := node.New(cfg.AnetDataDir)
	var ns node.Status
	for i := 0; ; i++ {
		if ns, err = nc.Status(); err == nil {
			break
		}
		if i == 0 {
			logf("waiting for the anet node (%s): %v", cfg.AnetDataDir, err)
		}
		time.Sleep(3 * time.Second)
	}
	token, err := ensureToken(lay)
	if err != nil {
		return err
	}
	c := core.New(st, nc, lay, cfg, ns.AID, logf)
	c.Version = version
	if o, err := ringOptions(); err != nil {
		return err
	} else {
		c.SetRingOptions(o)
	}
	c.Writer = node.ForeignWriter(cfg.AnetDataDir) == ""

	svcLn, err := listenUnix(lay.ServiceSocket())
	if err != nil {
		return err
	}
	localLn, err := listenUnix(lay.LocalSocket())
	if err != nil {
		return err
	}
	cx := ctx()
	// Sessions resumed from a device (contract 1.2) run under the
	// scheduler's settings, when there are any; the switch resume decides.
	var sched paths.Scheduler
	if cfg.Scheduler != nil {
		sched = *cfg.Scheduler
	}
	c.Resumer = scheduler.NewResumer(cx, c, sched, logf)
	go http.Serve(svcLn, service.Handler(c, func() string { return token }))
	srv := &http.Server{Handler: localapi.Handler(c)}
	go srv.Serve(localLn)
	logf("anet-inbox %s serving node %s (anet %s); devices: %d", version, ns.AID, ns.Version, len(c.Status().Devices))
	if sc := cfg.Scheduler; sc != nil && sc.Enabled {
		if sch, err := scheduler.New(c, *sc, logf); err != nil {
			logf("%v; tasks wait for an agent to take them", err)
		} else {
			go sch.Run(cx)
		}
	}
	c.Run(cx)
	logf("stopping")
	svcLn.Close()
	localLn.Close()
	return nil
}

// ringOptions are the settings of ring calls that a test rig may give
// through the environment: ANET_INBOX_RING_CA, a PEM file of roots that
// replace the system's, and ANET_INBOX_RING_ALLOW_PRIVATE=1, which lets a
// direct call reach a relay on a private or loopback address. Neither is
// for production use.
func ringOptions() (ring.Options, error) {
	var o ring.Options
	if f := os.Getenv("ANET_INBOX_RING_CA"); f != "" {
		pem, err := os.ReadFile(f)
		if err != nil {
			return o, fmt.Errorf("ANET_INBOX_RING_CA: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return o, fmt.Errorf("ANET_INBOX_RING_CA: no certificate in %s", f)
		}
		o.RootCAs = pool
	}
	o.AllowPrivate = os.Getenv("ANET_INBOX_RING_ALLOW_PRIVATE") == "1"
	return o, nil
}

func listenUnix(path string) (net.Listener, error) {
	if conn, err := net.DialTimeout("unix", path, time.Second); err == nil {
		conn.Close()
		return nil, fmt.Errorf("another Inbox is already serving %s", path)
	}
	os.Remove(path)
	old := syscall.Umask(0o177)
	ln, err := net.Listen("unix", path)
	syscall.Umask(old)
	if err != nil {
		return nil, err
	}
	os.Chmod(path, 0o600)
	return ln, nil
}

func ensureToken(lay paths.Layout) (string, error) {
	if b, err := os.ReadFile(lay.ServiceToken()); err == nil && len(strings.TrimSpace(string(b))) >= 32 {
		return strings.TrimSpace(string(b)), nil
	}
	var r [32]byte
	rand.Read(r[:])
	tok := hex.EncodeToString(r[:])
	return tok, paths.WriteFileAtomic(lay.ServiceToken(), []byte(tok+"\n"), 0o600)
}

// ------------------------------------------------------------- install

func confirm(yes bool, question string) bool {
	if yes {
		return true
	}
	fmt.Fprintf(os.Stderr, "%s [y/N] ", question)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes"
}

func offers() []node.Offer {
	return []node.Offer{
		{ID: contract.CapMessage, Route: service.RouteMessage, Description: "ANet Inbox: messages, requests and answers between the owner's devices and the agents on this machine."},
		{ID: contract.CapPair, Route: service.RoutePair, Description: "ANet Inbox: join the owner's device group with a one-time pairing code."},
		{ID: contract.CapQuery, Route: service.RouteQuery, Description: "ANet Inbox: agents, pending requests and messages, for the owner's devices."},
	}
}

// The public entry of message.send/1: only peers on the allow list (the
// owner's devices and friends), with one voice file per call.
func messagePublic() map[string]any {
	return map[string]any{
		"id": contract.CapMessage, "allow_only": true,
		"per_caller_per_min": json.Number("60"), "per_caller_inflight": json.Number("4"), "max_args_bytes": json.Number("16384"),
		// No file rule: anet 0.3.9 takes files only in the exact number a
		// rule fixes, so a rule for voice clips would refuse every call
		// without one. Devices send voice messages as their transcript.
		"discard": true,
	}
}

func install(lay paths.Layout, args []string) error {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	anet := fs.String("anet", "anet", "the anet binary that controls the node")
	name := fs.String("name", "", "the name devices show for this Inbox (default: host name)")
	lang := fs.String("lang", "", "language of the texts the Inbox writes: en or zh")
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	svc := fs.Bool("service", runtime.GOOS == "darwin", "start `anet-inbox serve` at login (a LaunchAgent on macOS, a systemd user unit on Linux)")
	fs.Parse(args)
	if err := lay.Ensure(); err != nil {
		return err
	}
	cfg, err := lay.LoadConfig()
	if err != nil {
		return err
	}
	if *name != "" {
		cfg.Name = *name
	}
	if *lang == "zh" || *lang == "en" {
		cfg.Lang = *lang
	}
	if err := lay.SaveConfig(cfg); err != nil {
		return err
	}
	if _, err := ensureToken(lay); err != nil {
		return err
	}
	if w := node.ForeignWriter(cfg.AnetDataDir); w != "" {
		// One writer per node: the Inbox hands its declarations to w, which
		// merges them into config.json and restarts the node.
		p, err := writeDropIn(lay)
		if err != nil {
			return err
		}
		fmt.Printf("%s writes this node's configuration. The Inbox's declarations are in %s;\n%s merges them within a few seconds.\n", w, p, w)
		if *svc {
			if err := installService(lay); err != nil {
				return err
			}
		}
		return nil
	}
	nc := node.New(cfg.AnetDataDir)
	ns, err := nc.Status()
	if err != nil {
		return fmt.Errorf("the anet node in %s is not running (start it with: anet up): %w", cfg.AnetDataDir, err)
	}
	fmt.Printf("Node %s (anet %s), data directory %s\n", ns.AID, ns.Version, cfg.AnetDataDir)
	fmt.Printf("The Inbox will declare %s, %s and %s in the node's config.json (other sections are kept byte for byte,\n", contract.CapMessage, contract.CapPair, contract.CapQuery)
	fmt.Printf("with a backup), restart the node once, and offer %s to the peers on the node's allow list.\n", contract.CapMessage)
	if !confirm(*yes, "Proceed?") {
		return errors.New("not installed")
	}
	changed, err := nc.Declare(offers(), lay.ServiceSocket(), lay.ServiceToken())
	if err != nil {
		return err
	}
	if changed {
		fmt.Println("Restarting the node …")
		if err := nc.Restart(resolve(*anet)); err != nil {
			return err
		}
	}
	if err := nc.Publish([]map[string]any{messagePublic()}, nil); err != nil {
		return fmt.Errorf("offer %s: %w", contract.CapMessage, err)
	}
	if *svc {
		if err := installService(lay); err != nil {
			return err
		}
		fmt.Println("Installed. Pair a device: anet-inbox pair")
		return nil
	}
	fmt.Println("Installed. Keep `anet-inbox serve` running (install --service starts it at login), then pair a device: anet-inbox pair")
	return nil
}

// writeDropIn writes the Inbox's declarations for the node's configuration
// writer (ANet Local on a Mac): service.d/inbox.json.
func writeDropIn(lay paths.Layout) (string, error) {
	dir := filepath.Join(lay.Root, "service.d")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	os.Chmod(dir, 0o700)
	doc := map[string]any{
		"version": 1, "product": "ANet Inbox",
		"capabilities": node.Entries(offers(), lay.ServiceSocket(), lay.ServiceToken()),
		"public":       []map[string]any{messagePublic()},
	}
	b, _ := json.MarshalIndent(doc, "", "  ")
	p := filepath.Join(dir, "inbox.json")
	return p, paths.WriteFileAtomic(p, append(b, '\n'), 0o600)
}

const launchLabel = "org.agentnetwork.anet-inbox"

// serviceName is the login service of the Inbox in lay.Root: launchLabel for
// the default directory (~/.anet-inbox), and launchLabel with a short hash of
// the directory for any other, so that an Inbox installed elsewhere (a test,
// a second Inbox) never replaces the default one's service.
func serviceName(lay paths.Layout) string {
	home, _ := os.UserHomeDir()
	if sameDir(lay.Root, filepath.Join(home, ".anet-inbox")) {
		return launchLabel
	}
	sum := sha256.Sum256([]byte(filepath.Clean(lay.Root)))
	return launchLabel + "." + hex.EncodeToString(sum[:4])
}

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

// installService starts `anet-inbox serve` at login and now: a LaunchAgent
// on macOS; on Linux a systemd user unit, which the user enables.
func installService(lay paths.Layout) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	home, _ := os.UserHomeDir()
	// The scheduler finds claude, and the hooks find the Inbox, on this path.
	pathEnv := strings.Join([]string{filepath.Join(home, ".local", "bin"), "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"}, ":")
	label := serviceName(lay)
	switch runtime.GOOS {
	case "darwin":
		plist := filepath.Join(home, "Library", "LaunchAgents", label+".plist")
		esc := func(s string) string {
			return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
		}
		body := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>` + label + `</string>
  <key>ProgramArguments</key><array><string>` + esc(exe) + `</string><string>serve</string></array>
  <key>EnvironmentVariables</key><dict>
    <key>ANET_INBOX_DIR</key><string>` + esc(lay.Root) + `</string>
    <key>PATH</key><string>` + esc(pathEnv) + `</string>
  </dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
  <key>ThrottleInterval</key><integer>10</integer>
  <key>ProcessType</key><string>Background</string>
  <key>StandardOutPath</key><string>` + esc(lay.Log()) + `</string>
  <key>StandardErrorPath</key><string>` + esc(lay.Log()) + `</string>
</dict>
</plist>
`
		if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
			return err
		}
		if err := paths.WriteFileAtomic(plist, []byte(body), 0o644); err != nil {
			return err
		}
		if err := restartAgent(label, plist); err != nil {
			return err
		}
		fmt.Printf("Started at login and now: %s\n", plist)
	case "linux":
		unitName := "anet-inbox"
		if label != launchLabel {
			unitName = "anet-inbox-" + strings.TrimPrefix(label, launchLabel+".")
		}
		unit := filepath.Join(home, ".config", "systemd", "user", unitName+".service")
		body := "[Unit]\nDescription=ANet Inbox\nAfter=network-online.target\n\n[Service]\nEnvironment=ANET_INBOX_DIR=" + lay.Root +
			"\nEnvironment=PATH=" + pathEnv + "\nExecStart=" + exe + " serve\nRestart=on-failure\nRestartSec=10\n\n[Install]\nWantedBy=default.target\n"
		if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
			return err
		}
		if err := paths.WriteFileAtomic(unit, []byte(body), 0o644); err != nil {
			return err
		}
		fmt.Printf("Wrote %s. Enable it with:\n  systemctl --user daemon-reload && systemctl --user enable --now %s\n", unit, unitName)
		fmt.Println("On a server without a login session, also run once: loginctl enable-linger $USER")
	default:
		return fmt.Errorf("--service is not supported on %s", runtime.GOOS)
	}
	return nil
}

// restartAgent loads the LaunchAgent at plist, replacing a running instance.
// launchctl bootout returns before the old job is gone, and a bootstrap of
// the same label fails (error 5) until it is: wait for it, then retry.
func restartAgent(label, plist string) error {
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	target := domain + "/" + label
	loaded := func() bool { return exec.Command("launchctl", "print", target).Run() == nil }
	if loaded() {
		exec.Command("launchctl", "bootout", target).Run()
		for i := 0; i < 100 && loaded(); i++ {
			time.Sleep(100 * time.Millisecond)
		}
	}
	var out []byte
	var err error
	for i := 0; i < 5; i++ {
		if out, err = exec.Command("launchctl", "bootstrap", domain, plist).CombinedOutput(); err == nil {
			return nil
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("launchctl bootstrap: %v: %s", err, strings.TrimSpace(string(out)))
}

// removeService stops and removes what installService wrote for this Inbox.
func removeService(lay paths.Layout) {
	home, _ := os.UserHomeDir()
	label := serviceName(lay)
	switch runtime.GOOS {
	case "darwin":
		exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%d/%s", os.Getuid(), label)).Run()
		os.Remove(filepath.Join(home, "Library", "LaunchAgents", label+".plist"))
	case "linux":
		unitName := "anet-inbox"
		if label != launchLabel {
			unitName = "anet-inbox-" + strings.TrimPrefix(label, launchLabel+".")
		}
		if _, err := os.Stat(filepath.Join(home, ".config", "systemd", "user", unitName+".service")); err == nil {
			fmt.Printf("Disable the unit with: systemctl --user disable --now %s\n", unitName)
		}
	}
}

func uninstall(lay paths.Layout, args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ExitOnError)
	anet := fs.String("anet", "anet", "the anet binary that controls the node")
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	fs.Parse(args)
	cfg, err := lay.LoadConfig()
	if err != nil {
		return err
	}
	if !confirm(*yes, "Withdraw the Inbox's capabilities from the node and restart it?") {
		return errors.New("not changed")
	}
	removeService(lay)
	if w := node.ForeignWriter(cfg.AnetDataDir); w != "" {
		os.Remove(filepath.Join(lay.Root, "service.d", "inbox.json"))
		fmt.Printf("%s withdraws the Inbox's declarations within a few seconds.\n", w)
		return nil
	}
	nc := node.New(cfg.AnetDataDir)
	if err := nc.Publish(nil, []string{contract.CapMessage, contract.CapPair, contract.CapQuery}); err != nil {
		fmt.Fprintln(os.Stderr, "withdraw the public entries:", err)
	}
	changed, err := nc.Undeclare(lay.ServiceSocket())
	if err != nil {
		return err
	}
	if changed {
		return nc.Restart(resolve(*anet))
	}
	return nil
}

func resolve(bin string) string {
	if p, err := exec.LookPath(bin); err == nil {
		return p
	}
	return bin
}

// ------------------------------------------------------------- commands

func status(lay paths.Layout) error {
	var s core.Status
	if err := client(lay).Do(ctx(), "GET", "/v1/status", nil, &s); err != nil {
		return err
	}
	fmt.Printf("ANet Inbox %s  %s\nnode       %s  (%s)\n", s.Version, s.Name, s.AID, map[bool]string{true: "running, anet " + s.NodeName, false: "not reachable"}[s.NodeUp])
	fmt.Println("note       this is the ANet Inbox product; `anet inbox` is the node's own task list")
	fmt.Printf("devices    %d\n", len(s.Devices))
	for _, d := range s.Devices {
		seen := "never"
		if d.LastSeen > 0 {
			seen = time.Unix(d.LastSeen, 0).Format("01-02 15:04")
		}
		fmt.Printf("  %-8s %-20s max risk %d  features %-22s last seen %s  %s\n", d.Kind, d.Name, d.MaxRisk, strings.Join(d.Features, ","), seen, d.AID)
	}
	fmt.Printf("pending    %d\n", len(s.Pending))
	for _, a := range s.Pending {
		fmt.Printf("  %s risk %d expires %s  %s\n", a.Msg.ID, a.Msg.Ask.Risk, time.Unix(a.Msg.Ask.Expires, 0).Format("15:04:05"), a.Msg.Text)
	}
	fmt.Printf("outbox     %v\n", s.Outbox)
	if s.Rings != nil {
		fmt.Printf("rings      %v\n", s.Rings)
	}
	return nil
}

func notify(lay paths.Layout, cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	pri := fs.Int("pri", 1, "priority: 0 silent, 1 normal, 2 urgent")
	title := fs.String("title", "", "title")
	thread := fs.String("thread", "", "thread")
	fs.Parse(args)
	req := core.NoticeRequest{Text: strings.Join(fs.Args(), " "), Title: *title, Thread: *thread, Pri: pri}
	if cmd == "send" {
		req.Kind = contract.KindText
	}
	var r struct {
		ID      string `json:"id"`
		Devices int    `json:"devices"`
	}
	if err := client(lay).Do(ctx(), "POST", "/v1/notify", req, &r); err != nil {
		return err
	}
	fmt.Printf("%s queued for %d devices\n", r.ID, r.Devices)
	return nil
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(s string) error { *m = append(*m, s); return nil }

func ask(lay paths.Layout, args []string) int {
	fs := flag.NewFlagSet("ask", flag.ExitOnError)
	risk := fs.Int("risk", 1, "0 low, 1 medium, 2 high")
	category := fs.String("category", "", "exec, write, delete, send, read, files, calendar, pay, other")
	ttl := fs.Int("ttl", 0, "seconds before the request expires")
	noWait := fs.Bool("no-wait", false, "print the request id and return")
	thread := fs.String("thread", "", "thread")
	detail := fs.String("detail", "", "details for phones and desktops")
	task := fs.String("task", "", "the task the request belongs to")
	choice := fs.Bool("choice", false, "a single choice among the options (the default with --option)")
	question := fs.Bool("question", false, "a question: the options are suggestions, the owner may answer in words")
	multiSel := fs.Bool("multi", false, "a choice of several options")
	free := fs.Int("free", 0, "with --question: the longest answer in words, in bytes (default 500)")
	var opts multi
	fs.Var(&opts, "option", "an option (repeat; 2–3 for a card)")
	fs.Parse(args)
	req := core.AskRequest{Text: strings.Join(fs.Args(), " "), Risk: *risk, Category: *category, TTL: *ttl, Thread: *thread, Detail: *detail,
		Source: "cli", TaskID: *task}
	switch {
	case *question:
		req.Form, req.Options, req.Risk = contract.FormQuestion, opts, 0
		req.Free = *free
		if req.Free <= 0 {
			req.Free = 500
		}
	case *multiSel:
		req.Form, req.Options, req.Risk = contract.FormMulti, opts, 0
	case *choice || len(opts) > 0:
		req.Type, req.Options = contract.AskChoice, opts
		d := len(opts) - 1
		req.Deny = &d
	}
	path := "/v1/ask?wait=86400"
	if *noWait {
		path = "/v1/ask"
	}
	var r localapi.AskResult
	err := client(lay).Do(context.Background(), "POST", path, req, &r)
	if err != nil {
		var api *localapi.APIError
		if errors.As(err, &api) && (api.Code == "no_surface" || api.Code == "owner_present") {
			fmt.Fprintln(os.Stderr, "anet-inbox:", api.Error())
			return 3
		}
		fmt.Fprintln(os.Stderr, "anet-inbox:", err)
		return 4
	}
	switch r.State {
	case "waiting":
		fmt.Println(r.ID)
		return 0
	case "allowed":
		fmt.Printf("allowed by %s\n", r.By)
		return 0
	case "chosen":
		var vals []string
		for _, v := range r.Values {
			vals = append(vals, strings.Join(v, ", "))
		}
		if len(vals) == 0 && r.Form == "" {
			vals = []string{r.Option}
		}
		if len(vals) == 0 {
			fmt.Printf("skipped (by %s)\n", r.By)
			return 1
		}
		fmt.Printf("%s (by %s)\n", strings.Join(vals, "; "), r.By)
		return 0
	case "denied":
		fmt.Printf("denied by %s\n", r.By)
		return 1
	default:
		fmt.Println(r.State)
		return 2
	}
}

func inbox(lay paths.Layout, args []string) error {
	fs := flag.NewFlagSet("inbox", flag.ExitOnError)
	thread := fs.String("thread", "", "thread")
	follow := fs.Bool("follow", false, "keep printing new messages")
	limit := fs.Int("limit", 20, "messages")
	fs.Parse(args)
	cl := client(lay)
	var after int64
	c := ctx()
	for {
		var r struct {
			Messages []store.Message `json:"messages"`
		}
		q := fmt.Sprintf("/v1/messages?thread=%s&after=%d&limit=%d", *thread, after, *limit)
		if *follow && after > 0 {
			q += "&wait=60"
		}
		if err := cl.Do(c, "GET", q, nil, &r); err != nil {
			if c.Err() != nil {
				return nil
			}
			return err
		}
		for _, m := range r.Messages {
			who := "→ devices"
			if m.Dir == "in" {
				who = "← " + shortAID(m.Peer)
			}
			fmt.Printf("%s %-12s %-7s %-18s %s\n", time.Unix(m.Received, 0).Format("01-02 15:04:05"), who, m.Msg.Kind, m.Msg.ID, m.Msg.Text)
			after = max(after, m.Received)
		}
		if !*follow {
			return nil
		}
		if after == 0 {
			after = time.Now().Unix() - 1
		}
	}
}

func shortAID(a string) string {
	if len(a) > 8 {
		return "…" + a[len(a)-8:]
	}
	return a
}

func tasks(lay paths.Layout, args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		args = append([]string{"list"}, args...)
	}
	cl := client(lay)
	switch args[0] {
	case "list":
		fs := flag.NewFlagSet("list", flag.ExitOnError)
		state := fs.String("state", "open", "open, ended or all")
		fs.Parse(args[1:])
		var r struct {
			Tasks []core.TaskInfo `json:"tasks"`
		}
		if err := cl.Do(ctx(), "GET", "/v1/tasks?state="+*state, nil, &r); err != nil {
			return err
		}
		for _, t := range r.Tasks {
			step := ""
			if t.Progress != nil && t.Progress.Step != "" {
				step = "  " + t.Progress.Step
			}
			fmt.Printf("%-9s %-24s %-20s %s%s\n", t.State, t.ID, t.Thread, contract.Clip(t.Title, 60), step)
		}
		if len(r.Tasks) == 0 {
			fmt.Println("No tasks.")
		}
		return nil
	case "next":
		fs := flag.NewFlagSet("next", flag.ExitOnError)
		wait := fs.Int("wait", 0, "seconds to wait")
		thread := fs.String("thread", "", "thread")
		fs.Parse(args[1:])
		var r struct {
			Task *store.Task `json:"task"`
		}
		if err := cl.Do(ctx(), "GET", fmt.Sprintf("/v1/tasks/next?wait=%d&thread=%s", *wait, *thread), nil, &r); err != nil {
			return err
		}
		if r.Task == nil {
			fmt.Println("no task")
			return nil
		}
		b, _ := json.MarshalIndent(r.Task, "", "  ")
		fmt.Println(string(b))
	case "input":
		if len(args) < 2 {
			return errors.New("usage: anet-inbox tasks input ID")
		}
		var r struct {
			Input []string `json:"input"`
		}
		if err := cl.Do(ctx(), "GET", "/v1/tasks/input?id="+args[1], nil, &r); err != nil {
			return err
		}
		for _, s := range r.Input {
			fmt.Println(s)
		}
	case "progress":
		if len(args) < 2 {
			return errors.New("usage: anet-inbox tasks progress ID [STEP]")
		}
		return cl.Do(ctx(), "POST", "/v1/tasks/progress", map[string]string{"ID": args[1], "Step": strings.Join(args[2:], " ")}, nil)
	case "finish":
		fs := flag.NewFlagSet("finish", flag.ExitOnError)
		failed := fs.Bool("failed", false, "the task failed")
		if len(args) < 2 {
			return errors.New("usage: anet-inbox tasks finish ID [--failed] TEXT")
		}
		fs.Parse(args[2:])
		state := "done"
		if *failed {
			state = "failed"
		}
		return cl.Do(ctx(), "POST", "/v1/tasks/finish", map[string]string{"ID": args[1], "State": state, "Text": strings.Join(fs.Args(), " ")}, nil)
	default:
		return errors.New("usage: anet-inbox tasks next|input|progress|finish")
	}
	return nil
}

func pair(lay paths.Layout, args []string) error {
	fs := flag.NewFlagSet("pair", flag.ExitOnError)
	minutes := fs.Int("minutes", 3, "how long the window stays open (1–10)")
	fs.Parse(args)
	var r struct {
		Text    string `json:"text"`
		Code    string `json:"code"`
		Expires int64  `json:"expires"`
	}
	if err := client(lay).Do(ctx(), "POST", "/v1/pair", map[string]int{"minutes": *minutes}, &r); err != nil {
		return err
	}
	fmt.Printf("Pairing is open until %s. On a Mac, paste this text into ANet Local (通讯 › 联系人 › 添加智能体),\nwhich registers its cards; in ANetHi, scan it or paste it:\n\n  %s\n\nCode: %s-%s\n", time.Unix(r.Expires, 0).Format("15:04:05"), r.Text, r.Code[:5], r.Code[5:])
	return nil
}

func devices(lay paths.Layout, args []string) error {
	cl := client(lay)
	if len(args) == 0 || args[0] == "list" {
		var r struct {
			Devices []store.Device `json:"devices"`
		}
		if err := cl.Do(ctx(), "GET", "/v1/devices", nil, &r); err != nil {
			return err
		}
		for _, d := range r.Devices {
			fmt.Printf("%-8s %-20s max risk %d  %-22s %s\n", d.Kind, d.Name, d.MaxRisk, strings.Join(d.Features, ","), d.AID)
		}
		if len(r.Devices) == 0 {
			fmt.Println("No devices. Pair one with: anet-inbox pair")
		}
		return nil
	}
	switch args[0] {
	case "add":
		if len(args) < 2 {
			return errors.New("usage: anet-inbox devices add AID --kind card|phone|desktop [--name N] [--features ask,result]")
		}
		fs := flag.NewFlagSet("add", flag.ExitOnError)
		kind := fs.String("kind", "card", "card, phone or desktop")
		name := fs.String("name", "", "name")
		features := fs.String("features", "", "features, comma separated (ask, result, status, read, voice)")
		fs.Parse(args[2:])
		d := contract.PairDevice{AID: args[1], Kind: *kind, Name: *name}
		if *features != "" {
			d.Features = strings.Split(*features, ",")
		}
		var out store.Device
		if err := cl.Do(ctx(), "POST", "/v1/devices", d, &out); err != nil {
			return err
		}
		fmt.Printf("Added %s %s (max risk %d); it is on the node's allow list.\n", out.Kind, out.Name, out.MaxRisk)
	case "remove":
		if len(args) < 2 {
			return errors.New("usage: anet-inbox devices remove AID")
		}
		return cl.Do(ctx(), "POST", "/v1/devices/remove", map[string]string{"aid": args[1]}, nil)
	default:
		return errors.New("usage: anet-inbox devices [list|add|remove]")
	}
	return nil
}

var _ = io.Discard

// routingCmd shows or changes the routing policy.
func routingCmd(lay paths.Layout, args []string) error {
	cl := client(lay)
	var out json.RawMessage
	switch {
	case len(args) == 0 || args[0] == "show":
		if err := cl.Do(ctx(), "GET", "/v1/routing", nil, &out); err != nil {
			return err
		}
	case args[0] == "reset":
		if err := cl.Do(ctx(), "POST", "/v1/routing/reset", nil, &out); err != nil {
			return err
		}
	case args[0] == "set" && len(args) > 1:
		patch, err := routingPatch(args[1:])
		if err != nil {
			return err
		}
		if err := cl.Do(ctx(), "POST", "/v1/routing", json.RawMessage(patch), &out); err != nil {
			return err
		}
	default:
		return errors.New("usage: anet-inbox routing [show | set KEY=VALUE... | reset]")
	}
	var pretty any
	json.Unmarshal(out, &pretty)
	b, _ := json.MarshalIndent(pretty, "", "  ")
	fmt.Println(string(b))
	return nil
}

// routingPatch turns KEY=VALUE pairs (dotted keys) into a JSON merge patch.
// A value that is JSON (true, 10, null, a list) is taken as such; anything
// else is a string.
func routingPatch(pairs []string) ([]byte, error) {
	root := map[string]any{}
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("%q is not KEY=VALUE", p)
		}
		var val any
		if json.Unmarshal([]byte(v), &val) != nil {
			val = v
		}
		keys := strings.Split(k, ".")
		m := root
		for _, key := range keys[:len(keys)-1] {
			next, ok := m[key].(map[string]any)
			if !ok {
				next = map[string]any{}
				m[key] = next
			}
			m = next
		}
		m[keys[len(keys)-1]] = val
	}
	return json.Marshal(root)
}

// grantsCmd lists, adds (collaborators) or revokes the owner's grants.
func grantsCmd(lay paths.Layout, args []string) error {
	cl := client(lay)
	if len(args) >= 1 && args[0] == "revoke" {
		if len(args) < 2 {
			return errors.New("usage: anet-inbox grants revoke ID")
		}
		return cl.Do(ctx(), "POST", "/v1/grants/revoke", map[string]string{"id": args[1]}, nil)
	}
	if len(args) >= 1 && args[0] == "add" {
		if len(args) < 2 || strings.HasPrefix(args[1], "-") {
			return errors.New("usage: anet-inbox grants add AID --label L --thread T [--thread T]... --may view,answer,message,submit [--days N]")
		}
		fs := flag.NewFlagSet("add", flag.ExitOnError)
		label := fs.String("label", "", "the collaborator's name as the owner's devices show it")
		var threads multi
		fs.Var(&threads, "thread", "a thread the collaborator may work with (repeat for several)")
		may := fs.String("may", "view", "view, answer, message, submit (comma separated)")
		days := fs.Int("days", core.PeerDefaultDay, "days until the grant ends (1–30)")
		yes := fs.Bool("yes", false, "do not ask for confirmation")
		fs.Parse(args[2:])
		req := core.PeerGrantRequest{AID: args[1], Label: *label, Threads: threads, May: strings.Split(*may, ","), Days: *days}
		fmt.Printf("Grant %q (%s) for %d days, on the threads %s: %s; requests of low risk at most, for this once.\n",
			req.Label, req.AID, req.Days, strings.Join(req.Threads, ", "), strings.Join(req.May, ", "))
		fmt.Println("The node's allow list gains this AID until the grant ends or is revoked.")
		if !confirm(*yes, "Create the grant?") {
			return errors.New("not created")
		}
		var g store.Grant
		if err := cl.Do(ctx(), "POST", "/v1/grants", req, &g); err != nil {
			return err
		}
		fmt.Printf("Created %s, until %s. Revoke it with: anet-inbox grants revoke %s\n", g.ID, time.Unix(g.Until, 0).Format("2006-01-02 15:04"), g.ID)
		return nil
	}
	fs := flag.NewFlagSet("grants", flag.ExitOnError)
	all := fs.Bool("all", false, "include grants that have ended")
	fs.Parse(args)
	path := "/v1/grants"
	if *all {
		path += "?all=1"
	}
	var r struct {
		Grants []store.Grant `json:"grants"`
	}
	if err := cl.Do(ctx(), "GET", path, nil, &r); err != nil {
		return err
	}
	for _, g := range r.Grants {
		state := ""
		if g.Revoked > 0 {
			state = "  (revoked)"
		}
		if g.Kind == "peer" {
			fmt.Printf("%-22s %-8s risk <= %d  until %-16s %s: %s on %s  %s%s\n", g.ID, "peer", g.MaxRisk, time.Unix(g.Until, 0).Format("2006-01-02 15:04"),
				g.Label, strings.Join(g.May, ","), strings.Join(g.Threads, ","), g.AID, state)
			continue
		}
		until := "for task " + g.TaskID
		if g.Scope == contract.ScopeTimed {
			until = "until " + time.Unix(g.Until, 0).Format("2006-01-02 15:04")
		}
		fmt.Printf("%-22s %-8s risk <= %d  %-22s %-24s by %s%s\n", g.ID, g.Category, g.MaxRisk, until, g.Thread, g.ByName, state)
	}
	if len(r.Grants) == 0 {
		fmt.Println("No grants.")
	}
	return nil
}

// upstreamsCmd lists, joins, adds and removes upstream Inboxes, and shows
// their mirrored tasks.
func upstreamsCmd(lay paths.Layout, args []string) error {
	cl := client(lay)
	if len(args) == 0 || args[0] == "list" {
		var r struct {
			Inboxes []store.Upstream `json:"inboxes"`
		}
		if err := cl.Do(ctx(), "GET", "/v1/upstreams", nil, &r); err != nil {
			return err
		}
		for _, u := range r.Inboxes {
			kind := "owner"
			if u.Peer {
				kind = "peer"
			}
			fmt.Printf("%-6s %-24s %s\n", kind, u.Name, u.AID)
		}
		if len(r.Inboxes) == 0 {
			fmt.Println("This computer belongs to no other Inbox. Join one with: anet-inbox upstreams join TEXT")
		}
		return nil
	}
	need := func(n int, usage string) error {
		if len(args) < n {
			return errors.New("usage: anet-inbox upstreams " + usage)
		}
		return nil
	}
	switch args[0] {
	case "join":
		if err := need(2, "join TEXT"); err != nil {
			return err
		}
		var u store.Upstream
		if err := cl.Do(ctx(), "POST", "/v1/upstreams/join", map[string]string{"text": strings.Join(args[1:], " ")}, &u); err != nil {
			return err
		}
		fmt.Printf("This computer is now a desktop of the Inbox %s (%s).\n", u.Name, u.AID)
	case "add":
		if err := need(2, "add AID [--name N] [--peer]"); err != nil {
			return err
		}
		fs := flag.NewFlagSet("add", flag.ExitOnError)
		name := fs.String("name", "", "the name to show for it")
		peer := fs.Bool("peer", false, "another person's Inbox that gave this computer a collaborator grant")
		fs.Parse(args[2:])
		return cl.Do(ctx(), "POST", "/v1/upstreams", map[string]any{"aid": args[1], "name": *name, "peer": *peer}, nil)
	case "remove":
		if err := need(2, "remove AID"); err != nil {
			return err
		}
		return cl.Do(ctx(), "POST", "/v1/upstreams/remove", map[string]string{"aid": args[1]}, nil)
	case "hello":
		if err := need(2, "hello AID"); err != nil {
			return err
		}
		return cl.Do(ctx(), "POST", "/v1/upstreams/"+args[1]+"/hello", nil, nil)
	case "tasks":
		aid := ""
		rest := args[1:]
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			aid, rest = rest[0], rest[1:]
		}
		fs := flag.NewFlagSet("tasks", flag.ExitOnError)
		state := fs.String("state", "open", "open, ended or all")
		refresh := fs.Bool("refresh", false, "read the task list from the upstream first")
		fs.Parse(rest)
		if *refresh {
			if aid == "" {
				return errors.New("usage: anet-inbox upstreams tasks AID --refresh")
			}
			if err := cl.Do(ctx(), "POST", "/v1/upstreams/"+aid+"/tasks/refresh", nil, nil); err != nil {
				return err
			}
		}
		path := "/v1/upstreams/tasks"
		if aid != "" {
			path = "/v1/upstreams/" + aid + "/tasks"
		}
		var r struct {
			Tasks []core.MirrorTask `json:"tasks"`
		}
		if err := cl.Do(ctx(), "GET", path+"?state="+*state, nil, &r); err != nil {
			return err
		}
		for _, t := range r.Tasks {
			step := ""
			if t.Progress != nil && t.Progress.Step != "" {
				step = "  " + t.Progress.Step
			}
			fmt.Printf("%-9s %-16s %-24s %-20s %s%s\n", t.State, contract.Clip(t.InboxName, 16), t.ID, t.Thread, contract.Clip(t.Title, 60), step)
		}
		if len(r.Tasks) == 0 {
			fmt.Println("No tasks.")
		}
	case "task":
		if err := need(3, "task AID ID [--refresh]"); err != nil {
			return err
		}
		fs := flag.NewFlagSet("task", flag.ExitOnError)
		refresh := fs.Bool("refresh", false, "read the task from the upstream first")
		fs.Parse(args[3:])
		path := "/v1/upstreams/" + args[1] + "/tasks/" + args[2]
		if *refresh {
			path += "?refresh=1"
		}
		var td core.MirrorDetail
		if err := cl.Do(ctx(), "GET", path, nil, &td); err != nil {
			return err
		}
		fmt.Printf("%s  %s  %s (%s)\n", td.Task.State, td.Task.ID, td.Task.Title, td.Task.InboxName)
		for _, m := range td.Messages {
			who := m.Msg.Agent
			if m.State == "sent" || m.State == "delivered" || m.State == "refused" {
				who = "this computer"
			}
			fmt.Printf("  %s %-6s %-14s %s\n", time.Unix(m.Received, 0).Format("01-02 15:04"), m.Msg.Kind, contract.Clip(who, 14), contract.Clip(m.Msg.Text, 100))
		}
	default:
		return errors.New("usage: anet-inbox upstreams [list|join|add|remove|hello|tasks|task]")
	}
	return nil
}

// ------------------------------------------------------------- computers

// computersCmd lists the owner's other computers, and turns the switch
// "accept work from agents on <computer>" on or off (contract 1.3).
func computersCmd(lay paths.Layout, args []string) error {
	cl := client(lay)
	if len(args) == 0 || args[0] == "list" {
		var r struct {
			Computers []core.Computer `json:"computers"`
		}
		if err := cl.Do(ctx(), "GET", "/v1/computers", nil, &r); err != nil {
			return err
		}
		for _, x := range r.Computers {
			accept := "does not accept work"
			if x.Accept {
				accept = "accepts work"
			}
			fmt.Printf("%-24s %-8s %-20s %s\n", contract.Clip(x.Name, 24), x.Via, accept, x.AID)
		}
		if len(r.Computers) == 0 {
			fmt.Println("No other computer of the owner is known here. Join one with: anet-inbox upstreams join TEXT")
		}
		return nil
	}
	if args[0] != "accept" || len(args) != 3 || (args[2] != "on" && args[2] != "off") {
		return errors.New("usage: anet-inbox computers [list] | computers accept NAME|AID on|off")
	}
	var x core.Computer
	if err := cl.Do(ctx(), "POST", "/v1/computers/accept", map[string]any{"computer": args[1], "accept": args[2] == "on"}, &x); err != nil {
		return err
	}
	if x.Accept {
		fmt.Printf("This computer accepts subtasks from the agents on %s.\n", x.Name)
	} else {
		fmt.Printf("This computer no longer accepts subtasks from the agents on %s.\n", x.Name)
	}
	return nil
}
