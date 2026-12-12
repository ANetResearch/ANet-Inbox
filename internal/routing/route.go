package routing

import (
	"sync"
	"time"
)

// Device is a receiver as the policy sees it.
type Device struct {
	AID  string
	Kind string // card, phone, desktop
	// Alerts: the device alerts for a request even when it is marked quiet
	// (a card whose firmware does not declare the feature quiet; firmware
	// 0.6.0 and later does). Phones and desktops show it without an alert.
	Alerts bool
}

// Event describes one message to route.
type Event struct {
	Class    string // Decisions, Lifecycle, Progress, Conversation, Notices
	Ev       string // the event within the class (EvStarted, EvMilestone, EvAgent, ...)
	Thread   string
	App      string
	Pri      int    // the message's own priority
	TaskID   string // the task the message is about
	TaskFrom string // the AID of the device that submitted the task
	TaskTook int64  // seconds the task ran, for a result
	// Present: the owner is at this computer (a result then reaches phones
	// without an alert; contract 1.2, the presence rule of requests).
	Present bool
}

// Route is the outcome of the policy for one receiver.
type Route struct {
	Send      bool
	Pri       int    // the priority for this receiver
	HoldUntil int64  // a request held during quiet hours: send at this time (Unix seconds)
	Quiet     bool   // a request delivered during quiet hours without an alert
	CKey      string // coalescing key: a newer message with the key replaces one still waiting
	Every     int64  // least seconds between two messages with CKey
	Budget    bool   // counts toward the card budget
	Wake      bool   // the receiver is a phone that may be woken (content-free) for this message: at once, or when HoldUntil comes
	Rule      string // the rule that decided, for logs and tests
}

func no(rule string) Route { return Route{Rule: rule} }

// switchOn returns a class switch of a device: its own override, else its
// class's.
func (p Policy) switchOn(d Device, class string) bool {
	s := p.Classes[d.Kind]
	val := map[string]bool{Decisions: s.Decisions, Lifecycle: s.Lifecycle, Progress: s.Progress, Conversation: s.Conversation, Notices: true}[class]
	if o, ok := p.Devices[d.AID]; ok {
		var ov *bool
		switch class {
		case Decisions:
			ov = o.Decisions
		case Lifecycle:
			ov = o.Lifecycle
		case Progress:
			ov = o.Progress
		case Conversation:
			ov = o.Conversation
		}
		if ov != nil {
			val = *ov
		}
	}
	return val
}

// Route decides how a message reaches one receiver at time now (steps 2,
// 4 and 5 of the order of evaluation).
func (p Policy) Route(ev Event, d Device, now time.Time) Route {
	// 2. Switches.
	a := p.Agent(ev.Thread)
	if !*a.Routing {
		return no("agent routing off")
	}
	if ev.App != "" && !p.AppOn(ev.App) {
		return no("application off")
	}
	if !p.switchOn(d, ev.Class) {
		return no(ev.Class + " off for this device")
	}
	r := Route{Send: true, Pri: ev.Pri, Rule: ev.Class}
	card := d.Kind == Card
	switch ev.Class {
	case Progress:
		if a.Progress == Off || (ev.Ev == EvStep && a.Progress != All) {
			return no("progress " + a.Progress + " for this agent")
		}
		r.Pri = 0
	case Lifecycle:
		switch ev.Ev {
		case EvStarted:
			if card && ev.TaskFrom != d.AID {
				return no("started: only to the card that submitted the task")
			}
			r.Pri = 0
		case EvWaiting, EvResumed:
			if d.Kind != Desktop {
				return no("waiting: through the request itself")
			}
		case EvDone:
			r.Pri = 1
			if card && ev.TaskFrom != d.AID && ev.TaskTook < int64(p.LongTask) {
				r.Pri = 0
			}
		case EvFailed:
			r.Pri = 2
		case EvCancelled:
			r.Pri = 0
		}
		if (ev.Ev == EvDone || ev.Ev == EvFailed) && ev.Present && d.Kind == Phone {
			r.Pri = 0 // results alert phones only while the owner is away
			r.Rule += ", owner present"
		}
	case Conversation:
		if ev.Ev == EvOwner && card {
			return no("owner texts are not copied to cards")
		}
	}
	// 4. Quiet hours.
	if end, quiet := p.QuietUntil(d.Kind, now); quiet {
		if ev.Class == Decisions {
			switch p.Quiet[d.Kind].Asks {
			case Quietly:
				if !d.Alerts {
					r.Quiet = true
					break
				}
				// A device that would alert anyway keeps the request until
				// the quiet hours end.
				r.HoldUntil = end.Unix()
				r.Rule += ", no quiet delivery"
			case Deliver:
			default:
				r.HoldUntil = end.Unix()
			}
		} else {
			r.Pri = 0
		}
		r.Rule += ", quiet hours"
	}
	// 5. Rate.
	if ev.TaskID != "" && (ev.Class == Progress || ev.Ev == EvStarted) {
		r.CKey = "progress:" + ev.TaskID
		r.Every = int64(p.ProgressEvery[d.Kind])
	}
	r.Budget = card && ev.Class != Decisions
	// A phone is woken for a request and for what alerts. During its quiet
	// hours nothing alerts and a request is either held (the wake follows
	// when the hold ends), delivered quietly (no wake) or delivered as it is
	// (the request keeps its urgency, and wakes).
	r.Wake = d.Kind == Phone && p.PhoneWake && !r.Quiet && (ev.Class == Decisions || r.Pri >= 1)
	return r
}

