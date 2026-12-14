package main

// Hotspot net, step 2: fit models to the training data from
// TestHotspotNetData (2026-12-14). Test only.
//
// Target: the average score of plain Wally's move over random racks on each
// board. Every model reads only the board and the unseen tiles - no racks.
// Games split 80/20 by game number (game%5==0 held out), so the test boards
// come from games the models never saw.
//
// Models:
//   - linear baselines on whole-board numbers (bag, pool, openness, the old
//     hotspot load)
//   - a small neural net: the same little network runs on every empty
//     square, reading the 5x5 patch around it (letters, premiums, cross-check
//     letters each way, cross scores, room in the row/column) plus the pool.
//     Each square gives a score contribution (summed into the board's
//     expected score) and a heat guess (trained against the sim heatmap).
//
//   NET_DATA=data.jsonl go test -run TestHotspotNetTrain -v -timeout 0
//   (NET_EPOCHS 30, NET_H 32, NET_LR 0.001, NET_LAMBDA 10, NET_BATCH 64,
//    NET_PRED_OUT optional: held-out boards with predictions, for a viewer,
//    NET_MODEL_OUT optional: the weights)

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
)

const (
	netC   = 16 // channels per square
	netWin = 2  // patch radius: 5x5
	netG   = 11 // whole-board inputs (last 3 only with NET_LANES=1)
	netIn  = (2*netWin+1)*(2*netWin+1)*netC + netG
)

type netExample struct {
	nb    netBoard
	ch    []float32 // 225*netC
	glob  [netG]float64
	empty []int // empty squares
	lin   []float64
	test  bool
}

// netPool: unseen counts by letter (26 = blank) and total.
func netPool(unseen string) ([27]float64, float64) {
	var p [27]float64
	for _, r := range unseen {
		switch {
		case r == '?':
			p[26]++
		case r >= 'A' && r <= 'Z':
			p[r-'A']++
		}
	}
	tot := 0.0
	for _, v := range p {
		tot += v
	}
	return p, tot
}

func netBuild(nb netBoard, gd any) (*netExample, *board.GameBoard, error) {
	bd := board.MakeBoard(board.CrosswordGameBoard)
	for i, ch := range nb.Board {
		if ch == '.' {
			continue
		}
		ml, err := alph.Val(string(ch))
		if err != nil {
			return nil, nil, err
		}
		bd.SetLetter(i/15, i%15, ml)
	}
	return &netExample{nb: nb}, bd, nil
}

func netFeatures(e *netExample, bd *board.GameBoard) {
	pool, tot := netPool(e.nb.Unseen)
	if tot == 0 {
		tot = 1
	}
	share := func(cs board.CrossSet) float64 {
		if cs == board.TrivialCrossSet {
			return 1
		}
		s := 0.0
		any := false
		for l := 0; l < 26; l++ {
			ml, _ := alph.Val(string(rune('A' + l)))
			if cs.Allowed(ml) {
				s += pool[l]
				any = true
			}
		}
		if any {
			s += pool[26]
		}
		return s / tot
	}
	occ := func(r, c int) bool { return r >= 0 && r < 15 && c >= 0 && c < 15 && occupied(bd, r, c) }
	e.ch = make([]float32, 225*netC)
	for r := 0; r < 15; r++ {
		for c := 0; c < 15; c++ {
			f := e.ch[(r*15+c)*netC : (r*15+c+1)*netC]
			if occ(r, c) {
				f[1] = 1
				ch := e.nb.Board[r*15+c]
				if ch >= 'A' && ch <= 'Z' {
					f[2] = float32(letterPointValues[rune(ch)]) / 10
				}
				continue
			}
			e.empty = append(e.empty, r*15+c)
			if t, ok := premiumTypeAt(r, c, bd); ok {
				switch t {
				case "DLS":
					f[3] = 1
				case "TLS":
					f[4] = 1
				case "DWS":
					f[5] = 1
				case "TWS":
					f[6] = 1
				}
			}
			if occ(r-1, c) || occ(r+1, c) || occ(r, c-1) || occ(r, c+1) {
				f[7] = 1
			}
			a := bd.GetCrossSet(r, c, board.VerticalDirection) // for across plays
			f[8] = float32(share(a))
			if a != board.TrivialCrossSet {
				f[9] = 1
			}
			f[10] = float32(bd.GetCrossScore(r, c, board.VerticalDirection)) / 10
			d := bd.GetCrossSet(r, c, board.HorizontalDirection) // for down plays
			f[11] = float32(share(d))
			if d != board.TrivialCrossSet {
				f[12] = 1
			}
			f[13] = float32(bd.GetCrossScore(r, c, board.HorizontalDirection)) / 10
			run := 1
			for x := c - 1; x >= 0 && !occ(r, x); x-- {
				run++
			}
			for x := c + 1; x < 15 && !occ(r, x); x++ {
				run++
			}
			f[14] = float32(run) / 15
			run = 1
			for y := r - 1; y >= 0 && !occ(y, c); y-- {
				run++
			}
			for y := r + 1; y < 15 && !occ(y, c); y++ {
				run++
			}
			f[15] = float32(run) / 15
		}
	}
	vow, heavy, dup := 0.0, 0.0, 0.0
	for l := 0; l < 26; l++ {
		s := pool[l] / tot
		dup += s * s
		if strings.ContainsRune("AEIOU", rune('A'+l)) {
			vow += s
		}
		if strings.ContainsRune("JQXZVKW", rune('A'+l)) {
			heavy += s
		}
	}
	e.glob = [netG]float64{1, float64(e.nb.Bag) / 86, tot / 93, pool[26] / tot * 10, pool['S'-'A'] / tot * 10, vow, heavy * 5, dup * 10}
}

