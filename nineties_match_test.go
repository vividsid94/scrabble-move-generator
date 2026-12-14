package main

// 90s Wally tests for the openness change (2026-12-13: each hook spot and
// floater counts once, by its best lane).
//
// TestNinetiesBingoCurve re-measures opponentBingoCurve on the current
// openness: Wally-vs-Wally games; after every move made with tiles left in
// the bag, the openness of the board it leaves and whether the opponent
// bingos next turn. Prints the curve as Go.
//
//   go test -run TestNinetiesBingoCurve -v -timeout 0   (CURVE_GAMES 6000, CURVE_SEED 7)
//
// TestNinetiesMatch: 90s Wally (default config: bingo + hotspot defense) vs
// plain Wally, each deal played twice. NW_OLD=1 plays the old 90s Wally
// (every lane counted, old curve) for comparison.
//
//   go test -run TestNinetiesMatch -v -timeout 0   (NW_GAMES 20000, NW_SEED 1)

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
	"github.com/domino14/macondo/movegen"
	"github.com/domino14/word-golib/kwg"
)

// opponentBingoCurveEveryWindow is the curve measured 2026-10-20 on the old
// counting, for NW_OLD=1.
var opponentBingoCurveEveryWindow = [][2]float64{
	{0, 0.0634}, {0.048, 0.0684}, {0.15, 0.1111}, {0.25, 0.1395}, {0.4, 0.153},
	{0.574, 0.1747}, {0.726, 0.1776}, {0.898, 0.2008}, {1.121, 0.2074},
	{1.371, 0.2257}, {1.622, 0.2365}, {1.871, 0.2425}, {2.232, 0.2481},
	{2.737, 0.261}, {3.443, 0.2649}, {4.738, 0.2715},
}

