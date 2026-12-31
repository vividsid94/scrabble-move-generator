package main

// The PEG (pre-endgame) solver: win chances with 1 or 2 tiles in the bag, for
// Analysis (/analyze, analyze.go). So few tiles are unseen that every
// possible draw can be tried - 8 with one in the bag, 36 with two - and the
// endgame after each one searched, instead of simming random racks.
//
//  1. Quick: every legal move against every draw, played out with each side
//     making the best-looking play (Quackle's empty-bag ranking).
//  2. The best pegMidMoves get a one-turn search per draw.
//  3. The best 10 get a real search per draw (pegSearch below) with whatever
//     time is left, shared evenly over the draws still to do.
//
// The search only asks who wins, not by how much, which cuts it down a lot:
// one winning reply is enough. It goes one turn deeper at a time and keeps
// what it can prove, so a draw is either "solved" (nothing left to look at)
// or the best guess when its time ran out.
//
// A play that leaves a tile in the bag (one tile down, two in the bag) is
// different: the opponent moves next without knowing which tile it is. They
// pick, from their best-looking plays, the one that does best on average over
// what it could be.
//
// Not covered: passing with tiles in the bag.

import (
	"context"
	"math"
	"math/rand"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
	macondomove "github.com/domino14/macondo/move"
	"github.com/domino14/macondo/movegen"
	"github.com/domino14/word-golib/kwg"
	"github.com/domino14/word-golib/tilemapping"
)

const (
	pegMaxBag       = 2
	pegQuickMoves   = 600 // by score + leave; hardly ever cuts anything
	pegMidMoves     = 40
	pegOppPlays     = 6  // replies weighed when a tile stays in the bag
	pegMaxPly       = 24 // deepest a search can go
	pegTableEntries = 1 << 18
)

// --- Endgame: who wins? -------------------------------------------------------

func signOf(n int) int {
	switch {
	case n > 0:
		return 1
	case n < 0:
		return -1
	}
	return 0
}

var (
	pegSquareKeys [225][64]uint64
	pegRackKeys   [2][32]uint64
	pegTurnKey    uint64
	pegZeroKey    uint64
)

func init() {
	rng := rand.New(rand.NewSource(230))
	for i := range pegSquareKeys {
		for j := range pegSquareKeys[i] {
			pegSquareKeys[i][j] = rng.Uint64()
		}
	}
	for p := range pegRackKeys {
		for l := range pegRackKeys[p] {
			pegRackKeys[p][l] = rng.Uint64()
		}
	}
	pegTurnKey, pegZeroKey = rng.Uint64(), rng.Uint64()
}

type pegPlay struct {
	m     *macondomove.Move
	score int
	left  int // points still on the rack
	out   bool
	value float64
}

type pegFrame struct {
	bd    *board.GameBoard
	gen   *movegen.GordonGenerator
	racks [2]*tilemapping.Rack
	plays []pegPlay
}

// pegEntry is what's known about a position, for the player to move:
// lo/hi are proven, guessLo/guessHi are the search's answer at `depth`.
type pegEntry struct {
	lo, hi, guessLo, guessHi int8
	depth                    int8
	best                     int16
}

type pegWorker struct {
	gd       *kwg.KWG
	frames   [pegMaxPly + 2]*pegFrame
	table    map[uint64]pegEntry
	ctx      context.Context
	deadline time.Time
	nodes    int
	stopped  bool
}

func newPegWorker(gd *kwg.KWG, bd *board.GameBoard) *pegWorker {
	w := &pegWorker{gd: gd, table: map[uint64]pegEntry{}}
	for i := range w.frames {
		f := &pegFrame{bd: bd.Copy()}
		f.gen = movegen.NewGordonGenerator(gd, f.bd, ld)
		f.gen.SetSortingParameter(movegen.SortByNone)
		f.racks = [2]*tilemapping.Rack{tilemapping.NewRack(alph), tilemapping.NewRack(alph)}
		w.frames[i] = f
	}
	return w
}

func tileOf(l tilemapping.MachineLetter) tilemapping.MachineLetter {
	if l.IsBlanked() {
		return 0
	}
	return l
}

func takeTiles(r *tilemapping.Rack, m *macondomove.Move) {
	for _, l := range m.Tiles() {
		if l != 0 {
			r.Take(tileOf(l))
		}
	}
}

