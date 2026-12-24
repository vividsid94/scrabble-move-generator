package main

// Grading one move for Coach (whiffers/COACH_PLAN.md): how much win chance
// did the move you played give up against the best one? whiffers-api calls
// this when you submit a move in a Coach game, before the move is final.
//
// It uses the same playouts as Ask Wilma (champ_sim.go), with three changes
// that suit comparing one move against the rest:
//
//   - Shared deals. Playout number i deals every candidate the same random
//     tiles, so luck mostly cancels out of the difference between two moves.
//     Std error of that difference (lostErr) comes back with the answer.
//   - Every candidate moves forward together, a batch at a time, and one
//     that's clearly behind the leader is dropped. The move you played is
//     always kept. So running out of time still leaves a fair comparison.
//   - It works with 1 or 2 tiles in the bag too. With an empty bag the
//     opponent's rack is known, so the endgame solver answers instead and
//     the result is in points (endgame: true).
//
// With stopBelow set (the least loss that counts as a mistake), it stops as
// soon as your move is clearly fine (early: true): most good moves don't need
// the full run. A mistake always gets it, because Why (what the better move
// does differently) feeds what Wally says (whiffers-api games/coachTalk.js).
//
// Unlike /champ-moves, a few can run at once: see coachSlots.

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
)

const (
	coachCandidates     = 10
	coachIterations     = 1000
	coachFirstBatch     = 50 // small, so even a slow position finishes one
	coachBatch          = 100
	coachPruneAfter     = 150
	coachPruneMargin    = 3.0 // std errors behind the leader before a move is dropped
	coachEarlyMargin    = 3.0 // std errors clear of stopBelow before stopping early
	coachDefaultSeconds = 8.0
	coachMaxSeconds     = 20.0
	coachMaxAtOnce      = 4
	coachSlotWait       = 10 * time.Second
)

// coachSlots: up to coachMaxAtOnce grades at a time; the rest queue for up
// to coachSlotWait, then get a 503 (the game carries on without a grade).
// Together they share half the cores, like a single Ask Wilma.
var (
	coachSlots  = make(chan struct{}, coachMaxAtOnce)
	coachActive atomic.Int32
)

func coachWorkerCount() int {
	active := int(coachActive.Load())
	if active < 1 {
		active = 1
	}
	n := runtime.NumCPU() / 2 / active
	if n < 2 {
		n = 2
	}
	return n
}

type CoachPlayed struct {
	// One of: tiles placed on the board, tiles exchanged, or neither (a pass).
	Tiles    []MoveTile `json:"tiles,omitempty"`
	Exchange string     `json:"exchange,omitempty"`
}

type CoachGradeRequest struct {
	Rack          string      `json:"rack"`
	Board         [][]string  `json:"board"`
	Unseen        string      `json:"unseen"` // the bag plus the opponent's rack
	MyScore       int         `json:"myScore"`
	OpponentScore int         `json:"opponentScore"`
	Lexicon       string      `json:"lexicon,omitempty"`
	Played        CoachPlayed `json:"played"`
	Iterations    int         `json:"iterations,omitempty"`
	Seconds       float64     `json:"seconds,omitempty"`
	StopBelow     float64     `json:"stopBelow,omitempty"` // win chance lost, 0-1
}

type CoachMove struct {
	Move Move `json:"move"`
	// Win is 0-1. In an endgame: 1, 0.5 or 0 with best play from here.
	Win float64 `json:"win"`
	// Equity is score + leave; StaticRank where that puts it (1 = best, 0 =
	// a pass).
	Equity     float64 `json:"equity"`
	StaticRank int     `json:"staticRank"`
	// Spread is the final score difference, in an endgame only.
	Spread int `json:"spread"`
}

// CoachWhy is what happens after the best move and after yours, on average
// over the same deals.
type CoachWhy struct {
	Best   CoachAfter `json:"best"`
	Played CoachAfter `json:"played"`
	// Std errors of the difference between the two.
	ReplyErr float64 `json:"replyErr"`
	NextErr  float64 `json:"nextErr"`
	// LaneGain is how many more points a game the opponent's reply scores in
	// each lane after yours: rows 0-14, then columns.
	LaneGain [30]float64 `json:"laneGain"`
}