// netInput fills x for empty square sq.
func netInput(e *netExample, sq int, x []float64) {
	r0, c0 := sq/15, sq%15
	k := 0
	for dr := -netWin; dr <= netWin; dr++ {
		for dc := -netWin; dc <= netWin; dc++ {
			r, c := r0+dr, c0+dc
			if r < 0 || r >= 15 || c < 0 || c >= 15 {
				x[k] = 1
				for j := 1; j < netC; j++ {
					x[k+j] = 0
				}
			} else {
				f := e.ch[(r*15+c)*netC:]
				for j := 0; j < netC; j++ {
					x[k+j] = float64(f[j])
				}
			}
			k += netC
		}
	}
	copy(x[k:], e.glob[:])
}

type netModel struct {
	H      int
	W1     []float64 // H*netIn
	B1     []float64
	WC, WH []float64 // contribution and heat heads
	BC, BH float64
	B0     float64
}

func (m *netModel) params() [][]float64 {
	return [][]float64{m.W1, m.B1, m.WC, m.WH}
}

// netForward: expected score, and the heat guess per empty square.
func (m *netModel) forward(e *netExample, x, h []float64, heat []float64) float64 {
	score := m.B0
	for i, sq := range e.empty {
		netInput(e, sq, x)
		for j := 0; j < m.H; j++ {
			w := m.W1[j*netIn : (j+1)*netIn]
			z := m.B1[j]
			for k, v := range x {
				if v != 0 {
					z += w[k] * v
				}
			}
			if z < 0 {
				z = 0
			}
			h[j] = z
		}
		c, hl := m.BC, m.BH
		for j := 0; j < m.H; j++ {
			c += m.WC[j] * h[j]
			hl += m.WH[j] * h[j]
		}
		score += c
		if heat != nil {
			heat[i] = 1 / (1 + math.Exp(-hl))
		}
	}
	return score
}

type netGrad struct {
	W1, B1, WC, WH []float64
	BC, BH, B0     float64
	loss           float64
}

func newNetGrad(m *netModel) *netGrad {
	return &netGrad{W1: make([]float64, len(m.W1)), B1: make([]float64, m.H), WC: make([]float64, m.H), WH: make([]float64, m.H)}
}

