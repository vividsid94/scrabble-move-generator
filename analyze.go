package main

// /analyze: Analysis's one big call. The same playouts as Wilma's ranking
// (champ_sim.go) - win chance after the opponent's reply and your next play,
// or to the end of the game with 14 or fewer in the bag - but:
//
//   - every move is simmed a little at a time, in rounds, and the running
//     numbers are streamed as they come in, so the list can reorder live;
//   - each playout also reports the opponent's reply (already played out
//     either way): its points, whether it's a bingo, the squares it uses and
//     (withReplies, for Lane Iso) the play itself.
//
// Three ways to call it:
//   first look   no `moves`: your top moves by score + leave. Each gets
//                minIterations, then the ones that could still be best get
//                maxIterations (champRank's rule).
//   more         `moves` + `iterations`: exactly those moves, that many more
//                playouts each. The browser adds them to what it has. Also
//                how a move you type in yourself is simmed.
//   repliesOnly  just the opponent's reply, no win chance: much cheaper.
//
// With 1 or 2 tiles in the bag Wilma's method doesn't apply: the win chances
// come from the PEG solver (peg_solver.go), which also picks the first look's
// moves, and the playouts are only for the replies.
//
// The answer is one JSON object per line: {"type":"moves"}, then
// {"type":"round"} lines whose numbers are new since the last one, then
// {"type":"done"} (or {"type":"error"}, if the wait for a free slot ran out).
// The PEG solver adds {"type":"progress"} lines before "moves", and
// {"type":"peg"} lines, each replacing the one before.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
	macondomove "github.com/domino14/macondo/move"
	"github.com/domino14/word-golib/kwg"
)

type AnalyzeMoveTile struct {
	Row     int    `json:"row"`
	Col     int    `json:"col"`
	Letter  string `json:"letter"`
	IsBlank bool   `json:"isBlank"`
}

// AnalyzeMove names one of your moves: the tiles it puts down, or the
// tiles it exchanges.
type AnalyzeMove struct {
	Tiles    []AnalyzeMoveTile `json:"tiles,omitempty"`
	Exchange string            `json:"exchange,omitempty"`
}

type AnalyzeRequest struct {
	Rack          string        `json:"rack"`
	Board         [][]string    `json:"board"`
	Unseen        string        `json:"unseen"` // the bag plus the opponent's rack
	MyScore       int           `json:"myScore"`
	OpponentScore int           `json:"opponentScore"`
	Lexicon       string        `json:"lexicon,omitempty"`
	Moves         []AnalyzeMove `json:"moves,omitempty"`
	Iterations    int           `json:"iterations,omitempty"` // with moves: playouts each
	RepliesOnly   bool          `json:"repliesOnly,omitempty"`
	WithReplies   bool          `json:"withReplies,omitempty"`
}

const (
	analyzeCandidates  = 10
	analyzeMinIter     = champDefaultMinIter
	analyzeMaxIter     = champDefaultMaxIter
	analyzeRepliesIter = 500 // repliesOnly, per move
	analyzeMaxExtra    = 5000
	analyzeMaxMoves    = 20
	analyzeRound       = 100 // playouts per move per round
	analyzeSeconds     = 15.0
	analyzeEvery       = 700 * time.Millisecond // between streamed lines
	analyzeSlotWait    = 20 * time.Second
	pegShortSeconds    = 4.0 // picking the moves to solve
	pegDeepSeconds     = 9.0 // solving them
)

type replyKey struct {
	position, word string
	score          int
}

// analyzeTally is what some playouts of one move added up to.
type analyzeTally struct {
	n       int
	win     float64
	opp     int // reply points
	bingos  int
	squares [225]int32 // how many replies put a tile here
	replies map[replyKey]int
}

