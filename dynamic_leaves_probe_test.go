package main

// Dynamic leaves, first probe (2026-12-13): what is a single kept tile
// worth on THIS board, and does that follow how bunched-up the board is?
// Defense-free and dictionary-free on the board side: the only board
// measures are tile closeness (density, spread, room).
//
// Positions: Wally vs Wally games, taking the first turn where the mover
// has 40-50 unseen tiles (the count is recorded). One position per game.
//
// Value of tile T on a board: draw 6 tiles from everything not on the board
// (PROBE_DRAWS times); for each draw, the best score + leave move with T as
// the 7th tile, minus the average over a random 7th tile (weighted by what's
// left). Same draws for every tile, so the comparison isn't luck.
//
//   PROBE_OUT=C:/path/probe.csv go test -run TestDynamicLeavesProbe -v -timeout 60m
//   PROBE_POSITIONS (400)  PROBE_DRAWS (150)  PROBE_SEED (11)
//   PROBE_DRAW_SEED (= PROBE_SEED): change it to re-measure the same positions with fresh draws

import (
	"bufio"
	"fmt"
	"math"
	"math/rand"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
	"github.com/domino14/macondo/movegen"
	"github.com/domino14/word-golib/kwg"
)

const probeTiles = "?ABCDEFGHIJKLMNOPQRSTUVWXYZ"

type probePosition struct {
	bd     *board.GameBoard
	pool   []rune // every tile not on the board (bag + both racks)
	bagLen int
	unseen int // from the mover's view: bag + opponent rack
}

// probeCloseness: three dictionary-free measures of how bunched the tiles are.
//   density: average number of other tiles in the 5x5 square around each tile
//   spread:  average distance of tiles from their centre of mass
//   room:    empty squares with no tile within 2 squares (king moves)
func probeCloseness(bd *board.GameBoard) (density, spread float64, room int) {
	occ := func(r, c int) bool { return r >= 0 && r < 15 && c >= 0 && c < 15 && bd.GetLetter(r, c) != 0 }
	var tiles [][2]int
	for r := 0; r < 15; r++ {
		for c := 0; c < 15; c++ {
			if occ(r, c) {
				tiles = append(tiles, [2]int{r, c})
			}
		}
	}
	if len(tiles) == 0 {
		return 0, 0, 225
	}
	var cr, cc float64
	for _, t := range tiles {
		n := 0
		for dr := -2; dr <= 2; dr++ {
			for dc := -2; dc <= 2; dc++ {
				if (dr != 0 || dc != 0) && occ(t[0]+dr, t[1]+dc) {
					n++
				}
			}
		}
		density += float64(n)
		cr += float64(t[0])
		cc += float64(t[1])
	}
	density /= float64(len(tiles))
	cr /= float64(len(tiles))
	cc /= float64(len(tiles))
	for _, t := range tiles {
		spread += math.Hypot(float64(t[0])-cr, float64(t[1])-cc)
	}
	spread /= float64(len(tiles))
	for r := 0; r < 15; r++ {
		for c := 0; c < 15; c++ {
			if occ(r, c) {
				continue
			}
			near := false
			for dr := -2; dr <= 2 && !near; dr++ {
				for dc := -2; dc <= 2; dc++ {
					if occ(r+dr, c+dc) {
						near = true
						break
					}
				}
			}
			if !near {
				room++
			}
		}
	}
	return density, spread, room
}

func probeBoardString(bd *board.GameBoard) string {
	var b strings.Builder
	for r := 0; r < 15; r++ {
		for c := 0; c < 15; c++ {
			ml := bd.GetLetter(r, c)
			if ml == 0 {
				b.WriteByte('.')
			} else {
				b.WriteString(ml.UserVisible(alph, false))
			}
		}
	}
	return b.String()
}