// backward accumulates gradients for one board.
func (m *netModel) backward(e *netExample, g *netGrad, lambda float64, x, h, z []float64) {
	heat := make([]float64, len(e.empty))
	score := m.forward(e, x, h, heat)
	diff := (score - e.nb.Score) / 10
	g.loss += diff * diff
	gs := 2 * diff / 10 // dL/dscore
	g.B0 += gs
	for i, sq := range e.empty {
		netInput(e, sq, x)
		for j := 0; j < m.H; j++ {
			w := m.W1[j*netIn : (j+1)*netIn]
			v := m.B1[j]
			for k, xv := range x {
				if xv != 0 {
					v += w[k] * xv
				}
			}
			z[j] = v
			if v < 0 {
				v = 0
			}
			h[j] = v
		}
		p := heat[i]
		t := e.nb.Heat[sq]
		g.loss += lambda * (p - t) * (p - t)
		gl := lambda * 2 * (p - t) * p * (1 - p)
		g.BC += gs
		g.BH += gl
		for j := 0; j < m.H; j++ {
			g.WC[j] += gs * h[j]
			g.WH[j] += gl * h[j]
			if z[j] <= 0 {
				continue
			}
			dz := gs*m.WC[j] + gl*m.WH[j]
			g.B1[j] += dz
			gw := g.W1[j*netIn : (j+1)*netIn]
			for k, xv := range x {
				if xv != 0 {
					gw[k] += dz * xv
				}
			}
		}
	}
}

// netOLS: ridge least squares, returns weights.
func netOLS(X [][]float64, y []float64) []float64 {
	n := len(X[0])
	A := make([][]float64, n)
	for i := range A {
		A[i] = make([]float64, n+1)
	}
	for r, row := range X {
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				A[i][j] += row[i] * row[j]
			}
			A[i][n] += row[i] * y[r]
		}
	}
	for i := 1; i < n; i++ {
		A[i][i] += 1e-6 * float64(len(X))
	}
	for c := 0; c < n; c++ {
		p := c
		for r := c + 1; r < n; r++ {
			if math.Abs(A[r][c]) > math.Abs(A[p][c]) {
				p = r
			}
		}
		A[c], A[p] = A[p], A[c]
		for r := 0; r < n; r++ {
			if r == c || A[c][c] == 0 {
				continue
			}
			f := A[r][c] / A[c][c]
			for k := c; k <= n; k++ {
				A[r][k] -= f * A[c][k]
			}
		}
	}
	w := make([]float64, n)
	for i := range w {
		if A[i][i] != 0 {
			w[i] = A[i][n] / A[i][i]
		}
	}
	return w
}

func netCorr(a, b []float64) (r, rmse float64) {
	n := float64(len(a))
	var ma, mb float64
	for i := range a {
		ma += a[i]
		mb += b[i]
	}
	ma /= n
	mb /= n
	var sab, saa, sbb, se float64
	for i := range a {
		sab += (a[i] - ma) * (b[i] - mb)
		saa += (a[i] - ma) * (a[i] - ma)
		sbb += (b[i] - mb) * (b[i] - mb)
		se += (a[i] - b[i]) * (a[i] - b[i])
	}
	return sab / math.Sqrt(saa*sbb), math.Sqrt(se / n)
}

