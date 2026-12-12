package core

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/routing"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// This file wakes the owner's phones that fetch their messages (feature
// pull). Such a phone is not called with its messages; it fetches them with
// inbox.query/1 "sync" while its application runs. To bring a message to
// it sooner, the Inbox sends the phone's node one small message.send/1 call
// that carries no content: its kind, "wake", and a counter. The phone's
// node receives it like any mail, which lets the phone wake its
// application and fetch. The switch phone_wake turns this off.
//
// A phone receives at most one wake per phone_wake_every_s (120 seconds by
// default): the first message of a burst wakes it at once, and the others
// lead to one more wake when the interval has passed, and only if the
// phone has not fetched them by then. During the phone's quiet hours only a
// request that the policy delivers as it is ("asks": "deliver") wakes it; a
// request held until the quiet hours end wakes it when they end. A device
// of contract 1.0, and a device that the Inbox calls with its messages,
// are never woken.

// KindWake is the kind of the wake message. It is sent only to devices that
// declared contract 1.1 and the feature pull.
const KindWake = "wake"

// WakeBody returns the arguments of the wake with counter n, exactly as
// they are sent: {"kind":"wake","n":<n>}.
func WakeBody(n int64) json.RawMessage {
	return json.RawMessage(`{"kind":"` + KindWake + `","n":` + strconv.FormatInt(n, 10) + `}`)
}

// Wakeable reports whether a device may be woken: a phone of contract 1.1
// or later that fetches its messages.
func Wakeable(d store.Device) bool {
	return d.Kind == contract.DevicePhone && d.Has(contract.FeatPull) && contract.AtLeast(d.Contract, "1.1")
}

// Wake is a wake that the routing policy asks for: for the message Msg, not
// before At (now, or when quiet hours end), Urgent when it is for a request.
type Wake struct {
	Msg    string
	At     int64
	Urgent bool
}

type wakeState struct {
	last   int64 // when the last wake was sent
	due    int64 // a wake is wanted at or after this time; 0 for none
	urgent bool  // the wake that is due is for a request
}

type wakes struct {
	mu  sync.Mutex
	dev map[string]*wakeState
	out sync.WaitGroup // wakes being sent
}

// queueWake is the default Waker: it sends the wake at once when the
// phone's interval allows, and otherwise leaves it for sendWakes.
func (c *Core) queueWake(d store.Device, w Wake) {
	if !Wakeable(d) {
		return
	}
	t := now()
	every := int64(c.Policy().WakeEvery)
	c.wk.mu.Lock()
	s := c.wk.dev[d.AID]
	if s == nil {
		s = &wakeState{}
		c.wk.dev[d.AID] = s
	}
	if s.due == 0 || w.At < s.due {
		s.due = w.At
	}
	s.urgent = s.urgent || w.Urgent
	send := s.due <= t && (s.last == 0 || t >= s.last+every)
	var n int64
	if send {
		s.last, s.due, s.urgent = t, 0, false
		n = c.nextWake(d.AID)
	}
	if send {
		c.wk.out.Add(1)
	}
	c.wk.mu.Unlock()
	if send {
		go c.sendWake(d.AID, n)
	}
}

// sendWakes sends the wakes whose time has come: those a burst left for
// the end of the interval and those held for the end of quiet hours. A
// wake is dropped when the phone has meanwhile fetched what it was for,
// when the switch is off, when the device is gone, or when the phone's
// quiet hours have begun and the wake is not for a request the policy
// delivers during them.
func (c *Core) sendWakes() {
	t := now()
	pol := c.Policy()
	every := int64(pol.WakeEvery)
	type job struct {
		aid string
		n   int64
	}
	var jobs []job
	c.wk.mu.Lock()
	for aid, s := range c.wk.dev {
		if s.due == 0 || s.due > t || t < s.last+every {
			continue
		}
		urgent := s.urgent
		s.due, s.urgent = 0, false
		if !pol.PhoneWake {
			continue
		}
		d, ok, err := c.st.Device(aid)
		if err != nil || !ok || !Wakeable(d) || !c.st.PullWaiting(aid, t) {
			continue
		}
		if _, quiet := pol.QuietUntil(routing.Phone, time.Unix(t, 0).In(c.loc)); quiet && (!urgent || pol.Quiet[routing.Phone].Asks != routing.Deliver) {
			continue
		}
		s.last = t
		jobs = append(jobs, job{aid, c.nextWake(aid)})
		c.wk.out.Add(1)
	}
	c.wk.mu.Unlock()
	for _, j := range jobs {
		go c.sendWake(j.aid, j.n)
	}
}

// nextWake returns the next value of a phone's wake counter, which never
// goes back while the phone stays paired. The caller holds c.wk.mu.
func (c *Core) nextWake(aid string) int64 {
	n, _ := strconv.ParseInt(c.st.Get(wakeKey(aid)), 10, 64)
	n++
	c.st.Set(wakeKey(aid), strconv.FormatInt(n, 10))
	return n
}

func wakeKey(aid string) string { return "wake:" + aid }

// sendWake calls message.send/1 on the phone's node with the wake. The
// call is not repeated: the next message wakes the phone again, and the
// phone fetches on its own schedule in any case.
func (c *Core) sendWake(aid string, n int64) {
	defer c.wk.out.Done()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := c.node.Invoke(ctx, aid, contract.CapMessage, WakeBody(n), nil, contract.NewID("inbox-wake-")); err != nil {
		c.logf("wake %s: %v", short(aid), err)
	}
}

// forgetWakes drops the wake state of a device that left the group.
func (c *Core) forgetWakes(aid string) {
	c.wk.mu.Lock()
	delete(c.wk.dev, aid)
	c.wk.mu.Unlock()
	c.st.Delete(wakeKey(aid))
}