// ninetiesGame plays one game. pick0 chooses player 0's move; player 1 is
// plain Wally. onMove (optional) sees every move: the player, the board
// after it, tiles left in the bag after it, and whether it was a bingo.
func ninetiesGame(gd *kwg.KWG, first int, rng *rand.Rand,
	pick0 func(bd *board.GameBoard, rack string, bagLen, my, opp int) champChoice,
	onMove func(p int, bd *board.GameBoard, bagAfter int, bingo bool)) [2]int {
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
	racks := [2]string{draw(7), draw(7)}
	scores := [2]int{}
	scoreless := 0
	p := first
	for turn := 0; turn < 200; turn++ {
		var c champChoice
		if p == 0 && pick0 != nil {
			c = pick0(bd, racks[0], len(bag), scores[0], scores[1])
		} else {
			c = champStaticBest(gen, racks[p], len(bag), rackPointValue(racks[1-p]))
		}
		bingo := false
		switch c.kind {
		case champPlay:
			bingo = len([]rune(racks[p])) == 7 && c.leave == ""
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
		if onMove != nil {
			onMove(p, bd, len(bag), bingo)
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
	return scores
}

func TestNinetiesBingoCurve(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	games, seed := envInt("CURVE_GAMES", 6000), int64(envInt("CURVE_SEED", 7))
	type obs struct {
		open  float64
		bingo bool
	}
	var mu sync.Mutex
	var all []obs
	jobs := make(chan int)
	var wg sync.WaitGroup
	start := time.Now()
	for w := 0; w < champWorkerCount(); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for g := range jobs {
				var mine []obs
				pending := -1.0 // openness left by the last move, waiting for the reply
				ninetiesGame(gd, g%2, rand.New(rand.NewSource(seed*1000003+int64(g))), nil,
					func(p int, bd *board.GameBoard, bagAfter int, bingo bool) {
						if pending >= 0 {
							mine = append(mine, obs{pending, bingo})
						}
						pending = -1
						if bagAfter > 0 {
							pending = boardOpenness(bd)
						}
					})
				mu.Lock()
				all = append(all, mine...)
				mu.Unlock()
			}
		}()
	}
	for g := 0; g < games; g++ {
		jobs <- g
	}
	close(jobs)
	wg.Wait()
	sort.Slice(all, func(i, j int) bool { return all[i].open < all[j].open })

	// Openness exactly 0 is its own point; the rest in 15 equal-count bins.
	type pt struct{ x, p, n float64 }
	var pts []pt
	zero := 0
	for zero < len(all) && all[zero].open == 0 {
		zero++
	}
	bin := func(lo, hi int) {
		var sx, sb float64
		for _, o := range all[lo:hi] {
			sx += o.open
			if o.bingo {
				sb++
			}
		}
		n := float64(hi - lo)
		pts = append(pts, pt{sx / n, sb / n, n})
	}
	if zero > 0 {
		bin(0, zero)
	}
	rest := len(all) - zero
	for k := 0; k < 15; k++ {
		bin(zero+k*rest/15, zero+(k+1)*rest/15)
	}
	// Never go down as openness rises (pool adjacent violators).
	type block struct{ p, n float64 }
	var blocks []block
	var size []int
	for _, q := range pts {
		blocks, size = append(blocks, block{q.p, q.n}), append(size, 1)
		for len(blocks) > 1 && blocks[len(blocks)-2].p > blocks[len(blocks)-1].p {
			a, b := blocks[len(blocks)-2], blocks[len(blocks)-1]
			blocks = append(blocks[:len(blocks)-2], block{(a.p*a.n + b.p*b.n) / (a.n + b.n), a.n + b.n})
			size = append(size[:len(size)-2], size[len(size)-2]+size[len(size)-1])
		}
	}
	i := 0
	for k, b := range blocks {
		for j := 0; j < size[k]; j++ {
			pts[i].p = b.p
			i++
		}
	}
	fmt.Printf("%d turns from %d games in %.0fs (openness 0: %d)\n", len(all), games, time.Since(start).Seconds(), zero)
	fmt.Println("var opponentBingoCurve = [][2]float64{")
	for _, q := range pts {
		fmt.Printf("\t{%.3f, %.4f}, // %.0f turns\n", q.x, q.p, q.n)
	}
	fmt.Println("}")
}

func TestNinetiesMatch(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	label := "90s Wally (each spot once, new curve)"
	if os.Getenv("NW_OLD") == "1" {
		opennessEveryWindow = true
		saved := opponentBingoCurve
		opponentBingoCurve = opponentBingoCurveEveryWindow
		defer func() { opennessEveryWindow, opponentBingoCurve = false, saved }()
		label = "90s Wally (old: every lane counted, old curve)"
	}
	games, seed := envInt("NW_GAMES", 20000), int64(envInt("NW_SEED", 1))
	fmt.Printf("%s vs Wally, %d games (each deal played twice, each side going first once)\n\n", label, games)

	jobs := make(chan int)
	var mu sync.Mutex
	var wg sync.WaitGroup
	var wins, losses, draws, spread, moves, switched float64
	done := 0
	start := time.Now()
	for w := 0; w < champWorkerCount(); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for g := range jobs {
				myMoves, mySwitched := 0, 0
				pick := func(bd *board.GameBoard, rack string, bagLen, my, opp int) champChoice {
					cands := champCandidates(gd, bd, rack, bagLen)
					if len(cands) == 0 {
						return champChoice{kind: champPass, leave: sortLeaveString(rack)}
					}
					myMoves++
					sc := make([]scoredCandidate, len(cands))
					for i, c := range cands {
						sc[i] = scoredCandidate{isExchange: c.kind == champExchange, move: c.m, exchangeTiles: c.exch, leave: c.leave, total: c.total}
					}
					idx, _, _ := rulesBotPick(RulesBotConfig{}, sc, bd, gd, my, opp, bagLen)
					if idx <= 0 {
						return cands[0]
					}
					mySwitched++
					return cands[idx]
				}
				first := 1
				if g%2 == 0 {
					first = 0
				}
				s := ninetiesGame(gd, first, rand.New(rand.NewSource(seed*1000003+int64(g/2))), pick, nil)
				mu.Lock()
				done++
				d := s[0] - s[1]
				res := "draw"
				switch {
				case d > 0:
					wins++
					res = "WIN "
				case d < 0:
					losses++
					res = "loss"
				default:
					draws++
				}
				spread += float64(d)
				moves += float64(myMoves)
				switched += float64(mySwitched)
				n := float64(done)
				rate := (wins + draws/2) / n
				se := math.Sqrt(rate * (1 - rate) / n)
				who := "Wally first"
				if first == 0 {
					who = "90s first  "
				}
				fmt.Printf("game %5d  %s  90s %3d - Wally %3d  %s %+4d   |  running %5.1f%% ± %.1f  (%.0f-%.0f-%.0f)  avg spread %+.1f\n",
					done, who, s[0], s[1], res, d, 100*rate, 196*se, wins, losses, draws, spread/n)
				mu.Unlock()
			}
		}()
	}
	for g := 0; g < games; g++ {
		jobs <- g
	}
	close(jobs)
	wg.Wait()
	n := float64(done)
	rate := (wins + draws/2) / n
	fmt.Printf("\nRESULT: %s %.0f-%.0f-%.0f = %.1f%% ± %.1f%% (95%%), avg spread %+.1f; moved off Wally's move on %.1f%% of its turns; %.0fs\n",
		label, wins, losses, draws, 100*rate, 196*math.Sqrt(rate*(1-rate)/n), spread/n, 100*switched/moves, time.Since(start).Seconds())
}
