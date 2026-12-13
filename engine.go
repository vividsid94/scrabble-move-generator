package main

// The engine (whiffers ENGINE_PLAN.md, phase 1): one way in, "analyse this
// position in this style", and every move comes back broken into named
// parts. Bots are styles, not separate code paths:
//
//   wally  pure equity (score + leave), no sims
//   winny  W0.6: equity - 0.6 x defense, eased off when behind, endgame solver
//
// Nothing on the site calls this yet: /winny-move still runs winnyPick.
// engine_test.go checks Analyse picks exactly what winnyPick (and Wally)
// pick, move for move, so the switch can be made without changing play.
//
// No Whiffers ideas belong in here (opponent ids, personas, Drawbacks): the
// site turns those into a position and a style.

import (
	"math/rand"
	"sort"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/movegen"
	"github.com/domino14/word-golib/kwg"
)

// EngineVersion goes with every rating: "engine 0.1, style winny".
const EngineVersion = "0.1"

// EngineStyle is a set of weights on a move's parts, plus a few situation rules.
type EngineStyle struct {
	Name        string  `json:"name"`
	Defense     float64 `json:"defense"`     // weight on the opponent's expected reply; 0 = pure equity (no sims)
	BingoWeight float64 `json:"bingoWeight"` // points per 1% opponent bingo chance, counted inside defense
	MaxBehind   float64 `json:"maxBehind"`   // only weigh moves within this much equity of the best
	Candidates  int     `json:"candidates"`  // most moves weighed
	Sims        int     `json:"sims"`        // opponent racks per move
	Tilt        bool    `json:"tilt"`        // ease off defense when behind (winnyTilt)
	Solver      bool    `json:"solver"`      // solve the endgame when the bag is empty
}

func styleFromWinny(name string, cfg WinnyConfig) EngineStyle {
	return EngineStyle{
		Name: name, Defense: cfg.Weight, BingoWeight: cfg.BingoWeight, MaxBehind: cfg.MaxBehind,
		Candidates: cfg.Candidates, Sims: cfg.Sims, Tilt: true, Solver: !cfg.NoSolver,
	}
}

// EngineStyles: the named styles. New ones get rated before they're used.
var EngineStyles = map[string]EngineStyle{
	"wally": {Name: "wally"},
	"winny": styleFromWinny("winny", winnyDefault),
}

// EnginePosition is everything the engine needs to know about a turn.
type EnginePosition struct {
	Lexicon      *kwg.KWG
	Board        *board.GameBoard // cross-sets and anchors already set
	Rack         string
	Unseen       []rune // the bag plus the opponent's rack ('?' for blanks)
	MyScore      int
	OppScore     int
	BagLen       int
	ScorelessRun int
}

// MoveParts is one move's breakdown. Equity = Score + Leave.
type MoveParts struct {
	Score    int     `json:"score"`
	Leave    float64 `json:"leave"`    // value of the tiles kept (empty bag: the rack adjustment)
	Equity   float64 `json:"equity"`   // what Wally ranks by
	AvgReply float64 `json:"avgReply"` // opponent's average best reply over Sims racks
	BingoPct float64 `json:"bingoPct"` // how often that reply was a bingo
	Defense  float64 `json:"defense"`  // AvgReply + BingoWeight x BingoPct
	Sims     int     `json:"sims"`     // 0 = defense not measured
}

type EngineMove struct {
	choice     champChoice
	Action     string    `json:"action"`         // "play" | "exchange" | "pass"
	Move       *Move     `json:"move,omitempty"` // where the tiles go, as the site already reads it (none for a pass)
	Keep       string    `json:"keep"`           // tiles left on the rack
	Parts      MoveParts `json:"parts"`
	Total      float64   `json:"total"`      // what the style ranks by: Equity - weight x Defense
	EquityRank int       `json:"equityRank"` // 1 = the highest-equity move (Wally's)
}

type EngineResult struct {
	Moves         []EngineMove `json:"moves"`         // best first; just the pick on solver/equity turns
	How           string       `json:"how"`           // "static" (equity) | "defense" | "solver"
	DefenseWeight float64      `json:"defenseWeight"` // after the tilt
	Style         string       `json:"style"`
	Version       string       `json:"version"`
}