func TestHotspotNetTrain(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(os.Getenv("NET_DATA"))
	if err != nil {
		t.Fatal(err)
	}
	var raw []netBoard
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var nb netBoard
		if err := json.Unmarshal(sc.Bytes(), &nb); err != nil {
			t.Fatal(err)
		}
		if os.Getenv("NET_TARGET") == "nonbingo" { // non-bingo scoring only: the hotspot job
			if nb.NonBingoN < 20 {
				continue
			}
			nb.Score, nb.ScoreSD, nb.Racks, nb.Heat = nb.NonBingo, nb.NonBingoSD, nb.NonBingoN, nb.NBHeat
		}
		raw = append(raw, nb)
	}
	f.Close()
	start := time.Now()
	ex := make([]*netExample, len(raw))
	var wg sync.WaitGroup
	idx := make(chan int)
	for w := 0; w < champWorkerCount(); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range idx {
				e, bd, err := netBuild(raw[i], gd)
				if err != nil {
					panic(err)
				}
				cross_set.GenAllCrossSets(bd, gd, ld)
				bd.UpdateAllAnchors()
				netFeatures(e, bd)
				pool, tot := netPool(e.nb.Unseen)
				vow, heavy, dup := 0.0, 0.0, 0.0
				for l := 0; l < 26; l++ {
					s := pool[l] / tot
					dup += s * s
					if strings.ContainsRune("AEIOU", rune('A'+l)) {
						vow += s
					}
					if strings.ContainsRune("JQXZVKW", rune('A'+l)) {
						heavy += s
					}
				}
				open := boardOpenness(bd)
				e.lin = []float64{1, float64(e.nb.Bag), pool[26] / tot, pool['S'-'A'] / tot, math.Abs(vow - 0.4), heavy, dup,
					open, math.Log(open + 0.05), hotspotLoad(bd), opponentHotspotScore(hotspotLoad(bd))}
				if os.Getenv("NET_LANES") == "1" { // give the net openness and the old hotspot number too
					e.glob[8], e.glob[9], e.glob[10] = open, math.Log(open+0.05), opponentHotspotScore(hotspotLoad(bd))/30
				}
				e.test = e.nb.Game%5 == 0
				ex[i] = e
			}
		}()
	}
	for i := range raw {
		idx <- i
	}
	close(idx)
	wg.Wait()
	var train, test []*netExample
	for _, e := range ex {
		if e.test {
			test = append(test, e)
		} else {
			train = append(train, e)
		}
	}
	t.Logf("%d boards (%d train, %d test), features %s", len(ex), len(train), len(test), time.Since(start).Round(time.Second))

	// Noise ceiling: how much of the held-out spread is real board signal.
	var ys []float64
	noise := 0.0
	for _, e := range test {
		ys = append(ys, e.nb.Score)
		noise += e.nb.ScoreSD * e.nb.ScoreSD / float64(e.nb.Racks)
	}
	noise /= float64(len(test))
	_, sdY := netCorr(ys, make([]float64, len(ys)))
	mean := 0.0
	for _, y := range ys {
		mean += y
	}
	mean /= float64(len(ys))
	varY := 0.0
	for _, y := range ys {
		varY += (y - mean) * (y - mean)
	}
	varY /= float64(len(ys))
	_ = sdY
	t.Logf("held-out average score %.1f, spread (sd) %.2f; rack noise sd %.2f -> best possible r %.3f",
		mean, math.Sqrt(varY), math.Sqrt(noise), math.Sqrt(math.Max(0, varY-noise)/varY))

	// Linear baselines.
	type lin struct {
		name string
		cols []int
	}
	for _, L := range []lin{
		{"bag only", []int{0, 1}},
		{"old hotspot expected score", []int{0, 10}},
		{"bag + pool", []int{0, 1, 2, 3, 4, 5, 6}},
		{"bag + pool + openness", []int{0, 1, 2, 3, 4, 5, 6, 7, 8}},
		{"bag + pool + openness + old hotspot", []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10}},
	} {
		pick := func(e *netExample) []float64 {
			out := make([]float64, len(L.cols))
			for i, c := range L.cols {
				out[i] = e.lin[c]
			}
			return out
		}
		var X [][]float64
		var y []float64
		for _, e := range train {
			X = append(X, pick(e))
			y = append(y, e.nb.Score)
		}
		w := netOLS(X, y)
		var pred []float64
		for _, e := range test {
			s := 0.0
			for i, v := range pick(e) {
				s += w[i] * v
			}
			pred = append(pred, s)
		}
		r, rmse := netCorr(pred, ys)
		t.Logf("linear %-38s r %.3f  error %.2f", L.name, r, rmse)
	}

	// Neural net.
	H, epochs, batch := envInt("NET_H", 32), envInt("NET_EPOCHS", 30), envInt("NET_BATCH", 64)
	lr, lambda := envFloat("NET_LR", 0.001), envFloat("NET_LAMBDA", 10)
	rng := rand.New(rand.NewSource(7))
	m := &netModel{H: H, W1: make([]float64, H*netIn), B1: make([]float64, H), WC: make([]float64, H), WH: make([]float64, H), B0: mean, BH: -4}
	for i := range m.W1 {
		m.W1[i] = rng.NormFloat64() * math.Sqrt(2.0/60) // ~60 nonzero inputs per square
	}
	for j := 0; j < H; j++ {
		m.WC[j] = rng.NormFloat64() * 0.01
		m.WH[j] = rng.NormFloat64() * 0.1
	}
	// Adam state, flattened over W1,B1,WC,WH then BC,BH,B0.
	nP := len(m.W1) + 3*H + 3
	mom, vel := make([]float64, nP), make([]float64, nP)
	step := 0
	workers := champWorkerCount()
	evalTest := func() (float64, float64, float64) {
		pred := make([]float64, len(test))
		var heatP, heatT []float64
		var mu sync.Mutex
		var wg sync.WaitGroup
		ch := make(chan int)
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				x, h := make([]float64, netIn), make([]float64, H)
				for i := range ch {
					e := test[i]
					heat := make([]float64, len(e.empty))
					pred[i] = m.forward(e, x, h, heat)
					if i%10 == 0 {
						mu.Lock()
						for k, sq := range e.empty {
							heatP = append(heatP, heat[k])
							heatT = append(heatT, e.nb.Heat[sq])
						}
						mu.Unlock()
					}
				}
			}()
		}
		for i := range test {
			ch <- i
		}
		close(ch)
		wg.Wait()
		r, rmse := netCorr(pred, ys)
		hr, _ := netCorr(heatP, heatT)
		return r, rmse, hr
	}
	for ep := 1; ep <= epochs; ep++ {
		rng.Shuffle(len(train), func(i, j int) { train[i], train[j] = train[j], train[i] })
		epLoss := 0.0
		for b := 0; b < len(train); b += batch {
			end := min(b+batch, len(train))
			grads := make([]*netGrad, workers)
			var wg sync.WaitGroup
			for w := 0; w < workers; w++ {
				grads[w] = newNetGrad(m)
				wg.Add(1)
				go func(w int) {
					defer wg.Done()
					x, h, z := make([]float64, netIn), make([]float64, H), make([]float64, H)
					for i := b + w; i < end; i += workers {
						m.backward(train[i], grads[w], lambda, x, h, z)
					}
				}(w)
			}
			wg.Wait()
			g := grads[0]
			for _, o := range grads[1:] {
				for i := range g.W1 {
					g.W1[i] += o.W1[i]
				}
				for j := 0; j < H; j++ {
					g.B1[j] += o.B1[j]
					g.WC[j] += o.WC[j]
					g.WH[j] += o.WH[j]
				}
				g.BC += o.BC
				g.BH += o.BH
				g.B0 += o.B0
				g.loss += o.loss
			}
			epLoss += g.loss
			n := float64(end - b)
			step++
			b1c, b2c := 1-math.Pow(0.9, float64(step)), 1-math.Pow(0.999, float64(step))
			k := 0
			upd := func(p *float64, gr float64) {
				gr /= n
				mom[k] = 0.9*mom[k] + 0.1*gr
				vel[k] = 0.999*vel[k] + 0.001*gr*gr
				*p -= lr * (mom[k] / b1c) / (math.Sqrt(vel[k]/b2c) + 1e-8)
				k++
			}
			for i := range m.W1 {
				upd(&m.W1[i], g.W1[i])
			}
			for j := 0; j < H; j++ {
				upd(&m.B1[j], g.B1[j])
				upd(&m.WC[j], g.WC[j])
				upd(&m.WH[j], g.WH[j])
			}
			upd(&m.BC, g.BC)
			upd(&m.BH, g.BH)
			upd(&m.B0, g.B0)
		}
		r, rmse, hr := evalTest()
		t.Logf("net epoch %2d: train loss %.3f | held-out score r %.3f error %.2f | heat r %.3f | %s",
			ep, epLoss/float64(len(train)), r, rmse, hr, time.Since(start).Round(time.Second))
	}

	if out := os.Getenv("NET_MODEL_OUT"); out != "" {
		js, _ := json.Marshal(m)
		os.WriteFile(out, js, 0o644)
	}
	if out := os.Getenv("NET_PRED_OUT"); out != "" {
		type predBoard struct {
			Board    string    `json:"board"`
			Bag      int       `json:"bag"`
			Score    float64   `json:"score"`
			Pred     float64   `json:"pred"`
			OldExp   float64   `json:"oldExp"`
			Heat     []float64 `json:"heat"`
			PredHeat []float64 `json:"predHeat"`
		}
		var pb []predBoard
		x, h := make([]float64, netIn), make([]float64, H)
		for i, e := range test {
			if i%(len(test)/40+1) != 0 {
				continue
			}
			heat := make([]float64, len(e.empty))
			p := m.forward(e, x, h, heat)
			ph := make([]float64, 225)
			for k, sq := range e.empty {
				ph[sq] = math.Round(heat[k]*1000) / 1000
			}
			pb = append(pb, predBoard{Board: e.nb.Board, Bag: e.nb.Bag, Score: e.nb.Score, Pred: p, OldExp: e.lin[10], Heat: e.nb.Heat, PredHeat: ph})
		}
		js, _ := json.Marshal(pb)
		os.WriteFile(out, js, 0o644)
	}
	_ = fmt.Sprintf
}
