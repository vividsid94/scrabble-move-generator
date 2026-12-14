package main

// TestDynamicLeavesMatch: Wally with dynamic leaves vs plain Wally.
// Dynamic Wally = Wally, except each candidate's leave is valued from
// dynamic_leaves.json by the board openness after that move (90s Wally's
// openness; 6-tile leaves and empty-bag turns stay static). Prints every
// game as it finishes.
//
//   go test -run TestDynamicLeavesMatch -v -timeout 0   (DYN_GAMES 4000, DYN_SEED 1)

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
	"github.com/domino14/macondo/movegen"
	"github.com/domino14/word-golib/kwg"
)

type dynLeaveTable struct {
	Meta struct {
		FifthCutoffs []float64 `json:"fifthCutoffs"`
	} `json:"meta"`
	Values map[string][]float64 `json:"values"`
	Scale  float64
	Min    float64 // only leaves worth at least this (static) are dynamic
	Blanks bool    // leaves with a blank are dynamic too
	// Closed-board fishing rule (DYN_FISH_THR > 0, no table file): a kept
	// leave of FishMinLen+ tiles worth more than 0, with no blank unless
	// FishBlanks, is multiplied by FishFactor when the board BEFORE the move
	// has openness below FishThr (judged once per turn, so no move can
	// dodge it by opening the board).
	FishThr, FishFactor float64
	FishMinLen          int
	FishBlanks          bool
	// LeaveWeight (DYN_LEAVE_WEIGHT > 0): every leave value times this,
	// whatever the board - equity = points + leave x LeaveWeight.
	LeaveWeight float64
}

// judgeOpen: the openness a leave is valued at - the board before the move
// for the fishing rule, the board after it for the tables.
func (d *dynLeaveTable) judgeOpen(before, after float64) float64 {
	if d.FishThr > 0 {
		return before
	}
	return after
}

