package main

// Local-only matchup: Winny (winny.go, the defense bot) against Wally
// (rank 1, score + leave; Quackle's static equity with the bag empty).
// A test file, so it's never part of the server build:
//
//	WINNY_GAMES=200 go test -run TestWinnyMatchup -v -timeout 0
//
// Settings: WINNY_W (weight), WINNY_T (max behind), WINNY_B (bingo
// weight), WINNY_SIMS, WINNY_CANDS, WINNY_SOLVER=0 (no endgame solver),
// WINNY_PARALLEL (games at once, default 2), WINNY_VERBOSE=1 (every move),
// WINNY_SEED (fixed deals, so settings can be compared on the same games).
// Winny moves first in half the games.

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
	"github.com/domino14/macondo/movegen"
	"github.com/domino14/word-golib/kwg"
)

func envFloat(name string, def float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(name), 64); err == nil {
		return v
	}
	return def
}

// Verbose only (WINNY_PARALLEL=1): the candidates behind Winny's last move.
var winnyLastCandidates []WinnyCandidate

type winnyResult struct {
	winny, wally          int
	defenseTurns, changed int // defense turns, and how many weren't Wally's move
	solverTurns           int
	thinking              time.Duration
	winnyTurns            int
}

func playWinnyGame(gd *kwg.KWG, cfg WinnyConfig, winnyFirst bool, rng *rand.Rand, logf func(string, ...any)) winnyResult {
	bd := board.MakeBoard(board.CrosswordGameBoard)
	cross_set.GenAllCrossSets(bd, gd, ld)
	bd.UpdateAllAnchors()
	gen := movegen.NewGordonGenerator(gd, bd, ld)

	bag := []rune(standardTilePool)
	rng.Shuffle(len(bag), func(i, j int) { bag[i], bag[j] = bag[j], bag[i] })
	draw := func(n int) string {
		if n > len(bag) {
			n = len(bag)
		}
		if n <= 0 {
			return ""
		}
		s := string(bag[len(bag)-n:])
		bag = bag[:len(bag)-n]
		return s
	}
	// Player 0 is Winny, player 1 is Wally.
	racks := [2]string{draw(7), draw(7)}
	scores := [2]int{}
	scoreless := 0
	p := 1
	if winnyFirst {
		p = 0
	}
	var res winnyResult

	for turn := 0; turn < 200; turn++ {
		var c champChoice
		how := ""
		if p == 0 {
			start := time.Now()
			t := winnyPick(gd, bd, racks[0], []rune(string(bag)+racks[1]), scores[0], scores[1], len(bag), scoreless, cfg, rng)
			res.thinking += time.Since(start)
			res.winnyTurns++
			c, how = t.choice, t.how
			winnyLastCandidates = t.candidates
			switch how {
			case "defense":
				res.defenseTurns++
				for _, s := range t.candidates {
					if s.choice.total > c.total { // a higher-equity option existed: she gave something up
						res.changed++
						break
					}
				}
			case "solver":
				res.solverTurns++
			}
		} else {
			c = champStaticBest(gen, racks[1], len(bag), rackPointValue(racks[0]))
		}

		if logf != nil {
			desc := "pass"
			if c.kind == champPlay {
				desc = c.m.ShortDescription()
			} else if c.kind == champExchange {
				desc = "exch " + c.exch
			}
			logf("%s rack %-7s bag %2d  %-20s %3d  %-7s scores %v", []string{"WINNY", "WALLY"}[p], racks[p], len(bag), desc, c.score, how, scores)
			if p == 0 && os.Getenv("WINNY_VERBOSE") == "2" {
				for _, s := range winnyLastCandidates {
					d := "exch " + s.choice.exch
					if s.choice.kind == champPlay {
						d = s.choice.m.ShortDescription()
					}
					logf("      #%-2d %-18s score %3d equity %5.1f  reply %4.1f  bingo %4.1f%%  D %5.1f  value %6.1f", s.staticRank, d, s.choice.score, s.choice.total, s.AvgReply, s.BingoPct, s.Defense, s.Value)
				}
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
		if len(racks[p]) == 0 && len(bag) == 0 {
			scores[p] += 2 * rackPointValue(racks[1-p])
			break
		}
		if scoreless >= 6 {
			scores[0] -= rackPointValue(racks[0])
			scores[1] -= rackPointValue(racks[1])
			break
		}
		p = 1 - p
	}
	res.winny, res.wally = scores[0], scores[1]
	return res
}

func TestWinnyMatchup(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	games := envInt("WINNY_GAMES", 50)
	parallel := envInt("WINNY_PARALLEL", 2)
	cfg := winnyDefault
	cfg.Weight = envFloat("WINNY_W", cfg.Weight)
	cfg.MaxBehind = envFloat("WINNY_T", cfg.MaxBehind)
	cfg.BingoWeight = envFloat("WINNY_B", cfg.BingoWeight)
	cfg.Sims = envInt("WINNY_SIMS", cfg.Sims)
	cfg.Candidates = envInt("WINNY_CANDS", cfg.Candidates)
	cfg.NoSolver = os.Getenv("WINNY_SOLVER") == "0"
	seed := int64(envInt("WINNY_SEED", 0))
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	gd, lexName, err := resolveLexicon(os.Getenv("WINNY_LEXICON"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Winny w=%.2f T=%.0f beta=%.2f sims=%d cands=%d solver=%v vs Wally, %d games, %s, seed %d",
		cfg.Weight, cfg.MaxBehind, cfg.BingoWeight, cfg.Sims, cfg.Candidates, !cfg.NoSolver, games, lexName, seed)

	var mu sync.Mutex
	var wins, draws, losses, spreadSum, spreadSq float64
	var total winnyResult
	done := 0
	start := time.Now()

	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < parallel; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for g := range jobs {
				// Each game's deal comes from the seed + its number, so two runs
				// with the same WINNY_SEED start every game from the same bag.
				rng := rand.New(rand.NewSource(seed + int64(g)*104729))
				var logf func(string, ...any)
				if os.Getenv("WINNY_VERBOSE") != "" {
					logf = t.Logf
				}
				r := playWinnyGame(gd, cfg, g%2 == 0, rng, logf)
				spread := float64(r.winny - r.wally)
				mu.Lock()
				switch {
				case spread > 0:
					wins++
				case spread < 0:
					losses++
				default:
					draws++
				}
				spreadSum += spread
				spreadSq += spread * spread
				total.defenseTurns += r.defenseTurns
				total.changed += r.changed
				total.solverTurns += r.solverTurns
				total.thinking += r.thinking
				total.winnyTurns += r.winnyTurns
				done++
				if done%10 == 0 || done == games {
					n := float64(done)
					t.Logf("%4d games  Winny %.1f%%  avg spread %+.1f  (%.0fs)", done, 100*(wins+draws/2)/n, spreadSum/n, time.Since(start).Seconds())
				}
				mu.Unlock()
			}
		}()
	}
	for g := 0; g < games; g++ {
		jobs <- g
	}
	close(jobs)
	wg.Wait()

	n := float64(games)
	winRate := (wins + draws/2) / n
	se := math.Sqrt(winRate * (1 - winRate) / n)
	mean := spreadSum / n
	sd := math.Sqrt(spreadSq/n - mean*mean)
	fmt.Printf("\nRESULT: Winny %.0f-%.0f-%.0f vs Wally (W-L-D) = %.1f%% ± %.1f%% (95%%: ±%.1f%%)\n", wins, losses, draws, 100*winRate, 100*se, 196*se)
	fmt.Printf("RESULT: avg spread %+.1f ± %.1f; %.2fs per Winny move; %d defense turns (%.0f%% not Wally's move), %d solver turns; %.0fs total\n",
		mean, 1.96*sd/math.Sqrt(n), total.thinking.Seconds()/float64(max(total.winnyTurns, 1)), total.defenseTurns,
		100*float64(total.changed)/float64(max(total.defenseTurns, 1)), total.solverTurns, time.Since(start).Seconds())
}
