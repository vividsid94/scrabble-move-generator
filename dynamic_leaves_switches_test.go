package main

// TestDynamicLeavesSwitches: plays dynamic-leaves Wally (table v1 unless
// DYN_TABLE) against Wally and records every turn where dynamic Wally chose a
// different move from Wally, as JSON for a viewer page (SWITCH_OUT).
//
//   SWITCH_OUT=C:/path/switches.json go test -run TestDynamicLeavesSwitches -v   (SWITCH_GAMES 4, SWITCH_SEED 3, SWITCH_MAX 30)

import (
	"encoding/json"
	"math"
	"math/rand"
	"os"
	"testing"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
	"github.com/domino14/macondo/movegen"
)

type switchMove struct {
	Desc        string   `json:"desc"`
	Score       int      `json:"score"`
	Leave       string   `json:"leave"`
	StaticLeave float64  `json:"staticLeave"`
	DynLeave    float64  `json:"dynLeave"`
	Openness    float64  `json:"openness"` // after the move
	Squares     [][2]int `json:"squares"`  // new tiles
}

type switchTurn struct {
	Game    int        `json:"game"`
	Turn    int        `json:"turn"`
	Rows    []string   `json:"rows"`
	Rack    string     `json:"rack"`
	Unseen  int        `json:"unseen"`
	Before  float64    `json:"opennessBefore"`
	Wally   switchMove `json:"wally"`
	Dynamic switchMove `json:"dynamic"`
	Score   [2]int     `json:"score"` // dynamic, Wally before the turn
}

func switchMoveOf(gd any, bd, scratch *board.GameBoard, dyn *dynLeaveTable, c champChoice, open, before float64) switchMove {
	sm := switchMove{Score: c.score, Leave: c.leave, StaticLeave: getLeaveValue(c.leave), DynLeave: dyn.value(c.leave, dyn.judgeOpen(before, open)), Openness: math.Round(open*100) / 100}
	switch c.kind {
	case champPlay:
		sm.Desc = c.m.ShortDescription()
		row, col, vertical := c.m.CoordsAndVertical()
		for i, ml := range c.m.Tiles() {
			r, cc := row, col+i
			if vertical {
				r, cc = row+i, col
			}
			if ml != 0 {
				sm.Squares = append(sm.Squares, [2]int{r, cc})
			}
		}
	case champExchange:
		sm.Desc = "exchange " + c.exch
	default:
		sm.Desc = "pass"
	}
	return sm
}

func TestDynamicLeavesSwitches(t *testing.T) {
	out := os.Getenv("SWITCH_OUT")
	if out == "" {
		t.Skip("set SWITCH_OUT")
	}
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	dyn := loadDynLeaves(t)
	games, seed, maxN := envInt("SWITCH_GAMES", 4), int64(envInt("SWITCH_SEED", 3)), envInt("SWITCH_MAX", 30)
	var turns []switchTurn
	for g := 0; g < games && len(turns) < maxN; g++ {
		rng := rand.New(rand.NewSource(seed*7919 + int64(g)))
		bd := board.MakeBoard(board.CrosswordGameBoard)
		cross_set.GenAllCrossSets(bd, gd, ld)
		bd.UpdateAllAnchors()
		scratch := bd.Copy()
		gen := movegen.NewGordonGenerator(gd, bd, ld)
		bag := []rune(standardTilePool)
		rng.Shuffle(len(bag), func(i, j int) { bag[i], bag[j] = bag[j], bag[i] })
		draw := func(n int) string {
			n = min(n, len(bag))
			if n <= 0 {
				return ""
			}
			s := string(bag[len(bag)-n:])
			bag = bag[:len(bag)-n]
			return s
		}
		racks := [2]string{draw(7), draw(7)}
		scores := [2]int{}
		scoreless := 0
		p := g % 2
		for turn := 0; turn < 200; turn++ {
			var c champChoice
			if p == 0 {
				cands := champCandidates(gd, bd, racks[0], len(bag))
				if len(cands) == 0 {
					c = champChoice{kind: champPass, leave: sortLeaveString(racks[0])}
				} else if len(bag) == 0 {
					c = cands[0]
				} else {
					nowOpen := boardOpenness(bd)
					opens := make([]float64, len(cands))
					best, bestTotal := 0, math.Inf(-1)
					for i := range cands {
						if cands[0].total-cands[i].total > 25 {
							break
						}
						open := nowOpen
						if cands[i].kind == champPlay {
							scratch.CopyFrom(bd)
							scratch.PlayMove(cands[i].m)
							cross_set.UpdateCrossSetsForMove(scratch, cands[i].m, gd, ld)
							open = boardOpenness(scratch)
						}
						opens[i] = open
						if total := float64(cands[i].score) + dyn.value(cands[i].leave, dyn.judgeOpen(nowOpen, open)); total > bestTotal {
							best, bestTotal = i, total
						}
					}
					c = cands[best]
					if best != 0 && len(turns) < maxN {
						rows := make([]string, 15)
						s := probeBoardString(bd)
						for r := range rows {
							rows[r] = s[r*15 : r*15+15]
						}
						turns = append(turns, switchTurn{Game: g + 1, Turn: turn + 1, Rows: rows, Rack: sortLeaveString(racks[0]),
							Unseen: len(bag) + 7, Before: math.Round(nowOpen*100) / 100,
							Wally:   switchMoveOf(gd, bd, scratch, dyn, cands[0], opens[0], nowOpen),
							Dynamic: switchMoveOf(gd, bd, scratch, dyn, cands[best], opens[best], nowOpen), Score: scores})
					}
				}
			} else {
				c = champStaticBest(gen, racks[1], len(bag), rackPointValue(racks[0]))
			}
			switch c.kind {
			case champPlay:
				bd.PlayMove(c.m)
				cross_set.UpdateCrossSetsForMove(bd, c.m, gd, ld)
				scores[p] += c.score
				scoreless = 0
				racks[p] = c.leave + draw(7-len([]rune(c.leave)))
			case champExchange:
				drawn := draw(7 - len([]rune(c.leave)))
				bag = append(bag, []rune(c.exch)...)
				rng.Shuffle(len(bag), func(i, j int) { bag[i], bag[j] = bag[j], bag[i] })
				racks[p] = c.leave + drawn
				scoreless++
			default:
				scoreless++
			}
			if len(racks[p]) == 0 && len(bag) == 0 {
				break
			}
			if scoreless >= 6 {
				break
			}
			p = 1 - p
		}
	}
	js, _ := json.Marshal(turns)
	if err := os.WriteFile(out, js, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d switched turns written", len(turns))
}