// probeFindPosition plays Wally vs Wally until the mover has 40-50 unseen.
func probeFindPosition(rng *rand.Rand) (probePosition, bool) {
	kg := lexiconForProbe
	bd := board.MakeBoard(board.CrosswordGameBoard)
	cross_set.GenAllCrossSets(bd, kg, ld)
	bd.UpdateAllAnchors()
	gen := movegen.NewGordonGenerator(kg, bd, ld)
	bag := []rune(standardTilePool)
	rng.Shuffle(len(bag), func(i, j int) { bag[i], bag[j] = bag[j], bag[i] })
	draw := func(n int) string {
		n = min(n, len(bag))
		s := string(bag[len(bag)-n:])
		bag = bag[:len(bag)-n]
		return s
	}
	racks := [2]string{draw(7), draw(7)}
	p := 0
	for turn := 0; turn < 60 && len(bag) > 0; turn++ {
		unseen := len(bag) + len([]rune(racks[1-p]))
		if unseen <= 50 {
			if unseen < 40 || len([]rune(racks[p])) != 7 {
				return probePosition{}, false
			}
			pool := []rune(string(bag) + racks[0] + racks[1])
			return probePosition{bd: bd, pool: pool, bagLen: len(bag), unseen: unseen}, true
		}
		c := champStaticBest(gen, racks[p], len(bag), 0)
		switch c.kind {
		case champPlay:
			bd.PlayMove(c.m)
			cross_set.UpdateCrossSetsForMove(bd, c.m, kg, ld)
			racks[p] = c.leave + draw(7-len([]rune(c.leave)))
		case champExchange:
			drawn := draw(7 - len([]rune(c.leave)))
			bag = append(bag, []rune(c.exch)...)
			rng.Shuffle(len(bag), func(i, j int) { bag[i], bag[j] = bag[j], bag[i] })
			racks[p] = c.leave + drawn
		}
		p = 1 - p
	}
	return probePosition{}, false
}

// probeValues: each tile's value on this board (NaN when it never fit).
func probeValues(pos probePosition, draws int, rng *rand.Rand) (vals [len(probeTiles)]float64, baseline float64) {
	bd := pos.bd.Copy()
	gen := movegen.NewGordonGenerator(lexiconForProbe, bd, ld)
	var sum [len(probeTiles)]float64
	var n [len(probeTiles)]int
	var baseSum float64
	poolCount := map[rune]int{}
	for _, t := range pos.pool {
		poolCount[t]++
	}
	shuffled := make([]rune, len(pos.pool))
	for d := 0; d < draws; d++ {
		copy(shuffled, pos.pool)
		for k := 0; k < 6; k++ {
			j := k + rng.Intn(len(shuffled)-k)
			shuffled[k], shuffled[j] = shuffled[j], shuffled[k]
		}
		six := string(shuffled[:6])
		left := map[rune]int{}
		for t, c := range poolCount {
			left[t] = c
		}
		for _, t := range six {
			left[t]--
		}
		var best [len(probeTiles)]float64
		var ok [len(probeTiles)]bool
		weighted, weight := 0.0, 0
		for i, t := range probeTiles {
			if left[t] <= 0 {
				continue
			}
			best[i] = champStaticBest(gen, six+string(t), pos.bagLen, 0).total
			ok[i] = true
			weighted += best[i] * float64(left[t])
			weight += left[t]
		}
		base := weighted / float64(weight)
		baseSum += base
		for i := range probeTiles {
			if ok[i] {
				sum[i] += best[i] - base
				n[i]++
			}
		}
	}
	for i := range probeTiles {
		vals[i] = math.NaN()
		if n[i] > 0 {
			vals[i] = sum[i] / float64(n[i])
		}
	}
	return vals, baseSum / float64(draws)
}

var lexiconForProbe *kwg.KWG

