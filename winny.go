package main

// Winny: the defense bot (whiffers FILM_ROOM_PLAN.md). Each turn she takes
// Wally's best few moves, sims what the opponent would score in reply to
// each (the same sims as Ask Wilma (defense) / bulk-move-gen: a random
// opponent rack from the unseen tiles, the opponent plays its best static
// move), and plays the move that gives the least away - within a cap on
// how much score + leave she'll sacrifice for it. With the bag empty she
// runs the endgame solver (Wally never does: he keeps Quackle's static
// empty-bag equity).
//
// One defense number per candidate:  D = average reply + BingoWeight x bingo %
// Pick:                               static equity - Weight x D
// over the candidates within MaxBehind of the best static equity.

import (
	"context"
	"encoding/json"
	"math"
	"math/rand"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
	macondomove "github.com/domino14/macondo/move"
	"github.com/domino14/macondo/movegen"
	"github.com/domino14/word-golib/kwg"
)

type WinnyConfig struct {
	Sims        int     // opponent racks per candidate
	Candidates  int     // most candidates considered
	MaxBehind   float64 // never more than this much static equity behind the best
	Weight      float64 // how much defense counts against equity (w)
	BingoWeight float64 // extra points per 1% opponent bingo chance (beta)
	NoSolver    bool    // tuning only: rank empty-bag turns like Wally
	// Explore: the "You (as Winny)" Film Room mode - Sid picks the move, so
	// return the candidate table untilted and in Wally's order, unpicked.
	Explore bool
	// Algo: "" (the formula above), or "sid1"/"sid2" (Sid's rules, winny_sid.go).
	Algo string
	// FirstTurn: this is her first move of the game (tuning: sid5).
	FirstTurn bool
}

// winnyExplore: the wider table Sid picks from (his limits are part of what
// we're learning, so show more than Winny considers).
var winnyExplore = WinnyConfig{Sims: 1000, Candidates: 10, MaxBehind: 25, Weight: 1, Explore: true}

// Weight 0.6 (2026-12-12): W0.6 went 121-78-1 (60.8%) vs Wally over 200
// games, the best of the formulas tried, and about 1s a move - as strong as
// the sid rule sets (sid10 59.8%) at a third of the time.
var winnyDefault = WinnyConfig{Sims: 1000, Candidates: 10, MaxBehind: 12, Weight: 0.6, BingoWeight: 0.3}

// winnyTilt: slightly less defensive when behind, and Wally's pick when
// far behind late on.
func winnyTilt(cfg WinnyConfig, lead, bagLen int) (weight, maxBehind float64) {
	weight, maxBehind = cfg.Weight, cfg.MaxBehind
	switch {
	case lead <= -80 && bagLen < 30:
		return 0, 0
	case lead <= -40:
		return weight * 0.7, math.Min(maxBehind, 8)
	}
	return weight, maxBehind
}

// WinnyCandidate is one option Winny weighed, with its defense numbers.
type WinnyCandidate struct {
	choice     champChoice
	Sims       int
	AvgReply   float64
	BingoPct   float64
	Defense    float64
	Value      float64 // static equity - weight x defense
	staticRank int
}

type winnyTurn struct {
	choice     champChoice
	candidates []WinnyCandidate // sorted by Value, best first; empty for solver/static turns
	how        string           // "defense" | "static" | "solver"
	// Tuning (sid1): which rule chose the move, the equity it gave up
	// against Wally's best, and the opponent average it saved against that
	// move (both 0 when it is Wally's move).
	rule          string
	behind, saved float64
}