type CoachAfter struct {
	Reply      float64 `json:"reply"`      // points the opponent scores back
	ReplyBingo float64 `json:"replyBingo"` // how often it's a bingo, 0-1
	Next       float64 `json:"next"`       // points you score after that
	NextBingo  float64 `json:"nextBingo"`
	Leaves     float64 `json:"leaves"`
}

type CoachGradeResponse struct {
	Endgame bool      `json:"endgame"`
	Best    CoachMove `json:"best"`
	Played  CoachMove `json:"played"`
	// TopStatic is the best move by score + leave alone, with its sim win chance.
	TopStatic CoachMove `json:"topStatic"`
	// Lost is the win chance given up (0-1), LostErr its standard error.
	Lost    float64 `json:"lost"`
	LostErr float64 `json:"lostErr"`
	// PointsLost: endgames only.
	PointsLost int `json:"pointsLost"`
	// SpreadLost is how many points worse you end up on average (leaves
	// counted), from the same playouts, with its standard error. It tells
	// moves apart when the game's all but won or lost. Not for endgames.
	SpreadLost    float64 `json:"spreadLost"`
	SpreadLostErr float64 `json:"spreadLostErr"`
	// Why is left out for endgames, early answers and the best move itself.
	Why        *CoachWhy `json:"why,omitempty"`
	Early      bool      `json:"early"`      // stopped once it was clearly fine
	Iterations int       `json:"iterations"` // playouts of each move still in at the end
	Incomplete bool      `json:"incomplete"` // ran out of time
	ElapsedMs  int64     `json:"elapsedMs"`
}

func coachTilesKey(tiles []MoveTile) string {
	var keys []string
	for _, t := range tiles {
		if t.IsNew {
			b := ""
			if t.IsBlank {
				b = "?"
			}
			keys = append(keys, strconv.Itoa(t.Row)+","+strconv.Itoa(t.Col)+strings.ToUpper(t.Letter)+b)
		}
	}
	sort.Strings(keys)
	return strings.Join(keys, " ")
}

func newTilesOnly(tiles []MoveTile) []MoveTile {
	var out []MoveTile
	for _, t := range tiles {
		if t.IsNew {
			out = append(out, t)
		}
	}
	return out
}

// findPlayed is the index of the played move among cands (-1: not there).
func findPlayed(cands []champChoice, p CoachPlayed, bd *board.GameBoard) int {
	if p.Exchange != "" {
		want := sortLeaveString(strings.ToUpper(p.Exchange))
		for i := range cands {
			if cands[i].kind == champExchange && sortLeaveString(cands[i].exch) == want {
				return i
			}
		}
		return -1
	}
	for i := range p.Tiles {
		p.Tiles[i].IsNew = true
	}
	want := coachTilesKey(p.Tiles)
	for i := range cands {
		if cands[i].kind == champPlay && len(cands[i].m.Tiles()) >= len(p.Tiles) && coachTilesKey(toDetailedMove(cands[i].m, bd, alph).Tiles) == want {
			return i
		}
	}
	return -1
}

type coachRun struct {
	choice champChoice
	rank   int
	wins   []float64
	spread []float64
	parts  []playoutParts
	out    bool
}

func meanOf(v []float64) float64 {
	s := 0.0
	for _, x := range v {
		s += x
	}
	return s / float64(len(v))
}

// pairedDiff is the mean and standard error of a - b, playout by playout.
func pairedDiff(a, b []float64) (float64, float64) {
	n := min(len(a), len(b))
	if n < 2 {
		return 0, math.Inf(1)
	}
	mean := 0.0
	for i := 0; i < n; i++ {
		mean += a[i] - b[i]
	}
	mean /= float64(n)
	ss := 0.0
	for i := 0; i < n; i++ {
		d := a[i] - b[i] - mean
		ss += d * d
	}
	return mean, math.Sqrt(ss / float64(n-1) / float64(n))
}

func leaderOf(runs []*coachRun) *coachRun {
	var best *coachRun
	for _, r := range runs {
		if !r.out && (best == nil || meanOf(r.wins) > meanOf(best.wins)) {
			best = r
		}
	}
	return best
}