func TestDynamicLeavesProbe(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	lexiconForProbe = gd
	out := os.Getenv("PROBE_OUT")
	if out == "" {
		t.Skip("set PROBE_OUT to a csv path")
	}
	want := envInt("PROBE_POSITIONS", 400)
	draws := envInt("PROBE_DRAWS", 150)
	seed := int64(envInt("PROBE_SEED", 11))

	var positions []probePosition
	for g := 0; len(positions) < want; g++ {
		if pos, ok := probeFindPosition(rand.New(rand.NewSource(seed+int64(g)*104729))); ok {
			positions = append(positions, pos)
		}
	}
	t.Logf("%d positions found", len(positions))

	type row struct {
		vals     [len(probeTiles)]float64
		baseline float64
	}
	rows := make([]row, len(positions))
	start := time.Now()
	jobs := make(chan int)
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0
	for w := 0; w < champWorkerCount(); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				v, b := probeValues(positions[i], draws, rand.New(rand.NewSource(int64(envInt("PROBE_DRAW_SEED", int(seed)))*7919+int64(i))))
				mu.Lock()
				rows[i] = row{v, b}
				done++
				if done%50 == 0 || done == len(positions) {
					t.Logf("%d/%d positions (%.0fs)", done, len(positions), time.Since(start).Seconds())
				}
				mu.Unlock()
			}
		}()
	}
	for i := range positions {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	defer w.Flush()
	head := []string{"pos", "unseen", "bag", "density", "spread", "room", "baseline"}
	for _, t := range probeTiles {
		head = append(head, "v_"+map[rune]string{'?': "blank"}[t]+strings.Trim(string(t), "?"))
	}
	head = append(head, "board")
	fmt.Fprintln(w, strings.Join(head, ","))
	for i, pos := range positions {
		d, s, r := probeCloseness(pos.bd)
		cols := []string{fmt.Sprint(i), fmt.Sprint(pos.unseen), fmt.Sprint(pos.bagLen),
			fmt.Sprintf("%.3f", d), fmt.Sprintf("%.3f", s), fmt.Sprint(r), fmt.Sprintf("%.2f", rows[i].baseline)}
		for _, v := range rows[i].vals {
			if math.IsNaN(v) {
				cols = append(cols, "")
			} else {
				cols = append(cols, fmt.Sprintf("%.2f", v))
			}
		}
		cols = append(cols, probeBoardString(pos.bd))
		fmt.Fprintln(w, strings.Join(cols, ","))
	}
	t.Logf("wrote %s", out)
}