// winnyPick chooses Winny's move. unseen is the bag plus the opponent's
// rack (with the bag empty it is exactly the opponent's rack).
func winnyPick(gd *kwg.KWG, bd *board.GameBoard, rack string, unseen []rune, myScore, oppScore, bagLen, scoreless int, cfg WinnyConfig, rng *rand.Rand) winnyTurn {
	if strings.HasPrefix(cfg.Algo, "sid") {
		return winnyPickSid1(gd, bd, rack, unseen, myScore, oppScore, bagLen, scoreless, cfg, rng)
	}
	if bagLen == 0 {
		if !cfg.NoSolver {
			return winnyEndgame(gd, bd, rack, string(unseen), myScore, oppScore, scoreless)
		}
		gen := movegen.NewGordonGenerator(gd, bd, ld)
		return winnyTurn{choice: champStaticBest(gen, rack, 0, rackPointValue(string(unseen))), how: "static"}
	}

	cands := champCandidates(gd, bd, rack, bagLen)
	if len(cands) == 0 {
		return winnyTurn{choice: champChoice{kind: champPass, leave: sortLeaveString(rack)}, how: "static"}
	}
	weight, maxBehind := winnyTilt(cfg, myScore-oppScore, bagLen)
	if cfg.Explore {
		weight, maxBehind = cfg.Weight, cfg.MaxBehind
	}
	if weight == 0 {
		return winnyTurn{choice: cands[0], how: "static"}
	}
	var pool []champChoice
	for _, c := range cands {
		if c.total < cands[0].total-maxBehind || len(pool) >= cfg.Candidates {
			break
		}
		pool = append(pool, c)
	}
	if len(pool) == 1 {
		return winnyTurn{choice: pool[0], how: "static"}
	}

	var stats []WinnyCandidate
	if cfg.Explore && cfg.Sims == 0 {
		// The list alone, shown while the sims run.
		for _, c := range pool {
			stats = append(stats, WinnyCandidate{choice: c})
		}
	} else {
		stats = winnyDefense(gd, bd, pool, unseen, bagLen, cfg.Sims, rng)
	}
	for i := range stats {
		s := &stats[i]
		s.staticRank = i + 1
		s.Defense = s.AvgReply + cfg.BingoWeight*s.BingoPct
		s.Value = s.choice.total - weight*s.Defense
	}
	if !cfg.Explore {
		sort.SliceStable(stats, func(i, j int) bool { return stats[i].Value > stats[j].Value })
	}
	return winnyTurn{choice: stats[0].choice, candidates: stats, how: "defense"}
}

// winnyDefense sims every candidate against the same opponent racks.
func winnyDefense(gd *kwg.KWG, root *board.GameBoard, pool []champChoice, unseen []rune, bagLen, sims int, rng *rand.Rand) []WinnyCandidate {
	positions := make([]defensePosition, len(pool))
	for i, c := range pool {
		bd := root.Copy()
		replyBag := bagLen
		if c.kind == champPlay {
			bd.PlayMove(c.m)
			cross_set.UpdateCrossSetsForMove(bd, c.m, gd, ld)
			replyBag -= len([]rune(usedTilesOf(c.m)))
		}
		// Only her leave is known; her draw isn't.
		positions[i] = defensePosition{bd: bd, replyBag: max(replyBag, 0), myPoints: rackPointValue(c.leave)}
	}
	tallies := defenseSims(gd, positions, unseen, sims, rng)
	out := make([]WinnyCandidate, len(pool))
	for i, t := range tallies {
		out[i] = WinnyCandidate{choice: pool[i], Sims: t.Sims}
		if t.Sims > 0 {
			out[i].AvgReply = float64(t.ScoreSum) / float64(t.Sims)
			out[i].BingoPct = 100 * float64(t.Bingos) / float64(t.Sims)
		}
	}
	return out
}

// defensePosition: the board after one candidate move, how many tiles the
// bag will hold when the opponent replies, and what the mover's rack is
// worth to them if the bag is empty by then.
type defensePosition struct {
	bd       *board.GameBoard
	replyBag int
	myPoints int
}

type defenseTally struct {
	Sims     int `json:"sims"`
	ScoreSum int `json:"scoreSum"`
	Bingos   int `json:"bingos"`
}