// coachSim plays every run forward together until iterations, the deadline
// or ctx, or until played clearly loses less than stopBelow (0 = never).
func coachSim(ctx context.Context, root *champRoot, runs []*coachRun, played *coachRun, iterations int, deadline time.Time, stopBelow float64) (cut, early bool) {
	workers := make([]*champWorker, coachWorkerCount())
	for i := range workers {
		workers[i] = newChampWorker(root, 1)
	}
	seed := time.Now().UnixNano()
	done := 0
	for done < iterations {
		size := coachBatch
		if done == 0 {
			size = coachFirstBatch
		}
		size = min(size, iterations-done)
		var active []*coachRun
		for _, r := range runs {
			if !r.out {
				active = append(active, r)
			}
		}
		results := make([][]float64, len(active))
		spreads := make([][]float64, len(active))
		parts := make([][]playoutParts, len(active))
		for i := range results {
			results[i] = make([]float64, size)
			spreads[i] = make([]float64, size)
			parts[i] = make([]playoutParts, size)
		}
		var next atomic.Int64
		var stopped atomic.Bool
		var wg sync.WaitGroup
		for _, w := range workers {
			wg.Add(1)
			go func(w *champWorker) {
				defer wg.Done()
				for {
					job := int(next.Add(1)) - 1
					if job >= size*len(active) {
						return
					}
					if ctx.Err() != nil || time.Now().After(deadline) {
						stopped.Store(true)
						return
					}
					it, c := job/len(active), job%len(active)
					// The same seed for every move in this playout: same deal.
					w.rng.Seed(seed + int64(done+it)*7919)
					results[c][it], _ = w.playout(root, &active[c].choice)
					spreads[c][it], parts[c][it] = w.lead, w.parts
				}
			}(w)
		}
		wg.Wait()
		if stopped.Load() {
			return true, false // an unfinished batch isn't a fair comparison: leave it out
		}
		for i, r := range active {
			r.wins = append(r.wins, results[i]...)
			r.spread = append(r.spread, spreads[i]...)
			r.parts = append(r.parts, parts[i]...)
		}
		done += size
		if done >= coachPruneAfter {
			lead := leaderOf(runs)
			if clearlyFine(lead, played, stopBelow) {
				return false, true
			}
			for _, r := range active {
				if r == lead || r == played {
					continue
				}
				if d, se := pairedDiff(lead.wins, r.wins); d > coachPruneMargin*se && d > 0 {
					r.out = true
				}
			}
		}
	}
	return false, false
}

// clearlyFine: played loses less than stopBelow, well clear of the noise. Not
// in a game that's nearly won or lost, where the coach counts points instead.
func clearlyFine(lead, played *coachRun, stopBelow float64) bool {
	if stopBelow <= 0 {
		return false
	}
	if win := meanOf(lead.wins); win < 0.25 || win > 0.97 {
		return false
	}
	if lead == played {
		return true
	}
	d, se := pairedDiff(lead.wins, played.wins)
	return d+coachEarlyMargin*se < stopBelow
}

// whyOf compares what follows the best move and yours, deal by deal.
func whyOf(best, played *coachRun) *CoachWhy {
	n := min(len(best.parts), len(played.parts))
	if n < 2 {
		return nil
	}
	out := &CoachWhy{}
	for _, side := range []struct {
		to    *CoachAfter
		parts []playoutParts
		sign  float64
	}{{&out.Best, best.parts[:n], -1}, {&out.Played, played.parts[:n], 1}} {
		for _, p := range side.parts {
			side.to.Reply += p.reply / float64(n)
			side.to.ReplyBingo += p.replyBingo / float64(n)
			side.to.Next += p.next / float64(n)
			side.to.NextBingo += p.nextBingo / float64(n)
			side.to.Leaves += p.leaves / float64(n)
			if p.lane >= 0 {
				out.LaneGain[p.lane] += side.sign * p.reply / float64(n)
			}
		}
	}
	diffErr := func(of func(playoutParts) float64) float64 {
		a, b := make([]float64, n), make([]float64, n)
		for i := range a {
			a[i], b[i] = of(best.parts[i]), of(played.parts[i])
		}
		_, se := pairedDiff(a, b)
		return se
	}
	out.ReplyErr = diffErr(func(p playoutParts) float64 { return p.reply })
	out.NextErr = diffErr(func(p playoutParts) float64 { return p.next })
	return out
}

