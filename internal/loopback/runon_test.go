package loopback

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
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
		w.WriteHeader(http.StatusInternalServerError)
	})
	return mux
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