func (t *analyzeTally) add(o *analyzeTally) {
	t.n += o.n
	t.win += o.win
	t.opp += o.opp
	t.bingos += o.bingos
	for i, v := range o.squares {
		t.squares[i] += v
	}
	if len(o.replies) > 0 && t.replies == nil {
		t.replies = make(map[replyKey]int, len(o.replies))
	}
	for k, v := range o.replies {
		t.replies[k] += v
	}
}

// addReply counts the opponent's play; bd is the board before it's played.
func (t *analyzeTally) addReply(bd *board.GameBoard, m *macondomove.Move, withPlay bool) {
	t.opp += m.Score()
	if m.TilesPlayed() == 7 {
		t.bingos++
	}
	row, col, down := m.CoordsAndVertical()
	var word strings.Builder
	for i, l := range m.Tiles() {
		r, c := row, col+i
		if down {
			r, c = row+i, col
		}
		if l != 0 {
			t.squares[r*15+c]++
		} else {
			l = bd.GetLetter(r, c)
		}
		if withPlay {
			word.WriteString(l.UserVisible(alph, false))
		}
	}
	if withPlay {
		if t.replies == nil {
			t.replies = map[replyKey]int{}
		}
		t.replies[replyKey{positionLabel(row, col, down), word.String(), m.Score()}]++
	}
}

func positionLabel(row, col int, down bool) string {
	return macondomove.ToBoardGameCoords(row, col, down)
}

// AnalyzeStat is one move's new numbers in a round line; the browser adds
// them up.
type AnalyzeStat struct {
	Move    int      `json:"i"` // index into the "moves" line
	N       int      `json:"n"`
	Win     *float64 `json:"win,omitempty"` // sum of win chances (0-1 each)
	Opp     int      `json:"opp"`           // sum of reply points
	Bingos  int      `json:"bingos"`
	Squares [][2]int `json:"squares"`           // [row*15+col, replies]
	Replies [][4]any `json:"replies,omitempty"` // [position, word, points, times]
}

func (t *analyzeTally) stat(i int, repliesOnly bool) AnalyzeStat {
	s := AnalyzeStat{Move: i, N: t.n, Opp: t.opp, Bingos: t.bingos, Squares: [][2]int{}}
	if !repliesOnly {
		win := math.Round(t.win*1e4) / 1e4
		s.Win = &win
	}
	for q, v := range t.squares {
		if v > 0 {
			s.Squares = append(s.Squares, [2]int{q, int(v)})
		}
	}
	for k, v := range t.replies {
		s.Replies = append(s.Replies, [4]any{k.position, k.word, k.score, v})
	}
	return s
}

// analyzeSim is one request's sims.
type analyzeSim struct {
	root        *champRoot
	workers     []*champWorker
	cands       []champChoice
	totals      []analyzeTally // without squares or replies: just for deciding
	fresh       []analyzeTally // since the last line sent
	withReplies bool
	deadline    time.Time
	ctx         context.Context
}

func (s *analyzeSim) stopped() bool {
	return s.ctx.Err() != nil || time.Now().After(s.deadline)
}

// round adds n playouts to each of the picked moves, shared out over all the
// workers in small chunks.
func (s *analyzeSim) round(picked []int, n int) {
	const chunk = 5
	per := (n + chunk - 1) / chunk
	var next atomic.Int64
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, w := range s.workers {
		wg.Add(1)
		go func(w *champWorker) {
			defer wg.Done()
			tallies := make([]analyzeTally, len(picked))
			for {
				job := int(next.Add(1)) - 1
				if job >= per*len(picked) || s.stopped() {
					break
				}
				k := job % len(picked) // every move in turn, so a cut-off round stays even
				t := &tallies[k]
				w.onReply = func(m *macondomove.Move) { t.addReply(w.bd, m, s.withReplies) }
				count := min(chunk, n-(job/len(picked))*chunk)
				for i := 0; i < count; i++ {
					win, _ := w.playout(s.root, &s.cands[picked[k]])
					t.win += win
					t.n++
				}
			}
			w.onReply = nil
			mu.Lock()
			defer mu.Unlock()
			for k := range tallies {
				i := picked[k]
				s.fresh[i].add(&tallies[k])
				s.totals[i].n += tallies[k].n
				s.totals[i].win += tallies[k].win
			}
		}(w)
	}
	wg.Wait()
}

