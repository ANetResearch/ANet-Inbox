// Package service is the Inbox's backend for the anet daemon's service
// module: the daemon calls message.send/1, inbox.pair/1 and inbox.query/1 here, over a Unix
// socket, with a bearer token that only the daemon holds and the caller's
// AID that the daemon verified (X-ANet-Caller).
package service

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
)

// Routes on the service socket, one per capability.
const (
	RouteMessage = "/v1/cap/message.send/1"
	RoutePair    = "/v1/cap/inbox.pair/1"
	RouteQuery   = "/v1/cap/inbox.query/1"
)

const maxBody = 4 << 20 // a call with a voice file (base64) stays well below this

// Handler serves the daemon's calls.
func Handler(c *core.Core, token func() string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+RouteMessage, func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r, token()) {
			refuse(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		args, files, err := readCall(r)
		if err != nil {
			refuse(w, http.StatusBadRequest, "bad_args")
			return
		}
		var m contract.Message
		if err := json.Unmarshal(args, &m); err != nil {
			refuse(w, http.StatusBadRequest, "bad_args")
			return
		}
		ack, err := c.Receive(r.Header.Get("X-ANet-Caller"), m, files)
		if err != nil {
			refuse(w, http.StatusBadRequest, code(err))
			return
		}
		answer(w, ack)
	})
	mux.HandleFunc("POST "+RoutePair, func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r, token()) {
			refuse(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		args, _, err := readCall(r)
		if err != nil {
			refuse(w, http.StatusBadRequest, "bad_args")
			return
		}
		var p contract.PairArgs
		if err := json.Unmarshal(args, &p); err != nil {
			refuse(w, http.StatusBadRequest, "bad_args")
			return
		}
		reply, err := c.Pair(r.Header.Get("X-ANet-Caller"), p)
		if err != nil {
			refuse(w, http.StatusForbidden, code(err))
			return
		}
		answer(w, reply)
	})
	mux.HandleFunc("POST "+RouteQuery, func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r, token()) {
			refuse(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		args, _, err := readCall(r)
		if err != nil {
			refuse(w, http.StatusBadRequest, "bad_args")
			return
		}
		var q core.QueryArgs
		if err := json.Unmarshal(args, &q); err != nil {
			refuse(w, http.StatusBadRequest, "bad_args")
			return
		}
		out, err := c.QueryCtx(r.Context(), r.Header.Get("X-ANet-Caller"), q)
		if err != nil {
			refuse(w, http.StatusForbidden, code(err))
			return
		}
		answer(w, out)
	})
	return mux
}

func authorized(r *http.Request, token string) bool {
	got := r.Header.Get("Authorization")
	want := "Bearer " + token
	return token != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// readCall returns the arguments of a call and its files. A call without
// files is the argument object itself; a call with files is
// {"args": {...}, "files": [{"name", "mime", "data_b64"}]}.
func readCall(r *http.Request) (json.RawMessage, []core.IncomingFile, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(raw) > maxBody {
		return nil, nil, errors.New("body too large")
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, nil, err
	}
	argsRaw, hasArgs := probe["args"]
	filesRaw, hasFiles := probe["files"]
	_, hasID := probe["id"]
	if !hasArgs || !hasFiles || hasID {
		return raw, nil, nil
	}
	var fs []struct {
		Name string `json:"name"`
		Mime string `json:"mime"`
		Data string `json:"data_b64"`
	}
	if err := json.Unmarshal(filesRaw, &fs); err != nil {
		return nil, nil, err
	}
	var files []core.IncomingFile
	for _, f := range fs {
		data, err := base64.StdEncoding.DecodeString(f.Data)
		if err != nil {
			return nil, nil, err
		}
		files = append(files, core.IncomingFile{Name: f.Name, Mime: f.Mime, Data: data})
	}
	return argsRaw, files, nil
}

func code(err error) string {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce.Code
	}
	var e *core.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return "backend_failed"
}

func answer(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// refuse answers with a status and {"error": code}; the daemon passes the
// code on to the caller word for word (1–30 characters of [a-z0-9_]).
func refuse(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": code})
}
