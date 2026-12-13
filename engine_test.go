package main

// TestEngineMatchesBots: the engine's "winny" style must pick exactly what
// live Winny (winnyPick) picks, and its "wally" style what Wally picks, on
// the same deals. Plays Winny vs Wally games; at every turn both versions
// get the same position and the same random seed.
//
//   go test -run TestEngineMatchesBots -v -timeout 30m
//   ENGINE_GAMES=10 ENGINE_SEED=11 (defaults 4 and 11)

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"strings"
	"testing"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
	"github.com/domino14/macondo/movegen"
)

func choiceKey(c champChoice) string {
	switch c.kind {
	case champPlay:
		return fmt.Sprintf("play %s %d", c.m.ShortDescription(), c.score)
	case champExchange:
		return "exch " + c.exch
	}
	return "pass"
}

func TestEngineMatchesBots(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	games := envInt("ENGINE_GAMES", 4)
	seed := int64(envInt("ENGINE_SEED", 11))
	winny, wally := EngineStyles["winny"], EngineStyles["wally"]
	var turns, defenseTurns, solverTurns, mismatches int

	for g := 0; g < games; g++ {
		rng := rand.New(rand.NewSource(seed + int64(g)*104729))
		bd := board.MakeBoard(board.CrosswordGameBoard)
		cross_set.GenAllCrossSets(bd, gd, ld)
		bd.UpdateAllAnchors()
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
		racks := [2]string{draw(7), draw(7)} // 0 Winny, 1 Wally
		scores := [2]int{}
		scoreless, p := 0, g%2

		for turn := 0; turn < 200; turn++ {
			pos := EnginePosition{
				Lexicon: gd, Board: bd, Rack: racks[p], Unseen: []rune(string(bag) + racks[1-p]),
				MyScore: scores[p], OppScore: scores[1-p], BagLen: len(bag), ScorelessRun: scoreless,
			}
			var c champChoice
			turns++
			if p == 0 {
				turnSeed := rng.Int63()
				live := winnyPick(gd, bd, racks[0], pos.Unseen, scores[0], scores[1], len(bag), scoreless, winnyDefault, rand.New(rand.NewSource(turnSeed)))
				eng := Analyse(pos, winny, rand.New(rand.NewSource(turnSeed)))
				c = live.choice
				switch live.how {
				case "defense":
					defenseTurns++
				case "solver":
					solverTurns++
				}
				bad := choiceKey(live.choice) != choiceKey(eng.Best()) || live.how != eng.How
				if !bad && live.how == "defense" {
					for i, s := range live.candidates {
						if choiceKey(s.choice) != choiceKey(eng.Moves[i].choice) || math.Abs(s.Value-eng.Moves[i].Total) > 1e-9 {
							bad = true
						}
					}
				}
				// The Film Room's table (explore): list only, then with sims.
				for _, sims := range []int{0, 200} {
					cfg := winnyExplore
					cfg.Sims = sims
					liveX := winnyPick(gd, bd, racks[0], pos.Unseen, scores[0], scores[1], len(bag), scoreless, cfg, rand.New(rand.NewSource(turnSeed)))
					engX := Analyse(pos, exploreStyle(sims), rand.New(rand.NewSource(turnSeed))).EquityOrder()
					if choiceKey(liveX.choice) != choiceKey(engX.Best()) || liveX.how != engX.How {
						bad = true
					}
					if liveX.how == "defense" {
						for i, s := range liveX.candidates {
							if choiceKey(s.choice) != choiceKey(engX.Moves[i].choice) || math.Abs(s.Value-engX.Moves[i].Total) > 1e-9 {
								bad = true
							}
						}
					}
				}
				if bad {
					mismatches++
					t.Errorf("game %d turn %d Winny: live %s (%s) vs engine %s (%s)", g+1, turn, choiceKey(live.choice), live.how, choiceKey(eng.Best()), eng.How)
				}
			} else {
				c = champStaticBest(gen, racks[1], len(bag), rackPointValue(racks[0]))
				eng := Analyse(pos, wally, nil)
				if choiceKey(c) != choiceKey(eng.Best()) {
					mismatches++
					t.Errorf("game %d turn %d Wally: live %s vs engine %s", g+1, turn, choiceKey(c), choiceKey(eng.Best()))
				}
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
			if (len(racks[p]) == 0 && len(bag) == 0) || scoreless >= 6 {
				break
			}
			p = 1 - p
		}
		t.Logf("game %d done: %d-%d (Winny-Wally)", g+1, scores[0], scores[1])
	}
	t.Logf("%d turns checked (%d Winny defense turns, %d solver turns), %d mismatches", turns, defenseTurns, solverTurns, mismatches)
}

// TestEngineShow prints one Analyse result: Wally plays both sides for
// ENGINE_TURN turns (default 6) of deal ENGINE_SEED, then the engine
// analyses the next turn in ENGINE_STYLE (default winny).
//
//   go test -run TestEngineShow -v
func TestEngineShow(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(int64(envInt("ENGINE_SEED", 11))))
	bd := board.MakeBoard(board.CrosswordGameBoard)
	cross_set.GenAllCrossSets(bd, gd, ld)
	bd.UpdateAllAnchors()
	gen := movegen.NewGordonGenerator(gd, bd, ld)
	bag := []rune(standardTilePool)
	rng.Shuffle(len(bag), func(i, j int) { bag[i], bag[j] = bag[j], bag[i] })
	draw := func(n int) string {
		n = min(n, len(bag))
		s := string(bag[len(bag)-n:])
		bag = bag[:len(bag)-n]
		return s
	}
	racks := [2]string{draw(7), draw(7)}
	scores := [2]int{}
	p := 0
	for i := 0; i < envInt("ENGINE_TURN", 6); i++ {
		c := champStaticBest(gen, racks[p], len(bag), 0)
		if c.kind == champPlay {
			bd.PlayMove(c.m)
			cross_set.UpdateCrossSetsForMove(bd, c.m, gd, ld)
			scores[p] += c.score
			racks[p] = c.leave + draw(7-len([]rune(c.leave)))
			t.Logf("  %d. %-7s %-18s +%d", i+1, map[int]string{0: "P1", 1: "P2"}[p], c.m.ShortDescription(), c.score)
		}
		p = 1 - p
	}
	name := os.Getenv("ENGINE_STYLE")
	if name == "" {
		name = "winny"
	}
	style := EngineStyles[name]
	pos := EnginePosition{Lexicon: gd, Board: bd, Rack: racks[p], Unseen: []rune(string(bag) + racks[1-p]),
		MyScore: scores[p], OppScore: scores[1-p], BagLen: len(bag)}
	r := Analyse(pos, style, rand.New(rand.NewSource(1)))

	t.Logf("\n%s", bd.ToDisplayText(alph))
	t.Logf("To move: rack %s, score %d-%d, bag %d. Style %s (engine %s), how: %s, defense weight %.2f",
		pos.Rack, pos.MyScore, pos.OppScore, pos.BagLen, r.Style, r.Version, r.How, r.DefenseWeight)
	t.Logf("%-3s %-18s %5s %6s %6s %6s %6s %6s %6s %4s", "#", "move", "score", "leave", "equity", "reply", "bingo%", "defnse", "TOTAL", "eqRk")
	for i, m := range r.Moves {
		t.Logf("%-3d %-18s %5d %6.1f %6.1f %6.1f %6.1f %6.1f %6.1f %4d", i+1, strings.TrimPrefix(choiceKey(m.choice), "play "), m.Parts.Score, m.Parts.Leave,
			m.Parts.Equity, m.Parts.AvgReply, m.Parts.BingoPct, m.Parts.Defense, m.Total, m.EquityRank)
	}
	j, _ := json.MarshalIndent(r.Moves[0], "", "  ")
	t.Logf("The pick as JSON:\n%s", j)
}