// contenders are the moves that could still be the best (champRank's
// pruning, against the current leader).
func (s *analyzeSim) contenders() []int {
	spread, tiles := s.root.myScore-s.root.oppScore, len(s.root.unseen)
	win := func(i int) float64 { return s.totals[i].win / math.Max(1, float64(s.totals[i].n)) }
	bp := func(i int) float64 { return bogopoints(win(i), s.cands[i].total, spread, tiles) }
	best := 0
	for i := range s.cands {
		if win(i) > win(best) {
			best = i
		}
	}
	margin := 1.96 * 35 / math.Sqrt(analyzeMinIter)
	var in []int
	for i := range s.cands {
		if i == best || bp(i)+margin > bp(best) {
			in = append(in, i)
		}
	}
	if len(in) == 1 {
		return nil
	}
	return in
}

// boardFromRequest builds a board (blanks in lower case) and counts its tiles.
func boardFromRequest(gd *kwg.KWG, rows [][]string) (*board.GameBoard, int, error) {
	if len(rows) != 15 {
		return nil, 0, fmt.Errorf("Board must have 15 rows")
	}
	bd := board.MakeBoard(board.CrosswordGameBoard)
	tiles := 0
	for r := range rows {
		if len(rows[r]) != 15 {
			return nil, 0, fmt.Errorf("Each board row must have 15 columns")
		}
		for c, tile := range rows[r] {
			if tile == "" {
				continue
			}
			if ml, err := alph.Val(tile); err == nil {
				bd.SetLetter(r, c, ml)
				tiles++
			}
		}
	}
	bd.TestSetTilesPlayed(tiles)
	cross_set.GenAllCrossSets(bd, gd, ld)
	bd.UpdateAllAnchors()
	return bd, tiles, nil
}

// placementKey identifies a play by the tiles it puts down.
func placementKey(tiles []AnalyzeMoveTile) string {
	parts := make([]string, 0, len(tiles))
	for _, t := range tiles {
		l := strings.ToUpper(t.Letter)
		if t.IsBlank {
			l = strings.ToLower(l)
		}
		parts = append(parts, fmt.Sprintf("%d,%d,%s", t.Row, t.Col, l))
	}
	sort.Strings(parts)
	return strings.Join(parts, "|")
}

func choicePlacement(c *champChoice) []AnalyzeMoveTile {
	row, col, down := c.m.CoordsAndVertical()
	var out []AnalyzeMoveTile
	for i, l := range c.m.Tiles() {
		if l == 0 {
			continue
		}
		r, k := row, col+i
		if down {
			r, k = row+i, col
		}
		out = append(out, AnalyzeMoveTile{Row: r, Col: k, Letter: l.UserVisible(alph, false), IsBlank: l.IsBlanked()})
	}
	return out
}

// pickMoves finds the asked-for moves among everything you can play.
func pickMoves(all []champChoice, asked []AnalyzeMove) ([]champChoice, error) {
	byKey := make(map[string]int, len(all))
	for i := range all {
		switch all[i].kind {
		case champPlay:
			byKey[placementKey(choicePlacement(&all[i]))] = i
		case champExchange:
			byKey["x"+sortLeaveString(all[i].exch)] = i
		}
	}
	out := make([]champChoice, 0, len(asked))
	for _, a := range asked {
		key := placementKey(a.Tiles)
		if a.Exchange != "" {
			key = "x" + sortLeaveString(strings.ToUpper(a.Exchange))
		}
		i, ok := byKey[key]
		if !ok {
			return nil, fmt.Errorf("That move can't be played here")
		}
		out = append(out, all[i])
	}
	return out, nil
}