func loadDynLeaves(t *testing.T) *dynLeaveTable {
	if v, err := strconv.ParseFloat(os.Getenv("DYN_LEAVE_WEIGHT"), 64); err == nil && v > 0 {
		return &dynLeaveTable{LeaveWeight: v}
	}
	if v, err := strconv.ParseFloat(os.Getenv("DYN_FISH_THR"), 64); err == nil && v > 0 {
		d := &dynLeaveTable{FishThr: v, FishFactor: 0.5, FishMinLen: 5, FishBlanks: os.Getenv("DYN_FISH_BLANKS") == "1"}
		if f, err := strconv.ParseFloat(os.Getenv("DYN_FISH_FACTOR"), 64); err == nil {
			d.FishFactor = f
		}
		if n := envInt("DYN_FISH_MINLEN", 5); n > 0 {
			d.FishMinLen = n
		}
		return d
	}
	file := os.Getenv("DYN_TABLE")
	if file == "" {
		file = "dynamic_leaves.json"
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var d dynLeaveTable
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	d.Scale, d.Min, d.Blanks = 1, math.Inf(-1), true
	if v, err := strconv.ParseFloat(os.Getenv("DYN_MIN"), 64); err == nil {
		d.Min = v
	}
	if os.Getenv("DYN_NOBLANK") == "1" {
		d.Blanks = false
	}
	if v, err := strconv.ParseFloat(os.Getenv("DYN_SCALE"), 64); err == nil {
		d.Scale = v
	}
	return &d
}

func (d *dynLeaveTable) value(leave string, openness float64) float64 {
	if d.LeaveWeight > 0 {
		return getLeaveValue(leave) * d.LeaveWeight
	}
	if d.FishThr > 0 {
		v := getLeaveValue(leave)
		if v > 0 && openness < d.FishThr && len([]rune(leave)) >= d.FishMinLen && (d.FishBlanks || !strings.Contains(leave, "?")) {
			return v * d.FishFactor
		}
		return v
	}
	v, ok := d.Values[leave]
	if !ok { // 6-tile leaves (and the empty leave) stay static
		return getLeaveValue(leave)
	}
	k := 0
	for k < len(d.Meta.FifthCutoffs) && openness >= d.Meta.FifthCutoffs[k] {
		k++
	}
	static := getLeaveValue(leave)
	if static < d.Min || (!d.Blanks && strings.Contains(leave, "?")) {
		return static
	}
	return static + d.Scale*(v[k]-static)
}

// dynWallyPick: Wally's candidates, re-valued with dynamic leaves.
func dynWallyPick(gd *kwg.KWG, bd, scratch *board.GameBoard, dyn *dynLeaveTable, rack string, bagLen int, switched *int) champChoice {
	cands := champCandidates(gd, bd, rack, bagLen)
	if len(cands) == 0 {
		return champChoice{kind: champPass, leave: sortLeaveString(rack)}
	}
	if bagLen == 0 {
		return cands[0] // endgame: static, as Wally
	}
	nowOpen := 0.0
	if dyn.LeaveWeight == 0 {
		nowOpen = boardOpenness(bd)
	}
	best, bestTotal := 0, math.Inf(-1)
	for i := range cands {
		c := &cands[i]
		if cands[0].total-c.total > 25 { // a leave can't move more than ~25 here
			break
		}
		var open float64
		if dyn.LeaveWeight > 0 {
			// no board measure needed
		} else if c.kind == champPlay {
			scratch.CopyFrom(bd)
			scratch.PlayMove(c.m)
			cross_set.UpdateCrossSetsForMove(scratch, c.m, gd, ld)
			open = boardOpenness(scratch)
		} else {
			open = nowOpen
		}
		total := float64(c.score) + dyn.value(c.leave, dyn.judgeOpen(nowOpen, open))
		if total > bestTotal {
			best, bestTotal = i, total
		}
	}
	if best != 0 {
		*switched++
	}
	return cands[best]
}

type dynResult struct {
	dyn, wally, dynMoves, switched int
}

func playDynGame(gd *kwg.KWG, dyn *dynLeaveTable, dynFirst bool, rng *rand.Rand) dynResult {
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
	racks := [2]string{draw(7), draw(7)} // 0 = dynamic Wally, 1 = Wally
	scores := [2]int{}
	scoreless := 0
	p := 1
	if dynFirst {
		p = 0
	}
	var res dynResult
	for turn := 0; turn < 200; turn++ {
		var c champChoice
		if p == 0 {
			c = dynWallyPick(gd, bd, scratch, dyn, racks[0], len(bag), &res.switched)
			res.dynMoves++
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
	res.dyn, res.wally = scores[0], scores[1]
	return res
}

func TestDynamicLeavesMatch(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	dyn := loadDynLeaves(t)
	games, seed := envInt("DYN_GAMES", 4000), int64(envInt("DYN_SEED", 1))
	if dyn.LeaveWeight > 0 {
		fmt.Printf("Wally with leaves x%.3f vs Wally, %d games\n\n", dyn.LeaveWeight, games)
	} else if dyn.FishThr > 0 {
		fmt.Printf("Closed-board fishing rule (board before the move < %.2f: keeps of %d+ tiles x%.2f, blanks %v) vs Wally, %d games\n\n", dyn.FishThr, dyn.FishMinLen, dyn.FishFactor, dyn.FishBlanks, games)
	} else {
		fmt.Printf("Dynamic-leaves Wally (%s, adjustments x%.1f, leaves >= %.0f, blanks %v) vs Wally, %d games (each deal played twice, each side going first once)\n\n", os.Getenv("DYN_TABLE"), dyn.Scale, dyn.Min, dyn.Blanks, games)
	}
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
				r := playDynGame(gd, dyn, g%2 == 0, rand.New(rand.NewSource(seed*1000003+int64(g/2))))
				mu.Lock()
				done++
				d := r.dyn - r.wally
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
				moves += float64(r.dynMoves)
				switched += float64(r.switched)
				n := float64(done)
				rate := (wins + draws/2) / n
				se := math.Sqrt(rate * (1 - rate) / n)
				first := "Wally first"
				if g%2 == 0 {
					first = "Dyn first  "
				}
				fmt.Printf("game %5d  %s  Dyn %3d - Wally %3d  %s %+4d   |  running %5.1f%% ± %.1f  (%.0f-%.0f-%.0f)  avg spread %+.1f\n",
					done, first, r.dyn, r.wally, res, d, 100*rate, 196*se, wins, losses, draws, spread/n)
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
	fmt.Printf("\nRESULT: Dynamic Wally %.0f-%.0f-%.0f = %.1f%% ± %.1f%% (95%%), avg spread %+.1f; picked a different move than Wally on %.1f%% of its turns; %.0fs\n",
		wins, losses, draws, 100*rate, 196*math.Sqrt(rate*(1-rate)/n), spread/n, 100*switched/moves, time.Since(start).Seconds())
}
