package solver

// Field bundles the arrays and diagnostics of one grid evaluation.
type Field struct {
	N, Grid            int
	Sigma1, Sigma2     float64
	R, Peak, EnergyErr float64
	Sigma, Phi, T      []float64
}

// grid returns one of the console's grids.
func (t *Trimmer) grid(n int) *Grid {
	if n == 32 {
		return t.g32
	}
	return t.g64
}

// GridEval evaluates one resolution and returns its public sample.
func (t *Trimmer) GridEval(n int, s1, s2 float64) Sample {
	g := t.grid(n)
	if g == nil {
		return Sample{}
	}
	t.gridMu.Lock()
	defer t.gridMu.Unlock()
	return sampleOf(s1, s2, g.Eval(s1, s2, false))
}

// GridField evaluates one resolution and returns full copies of the fields.
func (t *Trimmer) GridField(n int, s1, s2 float64) Field {
	g := t.grid(n)
	if g == nil {
		return Field{}
	}
	t.gridMu.Lock()
	defer t.gridMu.Unlock()
	e := g.Eval(s1, s2, true)
	return Field{N: n, Sigma1: s1, Sigma2: s2, R: e.R, Peak: e.Peak,
		EnergyErr: e.EnergyErr, Sigma: append([]float64(nil), g.sig...),
		Phi: e.Phi, T: e.T}
}
