package loopback

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/localapi"
	"github.com/ANetResearch/ANet-Inbox/internal/service"
)

var oldAID = aid('o') // an Inbox of contract 1.2 the Mac joined

// fakeInbox12 answers as an Inbox of contract 1.2: hello with its
// contract, and the query projects as an operation it does not know.
func fakeInbox12() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+service.RouteQuery, func(w http.ResponseWriter, r *http.Request) {
		var q contract.Query
		json.NewDecoder(r.Body).Decode(&q)
		w.Header().Set("Content-Type", "application/json")
		if q.Op == "hello" {
			json.NewEncoder(w).Encode(map[string]any{"inbox": map[string]any{"aid": oldAID, "name": "Old", "version": "0.3.2",
				"contract": "1.2", "features": []string{"ask", "result", "status", "task", "session", "transcript", "resume"}}, "time": time.Now().Unix()})
			return
		}
		w.WriteHeader(http.StatusUnprocessableEntity)
		json.NewEncoder(w).Encode(map[string]string{"error": "bad_op", "message": "unknown op"})
	})
	mux.HandleFunc("POST "+service.RouteMessage, func(w http.ResponseWriter, r *http.Request) {
		// Contract 1.2 does not know task.op "new".
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		json.NewEncoder(w).Encode(map[string]string{"error": "bad_task", "message": "unknown task op"})
	})
	return mux
}

// runOnPair makes two of the owner's computers: the Mac (L) joined the
// Server (R), and R has ANet One registered with one recent project.
func runOnPair(t *testing.T, ctx context.Context) (*network, *inbox, *inbox) {
	t.Helper()
	n := &network{endpoints: map[string]endpoint{}, received: map[string][]json.RawMessage{}}
	local := newInbox(t, ctx, n, localAID, "Mac")
	remote := newInbox(t, ctx, n, remoteAID, "Server")
	remote.core.Writer = true
	join(t, ctx, remote.core, local.core)
	R := remote.core
	R.OneRegister(core.OneHello{Version: "4.11.0"})
	if err := R.SetOneProjects(core.OneProjects{Projects: []core.OneProject{
		{ID: "p-web", Name: "Website", Opened: time.Now().Unix() - 3600},
		{ID: "p-tasks", Name: "ANet Tasks", Tasks: true},
	}}); err != nil {
		t.Fatal(err)
	}
	return n, local, remote
}

// join makes member join the device group of host.
func join(t *testing.T, ctx context.Context, host, member *core.Core) {
	t.Helper()
	pt, err := host.OpenPair(3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := member.JoinUpstream(ctx, pt.String()); err != nil {
		t.Fatal(err)
	}
}

// TestRunOnTwoWay: two computers that each joined the other's Inbox start
// work on each other; each is then both an upstream and a desktop of the
// other.
func TestRunOnTwoWay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, local, remote := runOnPair(t, ctx)
	L, R := local.core, remote.core
	// R has not joined L: R does not reach L this way, and is told how.
	if _, err := R.ComputerProjects(ctx, "Mac"); errCode(err) != "not_supported" || !strings.Contains(err.Error(), "Add a computer") {
		t.Fatalf("R to L before joining: %v", err)
	}
	L.Writer = true
	join(t, ctx, L, R)
	L.OneRegister(core.OneHello{Version: "4.11.0"})
	if err := L.SetOneProjects(core.OneProjects{Projects: []core.OneProject{{ID: "p-card", Name: "Card", Opened: time.Now().Unix() - 60}}}); err != nil {
		t.Fatal(err)
	}

	// L to R: the projects, and a task in one of them.
	ps, err := L.ComputerProjects(ctx, "Server")
	if err != nil || !slices.Contains(ps.Features, contract.FeatStart) || len(ps.Projects) != 2 {
		t.Fatalf("L reads R %+v %v", ps, err)
	}
	st, err := L.StartOnComputer(ctx, core.ComputerTaskRequest{Computer: "Server", Text: "Fix the link", Project: "p-web"})
	if err != nil || st.State != "accepted" {
		t.Fatalf("L starts on R %+v %v", st, err)
	}
	if w, ok, _ := R.NextWork(ctx, time.Second); !ok || w.ID != st.ID || w.Project != "p-web" || w.From != "Mac" {
		t.Fatalf("work on R %+v", w)
	}
	if err := R.TaskStatus(st.ID, contract.Status{State: "running", Step: "Reading"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "L follows the task on R", func() bool {
		rt, ok, _ := L.Store().RemoteTask(remoteAID, st.ID)
		return ok && rt.State == "running"
	})

	// R to L, the other direction.
	ps, err = R.ComputerProjects(ctx, "Mac")
	if err != nil || len(ps.Projects) != 1 || ps.Projects[0].ID != "p-card" {
		t.Fatalf("R reads L %+v %v", ps, err)
	}
	st, err = R.StartOnComputer(ctx, core.ComputerTaskRequest{Computer: localAID, Text: "Flash the card", Project: "p-card", Title: "Flash"})
	if err != nil || st.State != "accepted" {
		t.Fatalf("R starts on L %+v %v", st, err)
	}
	if w, ok, _ := L.NextWork(ctx, time.Second); !ok || w.ID != st.ID || w.Project != "p-card" || w.Title != "Flash" || w.From != "Server" {
		t.Fatalf("work on L %+v", w)
	}
	st, err = R.StartOnComputer(ctx, core.ComputerTaskRequest{Computer: "Mac", Text: "x", Project: "p-web"})
	if err != nil || st.State != "refused" || st.Reason != contract.ReasonUnknownProject || st.Message != "The project is not available on Mac." {
		t.Fatalf("unknown project on L %+v %v", st, err)
	}
}

// slowStart holds the first start (task.op "new") that reaches h until
// release is closed, as a computer that answers after the caller's budget.
func slowStart(h http.Handler, release <-chan struct{}) http.Handler {
	var once sync.Once
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == service.RouteMessage && strings.Contains(string(body), `"op":"new"`) {
			once.Do(func() { <-release })
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		h.ServeHTTP(w, r)
	})
}