// ------------------------------------------------------------- budget

// Budgets keeps the card budget: per card, a window of an hour from its
// first message. Within the window, at most Alerting messages keep their
// alert and at most Silent are sent silently; the others are held back,
// and when the window ends the card receives one digest that counts them.
// The state is in memory: a restart begins new windows.
type Budgets struct {
	mu      sync.Mutex
	win     map[string]*window
	pending []Digest
}

type window struct {
	start            int64
	alerting, silent int
	held             int
	agents           map[string]bool
	agent            string
}

// Digest is the message a card receives at the end of a window in which
// messages were held back.
type Digest struct {
	Device string
	Count  int
	Agent  string // the agent of every message held back, or "" for several
}

// WindowSeconds is the length of a budget window.
const WindowSeconds = 3600

// NewBudgets returns empty budgets.
func NewBudgets() *Budgets { return &Budgets{win: map[string]*window{}} }

// Admit applies the budget of a card to a message of priority pri from an
// agent. It returns the priority to send the message with, and false when
// the message is not sent to the card.
func (b *Budgets) Admit(device string, pri int, agent string, lim Budget, now int64) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	w := b.win[device]
	if w != nil && now >= w.start+WindowSeconds {
		b.close(device, w)
		w = nil
	}
	if w == nil {
		w = &window{start: now, agents: map[string]bool{}}
		b.win[device] = w
	}
	demoted := false
	if pri >= 1 {
		if w.alerting < lim.Alerting {
			w.alerting++
			return pri, true
		}
		demoted, pri = true, 0
	}
	if w.silent < lim.Silent {
		w.silent++
		if demoted {
			w.note(agent)
		}
		return pri, true
	}
	w.note(agent)
	return 0, false
}

// note counts a message held back: sent silently instead of with an
// alert, or not sent.
func (w *window) note(agent string) {
	w.held++
	w.agents[agent] = true
	w.agent = agent
}

func (b *Budgets) close(device string, w *window) {
	if w.held > 0 {
		d := Digest{Device: device, Count: w.held}
		if len(w.agents) == 1 {
			d.Agent = w.agent
		}
		b.pending = append(b.pending, d)
	}
	delete(b.win, device)
}

// Due returns the digests of the windows that have ended by now.
func (b *Budgets) Due(now int64) []Digest {
	b.mu.Lock()
	defer b.mu.Unlock()
	for dev, w := range b.win {
		if now >= w.start+WindowSeconds {
			b.close(dev, w)
		}
	}
	out := b.pending
	b.pending = nil
	return out
}