// listPlays fills f.plays with player p's plays, best-looking first (the
// ranking in empty_bag_equity.go).
func (f *pegFrame) listPlays(p int) {
	f.plays = f.plays[:0]
	rack := f.racks[p]
	mine, theirs, n := rack.ScoreOn(ld), f.racks[1-p].ScoreOn(ld), int(rack.NumTiles())
	for _, m := range f.gen.GenAll(rack, false) {
		if m.Action() != macondomove.MoveTypePlay {
			continue
		}
		pl := pegPlay{m: m, score: m.Score(), left: mine, out: m.TilesPlayed() == n}
		if pl.out {
			pl.left = 0
			pl.value = float64(pl.score + 2*theirs)
		} else {
			for _, l := range m.Tiles() {
				if l != 0 && !l.IsBlanked() {
					pl.left -= ld.Score(l)
				}
			}
			pl.value = float64(pl.score) - emptyBagNotOutPenalty - emptyBagLeftoverMultiplier*float64(pl.left)
		}
		f.plays = append(f.plays, pl)
	}
}

func (f *pegFrame) play(gd *kwg.KWG, m *macondomove.Move, p int) {
	f.bd.PlayMove(m)
	cross_set.UpdateCrossSetsForMove(f.bd, m, gd, ld)
	takeTiles(f.racks[p], m)
}

func (f *pegFrame) copyFrom(o *pegFrame) {
	f.bd.CopyFrom(o.bd)
	f.racks[0].CopyFrom(o.racks[0])
	f.racks[1].CopyFrom(o.racks[1])
}

// playOut finishes the game on frame f with the best-looking play every turn.
// Returns the final lead of p, the player to move.
func (w *pegWorker) playOut(f *pegFrame, p, lead, zeros int) int {
	sign := 1
	for {
		f.listPlays(p)
		if len(f.plays) == 0 {
			if zeros++; zeros >= 2 {
				return sign * (lead - f.racks[p].ScoreOn(ld) + f.racks[1-p].ScoreOn(ld))
			}
		} else {
			zeros = 0
			best := 0
			for i := range f.plays {
				if f.plays[i].value > f.plays[best].value {
					best = i
				}
			}
			pl := f.plays[best]
			lead += pl.score
			if pl.out {
				return sign * (lead + 2*f.racks[1-p].ScoreOn(ld))
			}
			f.play(w.gd, pl.m, p)
		}
		p, lead, sign = 1-p, -lead, -sign
	}
}

// search: does the player to move (p, ahead by lead) win (1), tie (0) or lose
// (-1)? Returns what's proven (lo <= the truth <= hi) and the best guess,
// which is exact between alpha and beta and a bound outside.
func (w *pegWorker) search(ply, p, lead, zeros, depth, alpha, beta int, key uint64) (lo, hi, guess int) {
	f := w.frames[ply]
	if depth <= 0 || ply >= pegMaxPly {
		return -1, 1, signOf(w.playOut(f, p, lead, zeros))
	}
	w.nodes++
	if w.nodes&15 == 0 && (time.Now().After(w.deadline) || w.ctx.Err() != nil) {
		w.stopped = true
	}
	if w.stopped {
		return -1, 1, 0
	}
	tk := key ^ (uint64(int64(lead)) * 0x9E3779B97F4A7C15)
	if p == 1 {
		tk ^= pegTurnKey
	}
	if zeros > 0 {
		tk ^= pegZeroKey
	}
	old, known := w.table[tk]
	first := -1
	knownLo, knownHi := -1, 1
	if known {
		knownLo, knownHi = int(old.lo), int(old.hi)
		first = int(old.best)
		switch {
		case knownLo == knownHi, knownLo >= beta:
			return knownLo, knownHi, knownLo
		case knownHi <= alpha:
			return knownLo, knownHi, knownHi
		}
		if int(old.depth) >= depth {
			gl, gh := int(old.guessLo), int(old.guessHi)
			if gl == gh || gl >= beta {
				return knownLo, knownHi, gl
			}
			if gh <= alpha {
				return knownLo, knownHi, gh
			}
		}
	}

	f.listPlays(p)
	sort.SliceStable(f.plays, func(i, j int) bool { return f.plays[i].value > f.plays[j].value })
	theirs := f.racks[1-p].ScoreOn(ld)
	startAlpha := alpha
	lo, hi, guess = -1, -1, -2
	best := 0
	n := len(f.plays) // n itself is a pass
	tryOne := func(i int) bool {
		var cl, ch, cg int // for us
		switch {
		case i == n && zeros > 0: // two passes in a row end it
			cg = signOf(lead - f.racks[p].ScoreOn(ld) + theirs)
			cl, ch = cg, cg
		case i < n && f.plays[i].out:
			cg = signOf(lead + f.plays[i].score + 2*theirs)
			cl, ch = cg, cg
		default:
			next := w.frames[ply+1]
			next.copyFrom(f)
			nextKey, nextLead, nextZeros := key, lead, zeros+1
			if i < n {
				pl := f.plays[i]
				next.play(w.gd, pl.m, p)
				nextLead, nextZeros = lead+pl.score, 0
				row, col, down := pl.m.CoordsAndVertical()
				for k, l := range pl.m.Tiles() {
					if l == 0 {
						continue
					}
					sq := row*15 + col + k
					if down {
						sq = (row+k)*15 + col
					}
					j := int(l.Unblank()) & 31
					if l.IsBlanked() {
						j += 32
					}
					nextKey ^= pegSquareKeys[sq][j]
					nextKey -= pegRackKeys[p][tileOf(l)&31]
				}
			}
			a, b, c := w.search(ply+1, 1-p, -nextLead, nextZeros, depth-1, -beta, -alpha, nextKey)
			cl, ch, cg = -b, -a, -c
		}
		if w.stopped {
			return true
		}
		lo, hi = max(lo, cl), max(hi, ch)
		if cg > guess {
			guess, best = cg, i
		}
		alpha = max(alpha, guess)
		return alpha >= beta || lo == 1
	}
	cut := false
	if first >= 0 && first <= n {
		cut = tryOne(first)
	}
	for i := 0; i <= n && !cut; i++ {
		if i != first {
			cut = tryOne(i)
		}
	}
	if w.stopped {
		return -1, 1, 0
	}
	if cut && lo < 1 {
		hi = 1 // the plays not looked at could be anything
	}
	lo, hi = max(lo, knownLo), min(hi, knownHi)
	if lo == 1 {
		hi = 1
	}
	guess = min(max(guess, lo), hi)
	e := pegEntry{lo: int8(lo), hi: int8(hi), guessLo: -1, guessHi: 1, depth: int8(depth), best: int16(best)}
	if guess > startAlpha {
		e.guessLo = int8(guess)
	}
	if guess < beta {
		e.guessHi = int8(guess)
	}
	if len(w.table) < pegTableEntries || known {
		w.table[tk] = e
	}
	return lo, hi, guess
}