// TestRunOnSlow: the other computer answers after the budget; the start is
// queued, delivered again by the outbox, and the task starts there once.
// A caller that has left gets nothing sent.
func TestRunOnSlow(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n, local, remote := runOnPair(t, ctx)
	L, R := local.core, remote.core
	L.RunOnBudget = 500 * time.Millisecond
	release := make(chan struct{})
	n.mu.Lock()
	ep := n.endpoints[remoteAID]
	n.endpoints[remoteAID] = endpoint{slowStart(ep.handler, release), ep.token}
	n.mu.Unlock()

	st, err := L.StartOnComputer(ctx, core.ComputerTaskRequest{Computer: "Server", Text: "Fix the link", Project: "p-web"})
	close(release)
	if err != nil || st.State != "queued" || strings.Contains(st.Message, "a2a") {
		t.Fatalf("start %+v %v", st, err)
	}
	eventually(t, "the outbox delivers the start", func() bool {
		r, ok, _ := L.Store().Remote(remoteAID, st.ID)
		return ok && r.State == "delivered"
	})
	if w, ok, _ := R.NextWork(ctx, time.Second); !ok || w.ID != st.ID {
		t.Fatalf("work on R %+v", w)
	}
	if w, ok, _ := R.NextWork(ctx, 300*time.Millisecond); ok {
		t.Fatalf("a second task on R %+v", w)
	}
	if err := R.TaskStatus(st.ID, contract.Status{State: "running", Step: "Reading the page"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the mirror follows R", func() bool {
		rt, ok, _ := L.Store().RemoteTask(remoteAID, st.ID)
		return ok && rt.State == "running"
	})
	// Repeated with the id it got: the same task, accepted.
	if again, err := L.StartOnComputer(ctx, core.ComputerTaskRequest{ID: st.ID, Computer: "Server", Text: "Fix the link", Project: "p-web"}); err != nil || again.State != "accepted" || again.ID != st.ID {
		t.Fatalf("repeated %+v %v", again, err)
	}

	before := len(n.bodies(remoteAID))
	gone, stop := context.WithCancel(ctx)
	stop()
	if _, err := L.StartOnComputer(gone, core.ComputerTaskRequest{Computer: "Server", Text: "Deploy"}); errCode(err) != "cancelled" {
		t.Fatalf("cancelled: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if len(n.bodies(remoteAID)) != before {
		t.Fatal("a cancelled start was sent")
	}
}

// TestRunOnDowngrade: what a computer declared is asked again after an
// hour on the start path; a computer replaced by an Inbox of 1.2 within
// the hour refuses a start with bad_task, and its declaration is dropped.
func TestRunOnDowngrade(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n, local, _ := runOnPair(t, ctx)
	L := local.core
	key := "upstream-inbox:" + remoteAID
	info := func() core.UpstreamInfo {
		var u core.UpstreamInfo
		json.Unmarshal([]byte(L.Store().Get(key)), &u)
		return u
	}
	age := func(seconds int64) {
		u := info()
		u.At -= seconds
		b, _ := json.Marshal(u)
		L.Store().Set(key, string(b))
	}
	// An hour later a start asks again with hello first.
	age(3601)
	old := info().At
	if st, err := L.StartOnComputer(ctx, core.ComputerTaskRequest{Computer: "Server", Text: "Build"}); err != nil || st.State != "accepted" {
		t.Fatalf("start after an hour %+v %v", st, err)
	}
	if info().At <= old || info().Contract != "1.3" {
		t.Fatalf("not asked again %+v", info())
	}

	// Within the hour the Server runs an Inbox of 1.2.
	n.add(remoteAID, fakeInbox12(), secret())
	st, err := L.StartOnComputer(ctx, core.ComputerTaskRequest{Computer: "Server", Text: "Build"})
	if err != nil || st.State != "refused" || st.Reason != "bad_task" {
		t.Fatalf("start on the downgraded computer %+v %v", st, err)
	}
	if rt, _, _ := L.Store().RemoteTask(remoteAID, st.ID); rt.State != "failed" || strings.Contains(rt.Result, "bad_task") {
		t.Fatalf("mirror %+v", rt)
	}
	if L.Store().Get(key) != "" {
		t.Fatal("the declaration was kept")
	}
	sent := len(n.bodies(remoteAID))
	if _, err := L.StartOnComputer(ctx, core.ComputerTaskRequest{Computer: "Server", Text: "Build"}); errCode(err) != "not_supported" {
		t.Fatalf("after hello: %v", err)
	}
	if len(n.bodies(remoteAID)) != sent {
		t.Fatal("sent after the downgrade was known")
	}
	// The projects path: a fresh declaration of 1.3, then bad_op.
	b, _ := json.Marshal(core.UpstreamInfo{Contract: "1.3", Features: []string{contract.FeatStart}, At: time.Now().Unix()})
	L.Store().Set(key, string(b))
	if _, err := L.ComputerProjects(ctx, "Server"); errCode(err) != "not_supported" {
		t.Fatalf("projects on the downgraded computer: %v", err)
	}
	if L.Store().Get(key) != "" {
		t.Fatal("the declaration was kept after bad_op")
	}
}

// TestRunOn runs Run on between two of the owner's computers through the
// local interface of the Mac, as ANet One calls it: the Mac (L) joined the
// Server (R); L reads R's projects, answered by R from its registration of
// ANet One, and starts tasks there; R refuses a project it does not list.
// R cannot start work on L this way (L joined R), and an Inbox of 1.2
// answers not_supported.
func TestRunOn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n := &network{endpoints: map[string]endpoint{}, received: map[string][]json.RawMessage{}}
	local := newInbox(t, ctx, n, localAID, "Mac")
	remote := newInbox(t, ctx, n, remoteAID, "Server")
	L, R := local.core, remote.core
	R.Writer = true
	pt, err := R.OpenPair(3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := L.JoinUpstream(ctx, pt.String()); err != nil {
		t.Fatal(err)
	}
	api := localapi.NewClient(serveLocal(t, L).LocalSocket())
	apiCode := func(err error) string {
		var e *localapi.APIError
		if errors.As(err, &e) {
			return e.Code
		}
		return ""
	}

	// R without ANet One: no projects; the Inbox's agents take new tasks.
	var ps core.ComputerProjects
	if err := api.Do(ctx, "POST", "/v1/computers/projects", map[string]string{"computer": "Server"}, &ps); err != nil {
		t.Fatal(err)
	}
	if ps.Computer.AID != remoteAID || ps.Contract != "1.3" || !slices.Contains(ps.Features, contract.FeatStart) || ps.App != "" || len(ps.Projects) != 0 {
		t.Fatalf("projects without ANet One %+v", ps)
	}

	// R with ANet One: its 30-day list and the folder ANet Tasks.
	R.OneRegister(core.OneHello{Version: "4.11.0"})
	if err := R.SetOneProjects(core.OneProjects{Projects: []core.OneProject{
		{ID: "p-web", Name: "Website", Opened: time.Now().Unix() - 3600},
		{ID: "p-old", Name: "Archive", Opened: time.Now().Unix() - 40*86400},
		{ID: "p-tasks", Name: "ANet Tasks", Tasks: true},
	}, Roles: []contract.Role{{ID: "writer", Name: "Writer"}}}); err != nil {
		t.Fatal(err)
	}
	if err := api.Do(ctx, "POST", "/v1/computers/projects", map[string]string{"computer": remoteAID}, &ps); err != nil {
		t.Fatal(err)
	}
	if ps.App != contract.AppANetOne || len(ps.Projects) != 2 || ps.Projects[0].ID != "p-tasks" || ps.Projects[1].ID != "p-web" || len(ps.Roles) != 1 {
		t.Fatalf("projects %+v", ps)
	}

	// A task in a project, with a title: R accepts it and ANet One takes it.
	var st core.ComputerTask
	if err := api.Do(ctx, "POST", "/v1/computers/tasks", map[string]string{"computer": "Server", "text": "Fix the broken link on the home page",
		"project": "p-web", "title": "Broken link"}, &st); err != nil {
		t.Fatal(err)
	}
	if st.State != "accepted" || st.ID == "" || st.Computer.Name != "Server" {
		t.Fatalf("start %+v", st)
	}
	w, ok, err := R.NextWork(ctx, time.Second)
	if err != nil || !ok || w.ID != st.ID || w.Project != "p-web" || w.Title != "Broken link" || w.Text != "Fix the broken link on the home page" || w.From != "Mac" {
		t.Fatalf("work on R %+v %v %v", w, ok, err)
	}
	ts, err := L.UpstreamTasks(remoteAID, "open", 0, 0)
	if err != nil || len(ts) != 1 || ts[0].ID != st.ID || ts[0].Title != "Broken link" || ts[0].State != "queued" {
		t.Fatalf("L's tasks of R %+v %v", ts, err)
	}
	// R reports on the task; L follows it as any task of R.
	if err := R.TaskStatus(st.ID, contract.Status{State: "running", Step: "Reading the page"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "L sees the task running", func() bool {
		rt, ok, _ := L.Store().RemoteTask(remoteAID, st.ID)
		return ok && rt.State == "running"
	})

	// A project R does not list (not opened within 30 days): refused.
	if err := api.Do(ctx, "POST", "/v1/computers/tasks", map[string]string{"computer": "Server", "text": "Clean up", "project": "p-old"}, &st); err != nil {
		t.Fatal(err)
	}
	if st.State != "refused" || st.Reason != contract.ReasonUnknownProject {
		t.Fatalf("unknown project %+v", st)
	}
	if rt, _, _ := L.Store().RemoteTask(remoteAID, st.ID); rt.State != "failed" {
		t.Fatalf("refused task on L %+v", rt)
	}
	if _, ok, _ := R.Store().Task(st.ID); ok {
		t.Fatal("R kept a refused task")
	}
	// A role R does not list: refused.
	if err := api.Do(ctx, "POST", "/v1/computers/tasks", map[string]string{"computer": "Server", "text": "Write", "role": "lawyer"}, &st); err != nil || st.Reason != contract.ReasonUnknownRole {
		t.Fatalf("unknown role %+v %v", st, err)
	}
	// Without a project: the folder ANet Tasks, the title from the text.
	if err := api.Do(ctx, "POST", "/v1/computers/tasks", map[string]string{"computer": "Server", "text": "Summarise the notes\nof the week"}, &st); err != nil || st.State != "accepted" {
		t.Fatalf("without a project %+v %v", st, err)
	}
	if w, ok, _ := R.NextWork(ctx, time.Second); !ok || w.Project != "" || w.Title != "Summarise the notes" {
		t.Fatalf("work without a project %+v", w)
	}

	// Refusals made on L: an empty text, an unknown computer.
	if err := api.Do(ctx, "POST", "/v1/computers/tasks", map[string]string{"computer": "Server", "text": " "}, nil); apiCode(err) != "bad_text" {
		t.Fatalf("empty text: %v", err)
	}
	if err := api.Do(ctx, "POST", "/v1/computers/projects", map[string]string{"computer": "Nowhere"}, nil); apiCode(err) != "unknown_computer" {
		t.Fatalf("unknown computer: %v", err)
	}

	// The other way round: L joined R, so R does not start work on L.
	if _, err := R.ComputerProjects(ctx, "Mac"); errCode(err) != "not_supported" {
		t.Fatalf("R to L: %v", err)
	}

	// An Inbox of contract 1.2: not supported, and nothing is sent.
	n.add(oldAID, fakeInbox12(), secret())
	if err := L.AddUpstream(oldAID, "Old", false); err != nil {
		t.Fatal(err)
	}
	if err := api.Do(ctx, "POST", "/v1/computers/projects", map[string]string{"computer": "Old"}, nil); apiCode(err) != "not_supported" {
		t.Fatalf("projects of 1.2: %v", err)
	}
	if err := api.Do(ctx, "POST", "/v1/computers/tasks", map[string]string{"computer": "Old", "text": "Build"}, nil); apiCode(err) != "not_supported" {
		t.Fatalf("start on 1.2: %v", err)
	}
	if len(n.bodies(oldAID)) != 0 {
		t.Fatal("a message was sent to the Inbox of 1.2")
	}
}