func (r *coachRun) toMove(bd *board.GameBoard) CoachMove {
	out := CoachMove{Equity: r.choice.total, StaticRank: r.rank, Win: meanOf(r.wins)}
	if r.choice.kind == champPass {
		out.Move = Move{Position: "Pass", Word: "Pass", Leave: r.choice.leave}
	} else {
		out.Move = champChoiceToMove(r.choice, bd)
	}
	return out
}

func winOfSpread(spread int) float64 {
	switch {
	case spread > 0:
		return 1
	case spread < 0:
		return 0
	}
	return 0.5
}

// coachEndgame: an empty bag, solved for both the best move and yours.
func coachEndgame(ctx context.Context, root *champRoot, cands []champChoice, playedIdx int, isPass bool) (CoachGradeResponse, bool) {
	bd, gd, opp := root.bd, root.gd, string(root.unseen)
	resp := CoachGradeResponse{Endgame: true}
	passChoice := champChoice{kind: champPass, leave: sortLeaveString(root.rack)}

	line, mine, theirs := endgameSearch(ctx, gd, bd, root.rack, opp, root.myScore, root.oppScore, 1, 0, endgameDepthBudget,
		-endgameAlphaBetaInfinity, endgameAlphaBetaInfinity, nil)
	best := &coachRun{choice: passChoice, wins: []float64{0}}
	if len(line) > 0 && line[0].move != nil {
		// By tiles: the two generators don't print a move the same way.
		if i := findPlayed(cands, CoachPlayed{Tiles: newTilesOnly(toDetailedMove(line[0].move, bd, alph).Tiles)}, bd); i >= 0 {
			best = &coachRun{choice: cands[i], rank: i + 1, wins: []float64{0}}
		}
	}
	bestSpread := mine - theirs

	played := &coachRun{choice: passChoice, wins: []float64{0}}
	var fs1, fs2 int
	if isPass {
		_, fs1, fs2 = endgameSearch(ctx, gd, bd, root.rack, opp, root.myScore, root.oppScore, 2, 1, endgameDepthBudget-1,
			-endgameAlphaBetaInfinity, endgameAlphaBetaInfinity, nil)
	} else {
		c := cands[playedIdx]
		played = &coachRun{choice: c, rank: playedIdx + 1, wins: []float64{0}}
		_, fs1, fs2 = evalEndgameCandidate(ctx, gd, bd, root.rack, opp, root.myScore, root.oppScore, 1, endgameDepthBudget,
			-endgameAlphaBetaInfinity, endgameAlphaBetaInfinity, scoredCandidate{move: c.m, detailed: toDetailedMove(c.m, bd, alph), leave: c.leave, total: c.total})
	}
	playedSpread := fs1 - fs2
	// The search is depth-limited, so yours can come out ahead: then yours is best.
	if playedSpread >= bestSpread {
		best, bestSpread = played, playedSpread
	}
	resp.Best, resp.Played = best.toMove(bd), played.toMove(bd)
	resp.TopStatic = resp.Best
	resp.Best.Spread, resp.Best.Win = bestSpread, winOfSpread(bestSpread)
	resp.Played.Spread, resp.Played.Win = playedSpread, winOfSpread(playedSpread)
	resp.Lost = resp.Best.Win - resp.Played.Win
	resp.PointsLost = bestSpread - playedSpread
	return resp, ctx.Err() == nil
}