// solveEnd: the endgame on frame 0, p to move and ahead by lead, looked at
// one turn deeper at a time up to maxDepth or the deadline.
func (w *pegWorker) solveEnd(p, lead, maxDepth int, deadline time.Time) (value int, solved bool) {
	clear(w.table)
	w.nodes, w.stopped, w.deadline = 0, false, deadline
	start := w.frames[0]
	keep := w.frames[pegMaxPly+1] // only ever used here
	keep.copyFrom(start)
	value = signOf(w.playOut(start, p, lead, 0))
	for depth := 1; depth <= maxDepth; depth++ {
		start.copyFrom(keep)
		lo, hi, guess := w.search(0, p, lead, 0, depth, -1, 1, 0)
		if w.stopped {
			break
		}
		value = guess
		if lo == hi {
			return value, true
		}
	}
	return value, false
}

// --- Draws --------------------------------------------------------------------

// pegDraw is one possible bag: the tiles the opponent doesn't hold.
type pegDraw struct {
	tiles string
	ways  int
}

func pegDraws(unseen []rune, bag int) []pegDraw {
	sorted := []rune(sortLeaveString(string(unseen)))
	count := map[string]int{}
	var order []string
	add := func(s string) {
		if count[s] == 0 {
			order = append(order, s)
		}
		count[s]++
	}
	for i := range sorted {
		if bag == 1 {
			add(string(sorted[i]))
			continue
		}
		for j := i + 1; j < len(sorted); j++ {
			add(string(sorted[i]) + string(sorted[j]))
		}
	}
	out := make([]pegDraw, len(order))
	for i, s := range order {
		out[i] = pegDraw{s, count[s]}
	}
	return out
}

type pegResult struct {
	win    float64 // 1 win, 0.5 tie, 0 loss; between, when it depends on the order
	spread float64 // from playing it out quickly; only for telling equals apart
	solved bool
}

type pegMove struct {
	index  int // into the caller's list
	choice champChoice
	bd     *board.GameBoard // after the move
	draws  []pegResult
}

type pegSolver struct {
	gd      *kwg.KWG
	unseen  string
	bag     int
	lead    int // ours, before the move
	draws   []pegDraw
	moves   []*pegMove
	workers []*pegWorker
	ctx     context.Context
}