// TestDynamicLeavesBoards measures every tile on hand-typed boards
// (PROBE_BOARDS: a name line, then 15 rows, '.' empty, lowercase = blank;
// boards separated by a blank line). The 7th tile is hypothetical (it may
// be all played out); the 6 drawn tiles come from what's really left.
// Also lists where S's best plays land. PROBE_POINTS=1: pick the move by
// points + leave but count only its points (as the defense sims do).
//
//   PROBE_BOARDS=C:/path/boards.txt PROBE_DRAWS=2000 go test -run TestDynamicLeavesBoards -v
func TestDynamicLeavesBoards(t *testing.T) {
	path := os.Getenv("PROBE_BOARDS")
	if path == "" {
		t.Skip("set PROBE_BOARDS")
	}
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	draws := envInt("PROBE_DRAWS", 2000)
	pointsOnly := os.Getenv("PROBE_POINTS") == "1"
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, block := range strings.Split(strings.ReplaceAll(strings.TrimSpace(string(raw)), "\r\n", "\n"), "\n\n") {
		lines := strings.Split(strings.TrimSpace(block), "\n")
		name, rows := lines[0], lines[1:]
		bd := board.MakeBoard(board.CrosswordGameBoard)
		left := map[rune]int{}
		for _, r := range standardTilePool {
			left[r]++
		}
		played := 0
		for r, row := range rows {
			for c, ch := range row {
				if ch == '.' {
					continue
				}
				ml, err := alph.Val(string(ch))
				if err != nil {
					t.Fatalf("%s: bad tile %q", name, ch)
				}
				bd.SetLetter(r, c, ml)
				played++
				if ch >= 'a' && ch <= 'z' {
					left['?']--
				} else {
					left[ch]--
				}
			}
		}
		bd.TestSetTilesPlayed(played)
		cross_set.GenAllCrossSets(bd, gd, ld)
		bd.UpdateAllAnchors()
		gen := movegen.NewGordonGenerator(gd, bd, ld)
		var pool []rune
		for r, n := range left {
			for i := 0; i < n; i++ {
				pool = append(pool, r)
			}
		}
		sort.Slice(pool, func(i, j int) bool { return pool[i] < pool[j] })
		bagLen := len(pool) - 14
		rng := rand.New(rand.NewSource(11))

		var sum [len(probeTiles)]float64
		sPlays := map[string]int{}
		sUsed := 0
		shuffled := make([]rune, len(pool))
		baseSum := 0.0
		for d := 0; d < draws; d++ {
			copy(shuffled, pool)
			for k := 0; k < 6; k++ {
				j := k + rng.Intn(len(shuffled)-k)
				shuffled[k], shuffled[j] = shuffled[j], shuffled[k]
			}
			six := string(shuffled[:6])
			rem := map[rune]int{}
			for _, r := range shuffled[6:] {
				rem[r]++
			}
			var best [len(probeTiles)]float64
			weighted := 0.0
			for i, tl := range probeTiles {
				c := champStaticBest(gen, six+string(tl), bagLen, 0)
				best[i] = c.total
				if pointsOnly { // chosen by points + leave, scored by points (like the defense sims)
					best[i] = float64(c.score)
				}
				weighted += best[i] * float64(rem[tl])
				if tl == 'S' {
					desc := "exchange/pass"
					if c.kind == champPlay {
						desc = c.m.ShortDescription()
						if strings.Count(c.leave, "S") < strings.Count(six+"S", "S") {
							sUsed++
						}
					}
					sPlays[desc]++
				}
			}
			base := weighted / float64(len(shuffled)-6)
			baseSum += base
			for i := range probeTiles {
				sum[i] += best[i] - base
			}
		}
		d, s, r := probeCloseness(bd)
		t.Logf("=== %s: %d tiles down, %d left (bag %d), %d draws; density %.2f spread %.2f room %d; avg best %.1f",
			name, played, len(pool), bagLen, draws, d, s, r, baseSum/float64(draws))
		var b strings.Builder
		for i, tl := range probeTiles {
			fmt.Fprintf(&b, "%s %+.1f  ", map[bool]string{true: "?", false: string(tl)}[tl == '?'], sum[i]/float64(draws))
			if i%9 == 8 {
				b.WriteString("\n")
			}
		}
		t.Logf("tile values:\n%s", b.String())
		type kv struct {
			k string
			n int
		}
		var top []kv
		for k, n := range sPlays {
			top = append(top, kv{k, n})
		}
		sort.Slice(top, func(i, j int) bool { return top[i].n > top[j].n })
		t.Logf("S: best play used the S in %.0f%% of draws. Most common best plays with S added:", 100*float64(sUsed)/float64(draws))
		for i := 0; i < len(top) && i < 10; i++ {
			t.Logf("   %5.1f%%  %s", 100*float64(top[i].n)/float64(draws), top[i].k)
		}
	}
}