// defenseSims deals `sims` random opponent racks from the unseen tiles and,
// for every position, has the opponent play its best static move on each.
// Every position gets the SAME racks (common random numbers), so the
// differences between positions come from the board, not the luck of the
// draw. Spread across half the cores.
func defenseSims(gd *kwg.KWG, positions []defensePosition, unseen []rune, sims int, rng *rand.Rand) []defenseTally {
	rackSize := min(7, len(unseen))
	racks := make([]string, sims)
	shuffled := make([]rune, len(unseen))
	for i := range racks {
		copy(shuffled, unseen)
		for k := 0; k < rackSize; k++ { // partial Fisher-Yates: first rackSize tiles
			j := k + rng.Intn(len(shuffled)-k)
			shuffled[k], shuffled[j] = shuffled[j], shuffled[k]
		}
		racks[i] = string(shuffled[:rackSize])
	}

	out := make([]defenseTally, len(positions))
	workers := champWorkerCount()
	type job struct{ pos, from, to int }
	jobs := make(chan job)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var bd *board.GameBoard
			var gen *movegen.GordonGenerator
			for jb := range jobs {
				p := positions[jb.pos]
				if bd == nil {
					bd = p.bd.Copy()
					gen = movegen.NewGordonGenerator(gd, bd, ld)
				} else {
					bd.CopyFrom(p.bd)
				}
				score, bingos := 0, 0
				for _, r := range racks[jb.from:jb.to] {
					reply := champStaticBest(gen, r, p.replyBag, p.myPoints)
					score += reply.score
					if reply.kind == champPlay && len([]rune(usedTilesOf(reply.m))) == 7 {
						bingos++
					}
				}
				mu.Lock()
				out[jb.pos].Sims += jb.to - jb.from
				out[jb.pos].ScoreSum += score
				out[jb.pos].Bingos += bingos
				mu.Unlock()
			}
		}()
	}
	chunk := max((sims+workers-1)/workers, 1)
	for pi := range positions {
		for from := 0; from < sims; from += chunk {
			jobs <- job{pi, from, min(from+chunk, sims)}
		}
	}
	close(jobs)
	wg.Wait()
	return out
}

// winnyEndgameBudget caps one solver call; past it the search finishes
// greedily (endgameSearch's own fallback).
const winnyEndgameBudget = 10 * time.Second

func winnyEndgame(gd *kwg.KWG, bd *board.GameBoard, rack, oppRack string, myScore, oppScore, scoreless int) winnyTurn {
	gen := movegen.NewGordonGenerator(gd, bd, ld)
	static := champStaticBest(gen, rack, 0, rackPointValue(oppRack))
	if oppRack == "" {
		return winnyTurn{choice: static, how: "static"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), winnyEndgameBudget)
	defer cancel()
	line, _, _ := endgameSearch(ctx, gd, bd.Copy(), rack, oppRack, myScore, oppScore, 1, scoreless, endgameDepthBudget,
		-endgameAlphaBetaInfinity, endgameAlphaBetaInfinity, nil)
	if len(line) == 0 {
		return winnyTurn{choice: static, how: "static"}
	}
	m := line[0].move
	if m == nil || m.Action() != macondomove.MoveTypePlay {
		return winnyTurn{choice: champChoice{kind: champPass, leave: sortLeaveString(rack)}, how: "solver"}
	}
	return winnyTurn{choice: playChoice(m, rack, 0, rackPointValue(oppRack)), how: "solver"}
}

// --- /winny-move: one Winny turn for a server-run game (the Film Room) -------

type WinnyMoveRequest struct {
	Rack  string     `json:"rack"`
	Board [][]string `json:"board"`
	// Unseen: the bag plus the opponent's rack ('?' for blanks). With the
	// bag empty it is exactly the opponent's rack.
	Unseen        string `json:"unseen"`
	MyScore       int    `json:"myScore"`
	OpponentScore int    `json:"opponentScore"`
	ScorelessRun  int    `json:"scorelessRun"`
	Lexicon       string `json:"lexicon,omitempty"`
	// Explore: return the wider candidate table in Wally's order for a
	// person to pick from (the move returned is then just Wally's).
	Explore bool `json:"explore,omitempty"`
	// ListOnly (with Explore): just the candidate list, no sims - quick, so
	// the page can show it while the sims run.
	ListOnly bool `json:"listOnly,omitempty"`
	// Sims (with Explore): opponent racks per move this call (default 1000,
	// at most 1000) - the Film Room asks in batches to show the numbers live.
	Sims int `json:"sims,omitempty"`
}