func analyzeHandler(w http.ResponseWriter, r *http.Request) {
	setCORSHeaders(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	bad := func(msg string) { http.Error(w, msg, http.StatusBadRequest) }
	var req AnalyzeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		bad("Invalid JSON")
		return
	}
	req.Rack, req.Unseen = strings.ToUpper(req.Rack), strings.ToUpper(req.Unseen)
	unseen := []rune(req.Unseen)
	bagLen := len(unseen) - 7
	if len(req.Rack) == 0 || len(req.Rack) > 7 {
		bad("Rack must have 1-7 tiles")
		return
	}
	if bagLen < 1 {
		bad("The bag is empty - use the endgame solver")
		return
	}
	if len(req.Moves) > analyzeMaxMoves {
		bad(fmt.Sprintf("Up to %d moves", analyzeMaxMoves))
		return
	}
	gd, lexiconName, err := resolveLexicon(req.Lexicon)
	if err != nil {
		bad(err.Error())
		return
	}
	bd, tilesPlayed, err := boardFromRequest(gd, req.Board)
	if err != nil {
		bad(err.Error())
		return
	}
	if tilesPlayed+len(req.Rack)+len(unseen) != 100 {
		bad("Board + rack + unseen must add up to 100 tiles")
		return
	}
	repliesOnly := req.RepliesOnly || bagLen <= pegMaxBag
	usePeg := !req.RepliesOnly && bagLen <= pegMaxBag

	cands := champCandidates(gd, bd, req.Rack, bagLen)
	if len(req.Moves) > 0 {
		if cands, err = pickMoves(cands, req.Moves); err != nil {
			bad(err.Error())
			return
		}
	} else if limit := map[bool]int{true: pegQuickMoves, false: analyzeCandidates}[usePeg]; len(cands) > limit {
		cands = cands[:limit]
	}

	root := &champRoot{gd: gd, bd: bd, rack: req.Rack, unseen: unseen, myScore: req.MyScore, oppScore: req.OpponentScore, plies: 2}
	switch {
	case repliesOnly:
		root.plies = 1
	case bagLen <= 14:
		root.plies = -1
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	enc := json.NewEncoder(w)
	flusher, _ := w.(http.Flusher)
	send := func(v any) {
		enc.Encode(v)
		if flusher != nil {
			flusher.Flush()
		}
	}
	sendMoves := func(draws [][2]any) {
		moves := make([]Move, len(cands))
		for i := range cands {
			moves[i] = champChoiceToMove(cands[i], bd)
		}
		line := map[string]any{"type": "moves", "moves": moves, "repliesOnly": repliesOnly, "plies": root.plies, "lexicon": lexiconName}
		if usePeg {
			line["peg"], line["draws"] = true, draws
		}
		send(line)
	}
	// The list goes out before any simming, so it shows at once.
	if !usePeg {
		sendMoves(nil)
	}

	// One sim at a time, shared with the rest of Wilma.
	select {
	case champSlot <- struct{}{}:
		defer func() { <-champSlot }()
	case <-time.After(analyzeSlotWait):
		send(map[string]any{"type": "error", "error": "Wilma is busy with another position - try again in a few seconds"})
		return
	case <-r.Context().Done():
		return
	}

	start := time.Now()
	sent := start
	var peg *pegSolver
	if usePeg {
		peg = newPegSolver(r.Context(), root, cands, champWorkerCount())
		if len(req.Moves) == 0 {
			peg.shortlist(analyzeCandidates, time.Duration(pegShortSeconds*float64(time.Second)), func(done float64) {
				if time.Since(sent) >= analyzeEvery {
					sent = time.Now()
					send(map[string]any{"type": "progress", "progress": math.Round(300*done) / 1000})
				}
			})
			chosen := make([]champChoice, len(peg.moves))
			for i, m := range peg.moves {
				chosen[i], m.index = m.choice, i
			}
			cands = chosen
		} else {
			peg.pass(0, time.Now().Add(2*time.Second), false, nil)
		}
		if r.Context().Err() != nil {
			return
		}
		draws := make([][2]any, len(peg.draws))
		for i, d := range peg.draws {
			draws[i] = [2]any{d.tiles, d.ways}
		}
		sendMoves(draws)
	}
	sendPeg := func(progress float64) {
		sent = time.Now()
		send(map[string]any{"type": "peg", "results": peg.stats(), "progress": math.Round(progress*1000) / 1000, "elapsedMs": time.Since(start).Milliseconds()})
	}
	sim := &analyzeSim{
		root: root, cands: cands, totals: make([]analyzeTally, len(cands)), fresh: make([]analyzeTally, len(cands)),
		withReplies: req.WithReplies, deadline: time.Now().Add(time.Duration(analyzeSeconds * float64(time.Second))), ctx: r.Context(),
	}
	for i := 0; i < champWorkerCount(); i++ {
		sim.workers = append(sim.workers, newChampWorker(root, start.UnixNano()+int64(i)*7919))
	}

	flush := func(progress float64, force bool) {
		if !force && time.Since(sent) < analyzeEvery {
			return
		}
		sent = time.Now()
		var stats []AnalyzeStat
		for i := range sim.fresh {
			if sim.fresh[i].n > 0 {
				stats = append(stats, sim.fresh[i].stat(i, repliesOnly))
				sim.fresh[i] = analyzeTally{}
			}
		}
		if len(stats) == 0 {
			return
		}
		byTime := time.Since(start).Seconds() / analyzeSeconds
		if usePeg {
			byTime = 0
		}
		send(map[string]any{
			"type": "round", "stats": stats, "elapsedMs": time.Since(start).Milliseconds(),
			"progress": math.Round(math.Min(1, math.Max(progress, byTime))*1000) / 1000,
		})
	}
	// run gives each picked move n playouts; the bar goes from `from` to `to`.
	run := func(picked []int, n int, from, to float64) {
		for done := 0; done < n && len(picked) > 0 && !sim.stopped(); {
			step := min(analyzeRound, n-done)
			sim.round(picked, step)
			done += step
			flush(from+(to-from)*float64(done)/float64(n), false)
		}
	}
	everyone := make([]int, len(cands))
	for i := range everyone {
		everyone[i] = i
	}
	switch {
	case usePeg && len(peg.moves) == 0:
	case usePeg:
		sendPeg(0.3)
		sim.deadline = time.Now().Add(3 * time.Second)
		run(everyone, analyzeRepliesIter, 0.3, 0.4)
		flush(0.4, true)
		peg.pass(pegMaxPly, time.Now().Add(time.Duration(pegDeepSeconds*float64(time.Second))), false, func(done, all int) {
			if time.Since(sent) >= analyzeEvery {
				sendPeg(0.4 + 0.6*float64(done)/float64(all))
			}
		})
		sendPeg(1)
	case len(req.Moves) > 0:
		n := req.Iterations
		if n <= 0 {
			n = analyzeMinIter
		}
		run(everyone, min(n, analyzeMaxExtra), 0, 1)
	case repliesOnly:
		run(everyone, analyzeRepliesIter, 0, 1)
	default:
		run(everyone, analyzeMinIter, 0, 0.7)
		if !sim.stopped() {
			run(sim.contenders(), analyzeMaxIter-analyzeMinIter, 0.7, 1)
		}
	}
	if r.Context().Err() != nil {
		return
	}
	flush(1, true)
	send(map[string]any{"type": "done", "elapsedMs": time.Since(start).Milliseconds(), "timedOut": !usePeg && time.Now().After(sim.deadline)})
	total := 0
	for i := range sim.totals {
		total += sim.totals[i].n
	}
	log.Printf("analyze: %d moves, %d playouts, bag %d, %s", len(cands), total, bagLen, time.Since(start).Round(time.Millisecond))
}
