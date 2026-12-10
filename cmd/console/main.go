// Command console serves the resistive-sheet trim console.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"sheetconsole/internal/solver"
	"sheetconsole/web"
)

// stateStore persists the committed band conductivities so accepted trims
// survive a restart.
type stateStore struct {
	path string
	mu   sync.Mutex
}

type persistedState struct {
	Sigma1 float64 `json:"sigma1"`
	Sigma2 float64 `json:"sigma2"`
	Saved  string  `json:"saved"`
}

func (s *stateStore) load() (s1, s2 float64, ok bool) {
	b, err := os.ReadFile(s.path)
	if err != nil {
		return 0, 0, false
	}
	var p persistedState
	if err := json.Unmarshal(b, &p); err != nil {
		return 0, 0, false
	}
	return p.Sigma1, p.Sigma2, true
}

func (s *stateStore) save(s1, s2 float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(persistedState{s1, s2, time.Now().UTC().Format(time.RFC3339)})
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// server wires the solver to HTTP.
type server struct {
	tr     *solver.Trimmer
	store  *stateStore
	budget time.Duration // evaluation budget per request
	busy   int32
	mu     sync.Mutex // serialises solver access; the engine is stateful

	fieldMu    sync.Mutex
	fieldCTag  int64
	fieldCache []byte
	fieldEpoch int64
}

type sampleJSON struct {
	Sigma1    float64 `json:"sigma1"`
	Sigma2    float64 `json:"sigma2"`
	R         float64 `json:"r"`
	Peak      float64 `json:"peak"`
	PeakX     float64 `json:"peakX"`
	PeakY     float64 `json:"peakY"`
	EnergyErr float64 `json:"energyErr"`
}

type resultJSON struct {
	Accepted  bool       `json:"accepted"`
	Code      string     `json:"code"`
	Message   string     `json:"message"`
	Coarse    sampleJSON `json:"coarse"`
	Fine      sampleJSON `json:"fine"`
	MaxR      float64    `json:"maxR,omitempty"`
	ElapsedMS float64    `json:"elapsedMs"`
	State     stateJSON  `json:"state"`
}

type stateJSON struct {
	Sigma1 float64 `json:"sigma1"`
	Sigma2 float64 `json:"sigma2"`
}

func toJSON(s solver.Sample) sampleJSON {
	return sampleJSON{s.Sigma1, s.Sigma2, s.R, s.Peak, s.PeakX, s.PeakY, s.EnergyErr}
}

func (srv *server) result(r solver.Result) resultJSON {
	s1, s2 := srv.tr.Sigma()
	return resultJSON{
		Accepted:  r.OK,
		Code:      r.Code,
		Message:   r.Message,
		Coarse:    toJSON(r.Coarse),
		Fine:      toJSON(r.Fine),
		MaxR:      r.MaxR,
		ElapsedMS: r.Elapsed * 1000,
		State:     stateJSON{s1, s2},
	}
}

// withEngine serialises access to the stateful engine.  The engine itself
// enforces the wall-clock budget at every search step, so an over-budget run
// aborts before committing and leaves the committed state untouched.
func (srv *server) withEngine(w http.ResponseWriter, budget time.Duration, fn func(deadline time.Time) solver.Result) {
	srv.mu.Lock()
	s1, s2 := srv.tr.Sigma()
	srv.mu.Unlock()
	fallback := resultJSON{
		Code: "rejected", Message: "request rejected; state unchanged",
		Fine:   sampleJSON{Sigma1: s1, Sigma2: s2},
		Coarse: sampleJSON{Sigma1: s1, Sigma2: s2},
		State:  stateJSON{s1, s2},
	}
	if !atomic.CompareAndSwapInt32(&srv.busy, 0, 1) {
		fallback.Code, fallback.Message = "busy", "another evaluation is running"
		writeJSON(w, http.StatusTooManyRequests, fallback)
		return
	}
	defer atomic.StoreInt32(&srv.busy, 0)

	srv.mu.Lock()
	defer srv.mu.Unlock()

	deadline := time.Now().Add(budget)
	r := fn(deadline)
	if r.OK {
		if err := srv.store.save(r.Fine.Sigma1, r.Fine.Sigma2); err != nil {
			log.Printf("persist state: %v", err)
		}
		srv.fieldMu.Lock()
		srv.fieldEpoch++
		srv.fieldCache = nil
		srv.fieldMu.Unlock()
	}
	status := http.StatusOK
	switch r.Code {
	case "timeout":
		status = http.StatusGatewayTimeout
	case "bad_input":
		status = http.StatusBadRequest
	}
	out := srv.result(r)
	// Early rejections (bounds, bad input) carry no evaluated samples; fill
	// them with the committed state so the console always has a coherent
	// picture of the sheet that was kept.
	if out.Fine.Sigma1 == 0 {
		out.Fine = fallback.Fine
	}
	if out.Coarse.Sigma1 == 0 {
		out.Coarse = fallback.Coarse
	}
	writeJSON(w, status, out)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func decode(r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(nil, r.Body, 1<<16)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func (srv *server) handleState(w http.ResponseWriter, r *http.Request) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	s1, s2 := srv.tr.Sigma()
	// Report both grids for the committed state without mutating it.
	ce := srv.tr.GridEval(32, s1, s2)
	fe := srv.tr.GridEval(64, s1, s2)
	writeJSON(w, http.StatusOK, map[string]any{
		"state":  stateJSON{s1, s2},
		"coarse": toJSON(ce),
		"fine":   toJSON(fe),
		"maxR":   srv.tr.MaxR(),
		"limits": map[string]any{"sigmaMin": solver.SigMin, "peakMax": solver.PeakMax,
			"budgetMs": srv.budget.Milliseconds(), "memoryMiB": 64},
	})
}

type trimReq struct {
	Sigma1 float64 `json:"sigma1"`
	Sigma2 float64 `json:"sigma2"`
}

func (srv *server) handleTrim(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req trimReq
	if err := decode(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"accepted": false, "code": "bad_input", "message": err.Error(),
		})
		return
	}
	srv.withEngine(w, srv.budget, func(dl time.Time) solver.Result { return srv.tr.TrimDeadline(req.Sigma1, req.Sigma2, dl) })
}