type WinnyMoveCandidate struct {
	Move       Move    `json:"move"`
	AvgReply   float64 `json:"avgReply"`
	BingoPct   float64 `json:"bingoPct"`
	Defense    float64 `json:"defense"`
	Value      float64 `json:"value"`
	Sims       int     `json:"sims"`
	StaticRank int     `json:"staticRank"`
	Equity     float64 `json:"equity"` // score + leave value (Wally's ranking)
	Leave      string  `json:"leave"`
}

type WinnyMoveResponse struct {
	// Action: "play" | "exchange" | "pass".
	Action string `json:"action"`
	Move   *Move  `json:"move,omitempty"`
	// How: "defense" (sims) | "static" (Wally's move) | "solver" (endgame).
	How        string               `json:"how"`
	Candidates []WinnyMoveCandidate `json:"candidates"`
	ElapsedMs  int64                `json:"elapsedMs"`
	Lexicon    string               `json:"lexicon,omitempty"`
}

func round2(x float64) float64 { return math.Round(x*100) / 100 }

// One Winny turn at a time (each one already uses half the cores).
var winnySlot = make(chan struct{}, 1)

func winnyMoveHandler(w http.ResponseWriter, r *http.Request) {
	setCORSHeaders(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req WinnyMoveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	req.Rack = strings.ToUpper(req.Rack)
	req.Unseen = strings.ToUpper(req.Unseen)
	rackLen, unseenLen := len([]rune(req.Rack)), len([]rune(req.Unseen))
	if rackLen == 0 || rackLen > 7 {
		http.Error(w, "Rack must be 1-7 tiles", http.StatusBadRequest)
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
	gd, lexiconName, err := resolveLexicon(req.Lexicon)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	bd := board.MakeBoard(board.CrosswordGameBoard)
	tilesPlayed := 0
	for row := 0; row < 15; row++ {
		for col := 0; col < 15; col++ {
			if tile := req.Board[row][col]; tile != "" {
				if ml, err := alph.Val(tile); err == nil {
					bd.SetLetter(row, col, ml)
					tilesPlayed++
				}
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

	select {
	case winnySlot <- struct{}{}:
		defer func() { <-winnySlot }()
	case <-time.After(20 * time.Second):
		http.Error(w, "Winny is busy - try again in a few seconds", http.StatusServiceUnavailable)
		return
	case <-r.Context().Done():
		return
	}

	start := time.Now()
	bagLen := max(unseenLen-7, 0)
	style := EngineStyles["winny"]
	if req.Explore {
		sims := 1000
		if req.ListOnly {
			sims = 0
		} else if req.Sims > 0 {
			sims = min(req.Sims, 1000)
		}
		style = exploreStyle(sims)
	}
	pos := EnginePosition{
		Lexicon: gd, Board: bd, Rack: req.Rack, Unseen: []rune(req.Unseen),
		MyScore: req.MyScore, OppScore: req.OpponentScore, BagLen: bagLen, ScorelessRun: req.ScorelessRun,
	}
	result := Analyse(pos, style, rand.New(rand.NewSource(time.Now().UnixNano())))
	if req.Explore {
		result = result.EquityOrder()
	}

	best := result.Moves[0]
	resp := WinnyMoveResponse{How: result.How, Action: best.Action, Move: best.Move, Candidates: []WinnyMoveCandidate{}, Lexicon: lexiconName}
	if result.How == "defense" {
		for _, m := range result.Moves {
			resp.Candidates = append(resp.Candidates, WinnyMoveCandidate{
				Move: *m.Move, AvgReply: round2(m.Parts.AvgReply), BingoPct: round2(m.Parts.BingoPct),
				Defense: round2(m.Parts.Defense), Value: round2(m.Total), Sims: m.Parts.Sims, StaticRank: m.EquityRank,
				Equity: round2(m.Parts.Equity), Leave: m.Keep,
			})
		}
	}
	resp.ElapsedMs = time.Since(start).Milliseconds()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// --- /defense-sim: Ask Wilma (defense) ----------------------------------------
//
// One request sims every move on the list (the board after each one) against
// the same opponent racks and returns running tallies; the page asks again
// for more until it has enough, so a whole run is a handful of requests.

type DefenseSimPosition struct {
	Board [][]string `json:"board"` // the board after the move
	Used  int        `json:"used"`  // tiles the move takes from the rack (0 for an exchange)
	Leave string     `json:"leave"` // the mover's rack after the move
}

type DefenseSimRequest struct {
	Positions []DefenseSimPosition `json:"positions"`
	// Unseen: the bag plus the opponent's rack, as seen by the mover.
	Unseen  string `json:"unseen"`
	Sims    int    `json:"sims"`
	Lexicon string `json:"lexicon,omitempty"`
}

type DefenseSimResponse struct {
	Positions []defenseTally `json:"positions"`
	ElapsedMs int64          `json:"elapsedMs"`
	Lexicon   string         `json:"lexicon,omitempty"`
}

const (
	defenseSimDefault      = 200
	defenseSimMax          = 500
	defenseSimMaxPositions = 15
)

var defenseSlot = make(chan struct{}, 1)

func defenseSimHandler(w http.ResponseWriter, r *http.Request) {
	setCORSHeaders(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req DefenseSimRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	if len(req.Positions) == 0 || len(req.Positions) > defenseSimMaxPositions {
		http.Error(w, "Send 1-15 positions", http.StatusBadRequest)
		return
	}
	unseen := []rune(strings.ToUpper(strings.ReplaceAll(req.Unseen, " ", "")))
	if len(unseen) == 0 {
		http.Error(w, "Nothing unseen to deal from", http.StatusBadRequest)
		return
	}
	sims := req.Sims
	if sims <= 0 {
		sims = defenseSimDefault
	}
	sims = min(sims, defenseSimMax)
	gd, lexiconName, err := resolveLexicon(req.Lexicon)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	bagNow := max(len(unseen)-7, 0)
	positions := make([]defensePosition, len(req.Positions))
	for i, p := range req.Positions {
		if len(p.Board) != 15 {
			http.Error(w, "Each board must have 15 rows", http.StatusBadRequest)
			return
		}
		bd := board.MakeBoard(board.CrosswordGameBoard)
		tilesPlayed := 0
		for row := 0; row < 15; row++ {
			if len(p.Board[row]) != 15 {
				http.Error(w, "Each board row must have 15 columns", http.StatusBadRequest)
				return
			}
			for col := 0; col < 15; col++ {
				if tile := p.Board[row][col]; tile != "" {
					if ml, err := alph.Val(tile); err == nil {
						bd.SetLetter(row, col, ml)
						tilesPlayed++
					}
				}
			}
		}
		bd.TestSetTilesPlayed(tilesPlayed)
		cross_set.GenAllCrossSets(bd, gd, ld)
		bd.UpdateAllAnchors()
		positions[i] = defensePosition{bd: bd, replyBag: max(bagNow-p.Used, 0), myPoints: rackPointValue(strings.ToUpper(p.Leave))}
	}

	select {
	case defenseSlot <- struct{}{}:
		defer func() { <-defenseSlot }()
	case <-time.After(20 * time.Second):
		http.Error(w, "Wilma is busy - try again in a few seconds", http.StatusServiceUnavailable)
		return
	case <-r.Context().Done():
		return
	}
	start := time.Now()
	tallies := defenseSims(gd, positions, unseen, sims, rand.New(rand.NewSource(time.Now().UnixNano())))
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(DefenseSimResponse{Positions: tallies, ElapsedMs: time.Since(start).Milliseconds(), Lexicon: lexiconName})
}
