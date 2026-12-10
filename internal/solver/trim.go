package solver

import (
	"math"
	"sync"
	"time"
)

// Physical limits from the specification.
const (
	SigMin  = 0.05 // band conductivity floor
	PeakMax = 0.5  // fine-grid peak-temperature ceiling
)

// Result enumerates command outcomes.
type Result struct {
	OK      bool
	Code    string // "ok", "bounds", "no_solution", "overtemp", "bad_input"
	Message string
	Coarse  Sample  // 32x32 reference values
	Fine    Sample  // 64x64 values (these gate acceptance)
	MaxR    float64 // largest reachable fine-grid R (chases only)
	Elapsed float64 // wall time spent, seconds
}

// Sample is a public snapshot of an evaluated state.
type Sample struct {
	Sigma1, Sigma2 float64
	R, Peak        float64
	EnergyErr      float64
	PeakX, PeakY   float64
}

// Trimmer owns the persistent sheet state and the two grid resolutions.
//
// State model:
//   - both bands start at sigma = 1;
//   - a trim reduces either band, never below 0.05 and never above its present
//     value (conductivity may only be thinned);
//   - only trims whose FINE-grid peak <= 0.5 are committed; coarse (32x32)
//     values are reported for reference but gate nothing.
type Trimmer struct {
	g32, g64 *Grid
	s1, s2   float64

	// gridMu serialises use of the grids' scratch buffers.  The command path
	// (Trim/Chase/Reset) is already serialised by the caller; this lock additionally
	// protects the read-only helpers used by the field endpoint and the poller.
	gridMu sync.Mutex
}

// NewTrimmer builds the console in its initial state (both bands at 1).
func NewTrimmer() (*Trimmer, error) {
	g32, err := NewGrid(32)
	if err != nil {
		return nil, err
	}
	g64, err := NewGrid(64)
	if err != nil {
		return nil, err
	}
	return &Trimmer{g32: g32, g64: g64, s1: 1, s2: 1}, nil
}

// SetState restores a persisted state (used at startup).
func (t *Trimmer) SetState(s1, s2 float64) bool {
	if !finite(s1) || !finite(s2) || s1 < SigMin || s2 < SigMin || s1 > 1 || s2 > 1 {
		return false
	}
	t.s1, t.s2 = s1, s2
	return true
}

// Sigma returns the committed band conductivities.
func (t *Trimmer) Sigma() (float64, float64) { return t.s1, t.s2 }

// Reset restores both bands to sigma = 1.
func (t *Trimmer) Reset() Result {
	start := time.Now()
	t.s1, t.s2 = 1, 1
	ce := t.g32.Eval(1, 1, false)
	fe := t.g64.Eval(1, 1, false)
	return Result{
		OK: true, Code: "ok", Message: "reset to sigma = 1",
		Coarse:  Sample{1, 1, ce.R, ce.Peak, ce.EnergyErr, ce.PeakX, ce.PeakY},
		Fine:    Sample{1, 1, fe.R, fe.Peak, fe.EnergyErr, fe.PeakX, fe.PeakY},
		Elapsed: time.Since(start).Seconds(),
	}
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func sampleOf(s1, s2 float64, e *Eval) Sample {
	return Sample{s1, s2, e.R, e.Peak, e.EnergyErr, e.PeakX, e.PeakY}
}

// Trim requests band conductivities (s1,s2), each in [0.05, present value].
// The request is rejected when out of bounds, when either solve fails, or when
// the fine-grid peak exceeds 0.5.  Rejections leave the committed state
// untouched and report the evaluated values.
func (t *Trimmer) Trim(s1, s2 float64) Result {
	return t.TrimDeadline(s1, s2, time.Time{})
}

// TrimDeadline is Trim with a wall-clock deadline.  A zero deadline means
// "no limit".  The check happens before the fine-grid commit step, so a
// timed-out request never changes state.
func (t *Trimmer) TrimDeadline(s1, s2 float64, deadline time.Time) Result {
	start := time.Now()
	if !finite(s1) || !finite(s2) {
		return Result{Code: "bad_input", Message: "conductivity must be a finite number"}
	}
	if s1 < SigMin-1e-12 || s2 < SigMin-1e-12 {
		return Result{Code: "bounds", Message: "conductivity below the 0.05 floor"}
	}
	if s1 > t.s1+1e-12 || s2 > t.s2+1e-12 {
		return Result{Code: "bounds", Message: "trim may only reduce conductivity"}
	}
	s1 = math.Min(s1, t.s1)
	s2 = math.Min(s2, t.s2)
	ce := t.g32.Eval(s1, s2, false)
	if expired(deadline) {
		return Result{Code: "timeout", Message: "evaluation exceeded the 2 s budget; state unchanged"}
	}
	fe := t.g64.Eval(s1, s2, false)
	res := Result{
		Coarse:  sampleOf(s1, s2, ce),
		Fine:    sampleOf(s1, s2, fe),
		Elapsed: time.Since(start).Seconds(),
	}
	if math.IsInf(fe.Peak, 0) {
		res.Code = "no_solution"
		res.Message = "solver failed for this conductivity pair"
		return res
	}
	if fe.Peak > PeakMax {
		res.Code = "overtemp"
		res.Message = "fine-grid peak temperature exceeds 0.5"
		return res
	}
	if expired(deadline) {
		res.Code = "timeout"
		res.Message = "evaluation exceeded the 2 s budget; state unchanged"
		return res
	}
	t.s1, t.s2 = s1, s2
	res.OK, res.Code, res.Message = true, "ok", "trim committed"
	return res
}

// expired reports whether a non-zero deadline has passed.
func expired(deadline time.Time) bool {
	return !deadline.IsZero() && time.Now().After(deadline)
}