func newPegSolver(ctx context.Context, root *champRoot, cands []champChoice, workers int) *pegSolver {
	s := &pegSolver{
		gd: root.gd, unseen: string(root.unseen), bag: len(root.unseen) - 7,
		lead: root.myScore - root.oppScore, draws: pegDraws(root.unseen, len(root.unseen)-7), ctx: ctx,
	}
	for i, c := range cands {
		if c.kind != champPlay {
			continue
		}
		bd := root.bd.Copy()
		bd.PlayMove(c.m)
		cross_set.UpdateCrossSetsForMove(bd, c.m, root.gd, ld)
		s.moves = append(s.moves, &pegMove{index: i, choice: c, bd: bd, draws: make([]pegResult, len(s.draws))})
	}
	for i := 0; i < workers; i++ {
		s.workers = append(s.workers, newPegWorker(root.gd, root.bd))
	}
	return s
}

func (m *pegMove) totals(draws []pegDraw) (win, spread float64, solved bool) {
	ways := 0
	solved = true
	for i, r := range m.draws {
		w := draws[i].ways
		ways += w
		win += r.win * float64(w)
		spread += r.spread * float64(w)
		solved = solved && r.solved
	}
	return win / float64(ways), spread / float64(ways), solved
}

func (s *pegSolver) rank() {
	key := func(m *pegMove) float64 {
		win, spread, _ := m.totals(s.draws)
		return win*1e6 + spread
	}
	sort.SliceStable(s.moves, func(i, j int) bool { return key(s.moves[i]) > key(s.moves[j]) })
}

func toWin(v int) float64 { return float64(v+1) / 2 }

func (w *pegWorker) setUp(bd *board.GameBoard, mine, theirs string) {
	f := w.frames[0]
	f.bd.CopyFrom(bd)
	f.racks[0].Set(tilemapping.RackFromString(mine, alph).TilesOn())
	f.racks[1].Set(tilemapping.RackFromString(theirs, alph).TilesOn())
}

// evaluate is one move against one draw. maxDepth 0 only plays it out.
func (w *pegWorker) evaluate(s *pegSolver, m *pegMove, d int, maxDepth int, slice time.Duration) pegResult {
	pair := s.draws[d].tiles
	theirs := removeRackFromPool(s.unseen, pair)
	need := 7 - len([]rune(m.choice.leave))
	lead := s.lead + m.choice.score
	until := time.Now().Add(slice)
	if need >= s.bag { // we draw everything
		w.setUp(m.bd, m.choice.leave+pair, theirs)
		if maxDepth == 0 {
			spread := -w.playOut(w.frames[0], 1, -lead, 0)
			return pegResult{win: toWin(signOf(spread)), spread: float64(spread)}
		}
		v, solved := w.solveEnd(1, -lead, maxDepth, until)
		return pegResult{win: toWin(-v), solved: solved, spread: m.draws[d].spread}
	}

	// One tile stays in the bag.
	tiles := []rune(pair)
	orders := [][2]string{{string(tiles[0]), string(tiles[1])}}
	if tiles[0] != tiles[1] {
		orders = append(orders, [2]string{string(tiles[1]), string(tiles[0])})
	}
	gen := movegen.NewGordonGenerator(s.gd, m.bd.Copy(), ld)
	replies := pegBestLooking(gen, theirs, pegOppPlays)
	if maxDepth == 0 && len(replies) > 2 {
		replies = replies[:2]
	}
	if len(replies) == 0 {
		// They're stuck: our best-looking play, and then it's an endgame.
		var out pegResult
		for _, o := range orders {
			r := w.afterStuck(s, m, o, theirs, lead)
			out.win += r.win / float64(len(orders))
			out.spread += r.spread / float64(len(orders))
		}
		return out
	}
	each := slice / time.Duration(len(replies)*len(orders))
	best := pegResult{win: math.Inf(1)}
	for _, rep := range replies {
		bd := m.bd.Copy()
		bd.PlayMove(rep.m)
		cross_set.UpdateCrossSetsForMove(bd, rep.m, s.gd, ld)
		var r pegResult
		for _, o := range orders {
			w.setUp(bd, m.choice.leave+o[0], rep.leave+o[1])
			now := lead - rep.score
			if maxDepth == 0 {
				spread := w.playOut(w.frames[0], 0, now, 0)
				r.win += toWin(signOf(spread)) / float64(len(orders))
				r.spread += float64(spread) / float64(len(orders))
				continue
			}
			v, _ := w.solveEnd(0, now, maxDepth, time.Now().Add(each))
			r.win += toWin(v) / float64(len(orders))
		}
		if maxDepth > 0 {
			r.spread = m.draws[d].spread
		}
		if r.win < best.win || (r.win == best.win && r.spread < best.spread) {
			best = r
		}
		if best.win == 0 && maxDepth > 0 {
			break
		}
	}
	return best
}

