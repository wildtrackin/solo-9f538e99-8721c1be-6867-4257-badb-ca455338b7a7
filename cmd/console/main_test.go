package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sheetconsole/internal/solver"
)

func newTestServer(t *testing.T) *server {
	t.Helper()
	tr, err := solver.NewTrimmer()
	if err != nil {
		t.Fatal(err)
	}
	// The 2 s production budget assumes an optimised build.  Under the race
	// detector the solver runs ~10x slower, so the test server gets a looser
	// budget; production behaviour is exercised by the non-race suite.
	budget := 2 * time.Second
	if raceEnabled {
		budget = 2 * time.Minute
	}
	return &server{tr: tr, store: &stateStore{path: t.TempDir() + "/state.json"}, budget: budget}
}

func call(t *testing.T, h http.HandlerFunc, method, body string) (int, map[string]any) {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, "/", nil)
	} else {
		r = httptest.NewRequest(method, "/", strings.NewReader(body))
	}
	w := httptest.NewRecorder()
	h(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestTrimEndpointScenarios(t *testing.T) {
	srv := newTestServer(t)
	code, res := call(t, srv.handleTrim, "POST", `{"sigma1":0.06,"sigma2":1}`)
	if res["accepted"] != false || res["code"] != "overtemp" {
		t.Fatalf("expected overtemp refusal, got %v %v", code, res)
	}
	fine := res["fine"].(map[string]any)
	if fine["peak"].(float64) < 0.58 {
		t.Fatalf("reported peak %v, want ~0.592", fine["peak"])
	}
	code, res = call(t, srv.handleTrim, "POST", `{"sigma1":0.12,"sigma2":0.8}`)
	if res["accepted"] != true || code != http.StatusOK {
		t.Fatalf("expected acceptance, got %v %v", code, res)
	}
}

func TestChaseEndpointScenarios(t *testing.T) {
	srv := newTestServer(t)
	call(t, srv.handleTrim, "POST", `{"sigma1":0.12,"sigma2":0.8}`)

	code, res := call(t, srv.handleChase, "POST", `{"targetR":1.75}`)
	if res["accepted"] != true {
		t.Fatalf("expected chase acceptance, got %v %v", code, res)
	}
	fine := res["fine"].(map[string]any)
	if d := fine["r"].(float64) - 1.75; d > 1e-5 || d < -1e-5 {
		t.Fatalf("chase R = %v, want 1.75", fine["r"])
	}

	code, res = call(t, srv.handleChase, "POST", `{"targetR":2.0}`)
	if res["accepted"] != false || res["code"] != "overtemp" {
		t.Fatalf("expected overtemp refusal, got %v %v", code, res)
	}
	if res["fine"].(map[string]any)["peak"].(float64) < 0.52 {
		t.Fatalf("expected reported peak near 0.532, got %v", res["fine"])
	}
}

func TestBadInput(t *testing.T) {
	srv := newTestServer(t)
	cases := []struct {
		body      string
		accepted  bool
		code      string
		stateSame bool
	}{
		{`{"sigma1":0.04,"sigma2":0.8}`, false, "bounds", true},
		{`{"sigma1":"x","sigma2":0.8}`, false, "bad_input", true},
		{`{"sigma1":0.5,"sigma2":0.5,"extra":1}`, false, "bad_input", true},
		// the fresh sheet is at sigma=1, so 0.8 is a legitimate thinning
		{`{"sigma1":0.8,"sigma2":0.8}`, true, "ok", false},
	}
	for _, c := range cases {
		code, res := call(t, srv.handleTrim, "POST", c.body)
		if res["accepted"] != c.accepted || res["code"] != c.code {
			t.Errorf("body %s: got %d %v, want code %q", c.body, code, res, c.code)
		}
		if code != http.StatusOK && c.accepted {
			t.Errorf("body %s: accepted with HTTP %d", c.body, code)
		}
		if c.stateSame {
			st, _ := res["state"].(map[string]any)
			if st != nil && (st["sigma1"].(float64) != 1 || st["sigma2"].(float64) != 1) {
				t.Errorf("body %s changed state: %v", c.body, st)
			}
		}
	}
	if _, res := call(t, srv.handleChase, "POST", `{"targetR":0}`); res["code"] != "bad_input" {
		t.Errorf("zero target should be bad_input, got %v", res)
	}
}

func TestPersistenceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store := &stateStore{path: dir + "/state.json"}
	tr, _ := solver.NewTrimmer()
	srv := &server{tr: tr, store: store, budget: 2 * time.Second}
	call(t, srv.handleTrim, "POST", `{"sigma1":0.12,"sigma2":0.8}`)

	s1, s2, ok := store.load()
	if !ok || s1 != 0.12 || s2 != 0.8 {
		t.Fatalf("persisted (%v,%v,%v), want (0.12,0.8,true)", s1, s2, ok)
	}
	tr2, _ := solver.NewTrimmer()
	if !tr2.SetState(s1, s2) {
		t.Fatal("restore rejected")
	}
	if a, b := tr2.Sigma(); a != 0.12 || b != 0.8 {
		t.Fatalf("restored (%v,%v)", a, b)
	}
}

func TestMethodGuards(t *testing.T) {
	srv := newTestServer(t)
	for _, h := range []http.HandlerFunc{srv.handleTrim, srv.handleChase, srv.handleReset} {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest("GET", "/", nil))
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET should be rejected, got %d", w.Code)
		}
	}
}