type chaseReq struct {
	TargetR float64 `json:"targetR"`
}

func (srv *server) handleChase(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req chaseReq
	if err := decode(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"accepted": false, "code": "bad_input", "message": err.Error(),
		})
		return
	}
	if req.TargetR <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"accepted": false, "code": "bad_input", "message": "target R must be positive",
		})
		return
	}
	srv.withEngine(w, srv.budget, func(dl time.Time) solver.Result { return srv.tr.ChaseDeadline(req.TargetR, dl) })
}

func (srv *server) handleReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	srv.withEngine(w, srv.budget, func(_ time.Time) solver.Result { return srv.tr.Reset() })
}

// handleField returns the sigma / phi / T arrays for the committed state at
// the requested grid (32 or 64).  Rejected (uncommitted) states are never
// shown; the console reruns only on acceptance.
func (srv *server) handleField(w http.ResponseWriter, r *http.Request) {
	grid := 64
	if r.URL.Query().Get("grid") == "32" {
		grid = 32
	}
	srv.mu.Lock()
	s1, s2 := srv.tr.Sigma()
	epoch := srv.fieldEpoch
	srv.mu.Unlock()

	srv.fieldMu.Lock()
	cacheKey := int64(grid)*1e9 + epoch
	if srv.fieldCache != nil && srv.fieldCTag == cacheKey {
		buf := srv.fieldCache
		srv.fieldMu.Unlock()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(buf)
		return
	}
	srv.fieldMu.Unlock()

	srv.mu.Lock()
	f := srv.tr.GridField(grid, s1, s2)
	srv.mu.Unlock()

	sample := map[string]any{
		"grid": grid, "sigma1": s1, "sigma2": s2,
		"R": f.R, "peak": f.Peak, "energyErr": f.EnergyErr,
		"sigma": f.Sigma, "phi": f.Phi, "T": f.T,
	}
	buf, err := json.Marshal(sample)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	srv.fieldMu.Lock()
	srv.fieldCTag = cacheKey
	srv.fieldCache = buf
	srv.fieldMu.Unlock()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf)
}

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	statePath := flag.String("state", envOr("STATE_FILE", "/data/state.json"), "persistence file")
	flag.Parse()

	tr, err := solver.NewTrimmer()
	if err != nil {
		log.Fatalf("init solver: %v", err)
	}
	store := &stateStore{path: *statePath}
	if s1, s2, ok := store.load(); ok {
		if tr.SetState(s1, s2) {
			log.Printf("restored state sigma=(%.6f, %.6f)", s1, s2)
		} else {
			log.Printf("ignoring invalid persisted state (%v, %v)", s1, s2)
		}
	}
	srv := &server{tr: tr, store: store, budget: 2 * time.Second}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("/api/state", srv.handleState)
	mux.HandleFunc("/api/trim", srv.handleTrim)
	mux.HandleFunc("/api/chase", srv.handleChase)
	mux.HandleFunc("/api/reset", srv.handleReset)
	mux.HandleFunc("/api/field", srv.handleField)
	mux.Handle("/", http.FileServer(http.FS(web.FS)))

	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           logRequests(mux),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		log.Printf("trim console listening on %s", *addr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("serve: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func logRequests(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t0 := time.Now()
		h.ServeHTTP(w, r)
		if r.URL.Path != "/api/health" {
			log.Printf("%s %s %.1fms", r.Method, r.URL.Path, float64(time.Since(t0).Microseconds())/1000)
		}
	})
}