// TestDynamicLeavesOpenness: the probe again, but for whole leaves and with
// 90s Wally's board openness (7s + 8s lanes) recorded next to tile
// closeness. For each leave L: rack = L + (7 - len L) random tiles; value =
// average best move with that rack minus average best with 7 random tiles,
// using the same shuffles for every leave. Recorded twice for the best
// points + leave move: its points, and its points + leave.
//
//   PROBE_OUT=C:/path/out.csv go test -run TestDynamicLeavesOpenness -v -timeout 60m
//   PROBE_LEAVES (?,S,EINT,ERS,S?)  PROBE_POSITIONS (1000)  PROBE_DRAWS (300)  PROBE_SEED (11)
func TestDynamicLeavesOpenness(t *testing.T) {
	out := os.Getenv("PROBE_OUT")
	if out == "" {
		t.Skip("set PROBE_OUT to a csv path")
	}
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	lexiconForProbe = gd
	leaves := strings.Split(os.Getenv("PROBE_LEAVES"), ",")
	if os.Getenv("PROBE_LEAVES") == "" {
		leaves = []string{"?", "S", "EINT", "ERS", "S?"}
	}
	want := envInt("PROBE_POSITIONS", 1000)
	draws := envInt("PROBE_DRAWS", 300)
	seed := int64(envInt("PROBE_SEED", 11))

	var positions []probePosition
	for g := 0; len(positions) < want; g++ {
		if pos, ok := probeFindPosition(rand.New(rand.NewSource(seed + int64(g)*104729))); ok {
			positions = append(positions, pos)
		}
	}
	type result struct{ pts, eq []float64 } // per leave
	results := make([]result, len(positions))
	start := time.Now()
	jobs := make(chan int)
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0
	for w := 0; w < champWorkerCount(); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				pos := positions[i]
				bd := pos.bd.Copy()
				gen := movegen.NewGordonGenerator(gd, bd, ld)
				rng := rand.New(rand.NewSource(seed*7919 + int64(i)))
				poolCount := map[rune]int{}
				for _, r := range pos.pool {
					poolCount[r]++
				}
				ptsSum := make([]float64, len(leaves))
				eqSum := make([]float64, len(leaves))
				shuffled := append([]rune(nil), pos.pool...)
				for d := 0; d < draws; d++ {
					rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
					base := champStaticBest(gen, string(shuffled[:7]), pos.bagLen, 0)
					for li, leave := range leaves {
						// Fill with the shuffle's tiles, skipping the copies the
						// leave itself uses (so tile counts stay real).
						avail := map[rune]int{}
						for r, n := range poolCount {
							avail[r] = n
						}
						for _, r := range leave {
							avail[r]--
						}
						need := 7 - len([]rune(leave))
						fill := make([]rune, 0, need)
						for _, r := range shuffled {
							if len(fill) == need {
								break
							}
							if avail[r] > 0 {
								// a tile the leave holds is only available beyond its copies
								fill = append(fill, r)
								avail[r]--
							}
						}
						c := champStaticBest(gen, leave+string(fill), pos.bagLen, 0)
						ptsSum[li] += float64(c.score - base.score)
						eqSum[li] += c.total - base.total
					}
				}
				r := result{make([]float64, len(leaves)), make([]float64, len(leaves))}
				for li := range leaves {
					r.pts[li] = ptsSum[li] / float64(draws)
					r.eq[li] = eqSum[li] / float64(draws)
				}
				mu.Lock()
				results[i] = r
				done++
				if done%100 == 0 || done == len(positions) {
					t.Logf("%d/%d positions (%.0fs)", done, len(positions), time.Since(start).Seconds())
				}
				mu.Unlock()
			}
		}()
	}
	for i := range positions {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	defer w.Flush()
	head := []string{"pos", "unseen", "tilesDown", "openness", "open7", "open8", "density"}
	for _, l := range leaves {
		name := strings.ReplaceAll(l, "?", "_")
		head = append(head, "pts_"+name, "eq_"+name)
	}
	head = append(head, "board")
	fmt.Fprintln(w, strings.Join(head, ","))
	for i, pos := range positions {
		d, _, _ := probeCloseness(pos.bd)
		cols := []string{fmt.Sprint(i), fmt.Sprint(pos.unseen), fmt.Sprint(100 - len(pos.pool)),
			fmt.Sprintf("%.4f", boardOpenness(pos.bd)), fmt.Sprintf("%.4f", sevenLetterOpenness(pos.bd)),
			fmt.Sprintf("%.4f", eightLetterOpenness(pos.bd)), fmt.Sprintf("%.3f", d)}
		for li := range leaves {
			cols = append(cols, fmt.Sprintf("%.2f", results[i].pts[li]), fmt.Sprintf("%.2f", results[i].eq[li]))
		}
		cols = append(cols, probeBoardString(pos.bd))
		fmt.Fprintln(w, strings.Join(cols, ","))
	}
	t.Logf("wrote %s", out)
}