// pegBestLooking is the n best plays by score + leave.
func pegBestLooking(gen *movegen.GordonGenerator, rack string, n int) []champChoice {
	var out []champChoice
	for _, m := range gen.GenAll(tilemapping.RackFromString(rack, alph), false) {
		if m.Action() == macondomove.MoveTypePlay {
			out = append(out, playChoice(m, rack, 1, 0))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].total > out[j].total })
	return out[:min(n, len(out))]
}

func (w *pegWorker) afterStuck(s *pegSolver, m *pegMove, order [2]string, theirs string, lead int) pegResult {
	rack := m.choice.leave + order[0]
	bd := m.bd.Copy()
	plays := pegBestLooking(movegen.NewGordonGenerator(s.gd, bd, ld), rack, 1)
	spread := lead - rackPointValue(rack) + rackPointValue(theirs)
	if len(plays) > 0 {
		pl := plays[0]
		bd.PlayMove(pl.m)
		cross_set.UpdateCrossSetsForMove(bd, pl.m, s.gd, ld)
		w.setUp(bd, pl.leave+order[1], theirs)
		spread = -w.playOut(w.frames[0], 1, -(lead + pl.score), 0)
	}
	return pegResult{win: toWin(signOf(spread)), spread: float64(spread)}
}

// pass runs every move against every draw. Each job's time is an even share
// of what's left until the deadline. onDone is called (one at a time) after
// each; returns false if the time ran out before the end.
func (s *pegSolver) pass(maxDepth int, deadline time.Time, byMove bool, onDone func(done, all int)) bool {
	nm, nd := len(s.moves), len(s.draws)
	all := nm * nd
	var next, finished atomic.Int64
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, w := range s.workers {
		wg.Add(1)
		go func(w *pegWorker) {
			defer wg.Done()
			w.ctx = s.ctx
			for {
				job := int(next.Add(1)) - 1
				if job >= all || s.ctx.Err() != nil {
					return
				}
				left := time.Until(deadline)
				if left <= 0 {
					return
				}
				mi, di := job%nm, job/nm // every move against the first draw, then the next
				if byMove {
					mi, di = job/nd, job%nd
				}
				slice := left * time.Duration(len(s.workers)) / time.Duration(max(len(s.workers), all-job))
				r := w.evaluate(s, s.moves[mi], di, maxDepth, slice)
				mu.Lock()
				s.moves[mi].draws[di] = r
				if onDone != nil {
					onDone(int(finished.Add(1)), all)
				} else {
					finished.Add(1)
				}
				mu.Unlock()
			}
		}(w)
	}
	wg.Wait()
	return int(finished.Load()) == all
}

// shortlist cuts the moves down to the best n (steps 1 and 2 above).
func (s *pegSolver) shortlist(n int, budget time.Duration, onDone func(progress float64)) {
	tell := func(from, to float64) func(int, int) {
		return func(done, all int) { onDone(from + (to-from)*float64(done)/float64(all)) }
	}
	// Moves come best-looking first and are finished one by one, so if time
	// runs out it's the unlikely ones that go unseen (they'd rank as losses).
	s.pass(0, time.Now().Add(budget/2), true, tell(0, 0.5))
	s.rank()
	if len(s.moves) > pegMidMoves {
		s.moves = s.moves[:pegMidMoves]
	}
	if len(s.moves) > n {
		s.pass(1, time.Now().Add(budget/2), false, tell(0.5, 1))
		s.rank()
		s.moves = s.moves[:n]
	}
}

// PegStat is one move's results so far, in a "peg" line. Each line replaces
// the one before it.
type PegStat struct {
	Move   int       `json:"i"`
	Win    float64   `json:"win"` // 0-1
	Spread float64   `json:"spread"`
	Solved bool      `json:"solved"`
	Draws  []float64 `json:"draws"` // per draw, in the order of the "moves" line's draws
}

func (s *pegSolver) stats() []PegStat {
	out := make([]PegStat, len(s.moves))
	for k, m := range s.moves {
		win, spread, solved := m.totals(s.draws)
		st := PegStat{Move: m.index, Win: math.Round(win*1e4) / 1e4, Spread: math.Round(spread*10) / 10, Solved: solved, Draws: make([]float64, len(m.draws))}
		for i, r := range m.draws {
			st.Draws[i] = math.Round(r.win*100) / 100
		}
		out[k] = st
	}
	return out
}