// withMoves fills in each move in the site's format. bd is the board
// before the move.
func (r EngineResult) withMoves(bd *board.GameBoard) EngineResult {
	for i := range r.Moves {
		m := &r.Moves[i]
		m.Keep = m.choice.leave
		switch m.choice.kind {
		case champPlay, champExchange:
			mv := champChoiceToMove(m.choice, bd)
			m.Move = &mv
			m.Action = map[int]string{champPlay: "play", champExchange: "exchange"}[m.choice.kind]
		default:
			m.Action = "pass"
		}
	}
	return r
}

// exploreStyle: the Film Room's "You (as Winny)" table (winnyExplore):
// wider, never eased off, no bingo weight. sims 0 = the list alone.
func exploreStyle(sims int) EngineStyle {
	s := styleFromWinny("winny-explore", winnyExplore)
	s.Tilt, s.Sims = false, sims
	return s
}

// EquityOrder puts the moves back in Wally's order, for a person to pick
// from; Best is then just Wally's move.
func (r EngineResult) EquityOrder() EngineResult {
	sort.SliceStable(r.Moves, func(i, j int) bool { return r.Moves[i].EquityRank < r.Moves[j].EquityRank })
	return r
}

// Best is the move the style plays.
func (r EngineResult) Best() champChoice { return r.Moves[0].choice }

func partsOf(c champChoice) MoveParts {
	return MoveParts{Score: c.score, Leave: c.total - float64(c.score), Equity: c.total}
}

func engineOne(c champChoice, how string, style EngineStyle, weight float64) EngineResult {
	return EngineResult{
		Moves: []EngineMove{{choice: c, Parts: partsOf(c), Total: c.total, EquityRank: 1}},
		How:   how, DefenseWeight: weight, Style: style.Name, Version: EngineVersion,
	}
}

// Analyse ranks the moves for one turn in one style.
func Analyse(pos EnginePosition, style EngineStyle, rng *rand.Rand) EngineResult {
	return analyse(pos, style, rng).withMoves(pos.Board)
}

func analyse(pos EnginePosition, style EngineStyle, rng *rand.Rand) EngineResult {
	gd, bd := pos.Lexicon, pos.Board
	if pos.BagLen == 0 {
		if style.Solver {
			t := winnyEndgame(gd, bd, pos.Rack, string(pos.Unseen), pos.MyScore, pos.OppScore, pos.ScorelessRun)
			return engineOne(t.choice, t.how, style, 0)
		}
		gen := movegen.NewGordonGenerator(gd, bd, ld)
		return engineOne(champStaticBest(gen, pos.Rack, 0, rackPointValue(string(pos.Unseen))), "static", style, 0)
	}

	cands := champCandidates(gd, bd, pos.Rack, pos.BagLen)
	if len(cands) == 0 {
		return engineOne(champChoice{kind: champPass, leave: sortLeaveString(pos.Rack)}, "static", style, 0)
	}
	weight, maxBehind := style.Defense, style.MaxBehind
	if style.Tilt {
		weight, maxBehind = winnyTilt(WinnyConfig{Weight: weight, MaxBehind: maxBehind}, pos.MyScore-pos.OppScore, pos.BagLen)
	}
	if weight == 0 {
		return engineOne(cands[0], "static", style, 0)
	}
	var pool []champChoice
	for _, c := range cands {
		if c.total < cands[0].total-maxBehind || len(pool) >= style.Candidates {
			break
		}
		pool = append(pool, c)
	}
	if len(pool) == 1 {
		return engineOne(pool[0], "static", style, weight)
	}

	stats := winnyDefense(gd, bd, pool, pos.Unseen, pos.BagLen, style.Sims, rng)
	moves := make([]EngineMove, len(stats))
	for i, s := range stats {
		p := partsOf(s.choice)
		p.AvgReply, p.BingoPct, p.Sims = s.AvgReply, s.BingoPct, s.Sims
		p.Defense = p.AvgReply + style.BingoWeight*p.BingoPct
		moves[i] = EngineMove{choice: s.choice, Parts: p, Total: p.Equity - weight*p.Defense, EquityRank: i + 1}
	}
	sort.SliceStable(moves, func(i, j int) bool { return moves[i].Total > moves[j].Total })
	return EngineResult{Moves: moves, How: "defense", DefenseWeight: weight, Style: style.Name, Version: EngineVersion}
}