// TestBlankBreakdown: sanity check on the blank's "points" value. Same
// positions and shared shuffles as the probes; for ? + 6 random tiles vs 7
// random tiles (Wally's points + leave pick both times) it splits the
// difference into: how often the pick plays the blank, how often it's a
// bingo, and the points when the blank is played vs kept.
//
//   go test -run TestBlankBreakdown -v   (PROBE_POSITIONS 150, PROBE_DRAWS 200)
func TestBlankBreakdown(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	lexiconForProbe = gd
	want, draws := envInt("PROBE_POSITIONS", 150), envInt("PROBE_DRAWS", 200)
	var positions []probePosition
	for g := 0; len(positions) < want; g++ {
		if pos, ok := probeFindPosition(rand.New(rand.NewSource(11 + int64(g)*104729))); ok {
			positions = append(positions, pos)
		}
	}
	isBingo := func(c champChoice) bool { return c.kind == champPlay && len([]rune(usedTilesOf(c.m))) == 7 }
	type tally struct {
		n, played, blankBingo, randBingo, randBlank       int
		blankPts, randPts, ptsPlayed, ptsKept, eqB, eqR float64
		nPlayed, nKept                                   int
	}
	var mu sync.Mutex
	var tot tally
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < champWorkerCount(); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				pos := positions[i]
				gen := movegen.NewGordonGenerator(gd, pos.bd.Copy(), ld)
				rng := rand.New(rand.NewSource(int64(i) + 77))
				var tl tally
				shuffled := append([]rune(nil), pos.pool...)
				for d := 0; d < draws; d++ {
					rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
					random := string(shuffled[:7])
					var fill []rune
					skipped := false
					for _, r := range shuffled {
						if len(fill) == 6 {
							break
						}
						if r == '?' && !skipped { // the leave's own blank
							skipped = true
							continue
						}
						fill = append(fill, r)
					}
					cb := champStaticBest(gen, "?"+string(fill), pos.bagLen, 0)
					cr := champStaticBest(gen, random, pos.bagLen, 0)
					tl.n++
					tl.blankPts += float64(cb.score)
					tl.randPts += float64(cr.score)
					tl.eqB += cb.total
					tl.eqR += cr.total
					if strings.Count(cb.leave, "?") < strings.Count("?"+string(fill), "?") {
						tl.played++
						tl.nPlayed++
						tl.ptsPlayed += float64(cb.score)
					} else {
						tl.nKept++
						tl.ptsKept += float64(cb.score)
					}
					if isBingo(cb) {
						tl.blankBingo++
					}
					if isBingo(cr) {
						tl.randBingo++
					}
					if strings.Contains(random, "?") {
						tl.randBlank++
					}
				}
				mu.Lock()
				tot.n += tl.n
				tot.played += tl.played
				tot.blankBingo += tl.blankBingo
				tot.randBingo += tl.randBingo
				tot.randBlank += tl.randBlank
				tot.blankPts += tl.blankPts
				tot.randPts += tl.randPts
				tot.eqB += tl.eqB
				tot.eqR += tl.eqR
				tot.ptsPlayed += tl.ptsPlayed
				tot.ptsKept += tl.ptsKept
				tot.nPlayed += tl.nPlayed
				tot.nKept += tl.nKept
				mu.Unlock()
			}
		}()
	}
	for i := range positions {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	n := float64(tot.n)
	t.Logf("%d positions x %d draws", len(positions), draws)
	t.Logf("avg points: ? + 6 random %.1f, 7 random %.1f -> blank adds %.1f points", tot.blankPts/n, tot.randPts/n, (tot.blankPts-tot.randPts)/n)
	t.Logf("avg points + leave: %.1f vs %.1f -> %.1f", tot.eqB/n, tot.eqR/n, (tot.eqB-tot.eqR)/n)
	t.Logf("Wally's pick plays the blank %.0f%% of the time (avg %.1f pts); keeps it %.0f%% (avg %.1f pts)",
		100*float64(tot.nPlayed)/n, tot.ptsPlayed/float64(max(tot.nPlayed, 1)), 100*float64(tot.nKept)/n, tot.ptsKept/float64(max(tot.nKept, 1)))
	t.Logf("bingo rate: with blank %.0f%%, random rack %.0f%% (random racks held a blank %.0f%% of the time)",
		100*float64(tot.blankBingo)/n, 100*float64(tot.randBingo)/n, 100*float64(tot.randBlank)/n)
}