func coachGradeHandler(w http.ResponseWriter, r *http.Request) {
	setCORSHeaders(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req CoachGradeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	req.Rack, req.Unseen = strings.ToUpper(req.Rack), strings.ToUpper(req.Unseen)
	rackLen, unseenLen := len([]rune(req.Rack)), len([]rune(req.Unseen))
	if rackLen == 0 || rackLen > 7 || unseenLen == 0 || len(req.Played.Tiles) > 7 {
		http.Error(w, "Rack must have 1-7 tiles, and some must be unseen", http.StatusBadRequest)
		return
	}
	if len(req.Board) != 15 {
		http.Error(w, "Board must have 15 rows", http.StatusBadRequest)
		return
	}
	for i := range req.Board {
		if len(req.Board[i]) != 15 {
			http.Error(w, "Each board row must have 15 columns", http.StatusBadRequest)
			return
		}
	}
	gd, _, err := resolveLexicon(req.Lexicon)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	bd := board.MakeBoard(board.CrosswordGameBoard)
	tilesPlayed := 0
	for row := range req.Board {
		for col, tile := range req.Board[row] {
			if tile == "" {
				continue
			}
			if ml, err := alph.Val(tile); err == nil {
				bd.SetLetter(row, col, ml)
				tilesPlayed++
			}
		}
	}
	if tilesPlayed+rackLen+unseenLen != 100 {
		http.Error(w, "Board + rack + unseen must add up to 100 tiles", http.StatusBadRequest)
		return
	}
	bd.TestSetTilesPlayed(tilesPlayed)
	cross_set.GenAllCrossSets(bd, gd, ld)
	bd.UpdateAllAnchors()

	bagLen := max(0, unseenLen-7)
	root := &champRoot{gd: gd, bd: bd, rack: req.Rack, unseen: []rune(req.Unseen), myScore: req.MyScore, oppScore: req.OpponentScore, plies: 2}
	if bagLen <= 14 {
		root.plies = -1
	}
	cands := champCandidates(gd, bd, req.Rack, bagLen)
	isPass := len(req.Played.Tiles) == 0 && req.Played.Exchange == ""
	playedIdx := -1
	if !isPass {
		if playedIdx = findPlayed(cands, req.Played, bd); playedIdx < 0 {
			http.Error(w, "That move isn't possible here", http.StatusBadRequest)
			return
		}
	}

	select {
	case coachSlots <- struct{}{}:
		coachActive.Add(1)
		defer func() { coachActive.Add(-1); <-coachSlots }()
	case <-time.After(coachSlotWait):
		http.Error(w, "The coach is busy", http.StatusServiceUnavailable)
		return
	case <-r.Context().Done():
		return
	}

	seconds := coachDefaultSeconds
	if req.Seconds > 0 {
		seconds = math.Min(req.Seconds, coachMaxSeconds)
	}
	iterations := coachIterations
	if req.Iterations > 0 {
		iterations = min(req.Iterations, 5000)
	}
	start := time.Now()
	budget := time.Duration(seconds * float64(time.Second))
	send := func(resp CoachGradeResponse) {
		resp.ElapsedMs = time.Since(start).Milliseconds()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}

	if bagLen == 0 {
		ctx, cancel := context.WithTimeout(r.Context(), budget)
		defer cancel()
		resp, complete := coachEndgame(ctx, root, cands, playedIdx, isPass)
		resp.Incomplete = !complete
		send(resp)
		return
	}

	var runs []*coachRun
	var played *coachRun
	for i := range cands {
		if i < coachCandidates || i == playedIdx {
			run := &coachRun{choice: cands[i], rank: i + 1}
			runs = append(runs, run)
			if i == playedIdx {
				played = run
			}
		}
	}
	if isPass {
		played = &coachRun{choice: champChoice{kind: champPass, leave: sortLeaveString(req.Rack), total: getLeaveValue(sortLeaveString(req.Rack))}}
		runs = append(runs, played)
	}
	cut, early := coachSim(r.Context(), root, runs, played, iterations, start.Add(budget), req.StopBelow)
	if len(played.wins) == 0 {
		http.Error(w, "The coach ran out of time", http.StatusServiceUnavailable)
		return
	}
	best := leaderOf(runs)
	resp := CoachGradeResponse{Best: best.toMove(bd), Played: played.toMove(bd), TopStatic: runs[0].toMove(bd), Iterations: len(best.wins), Incomplete: cut, Early: early}
	if best != played {
		resp.Lost, resp.LostErr = pairedDiff(best.wins, played.wins)
		resp.SpreadLost, resp.SpreadLostErr = pairedDiff(best.spread, played.spread)
		if !early {
			resp.Why = whyOf(best, played)
		}
	}
	send(resp)
}
