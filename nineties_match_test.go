package main

// 90s Wally tests for the openness change (2026-12-13: each hook spot and
// floater counts once, by its best lane).
//
// TestNinetiesBingoCurve re-measures opponentBingoCurve on boardOpenness
// (CURVE_ONCE=1: on opennessOncePerSpot instead): Wally-vs-Wally games; after every move made with tiles left in
// the bag, the openness of the board it leaves and whether the opponent
// bingos next turn. Prints the curve as Go.
//
//   go test -run TestNinetiesBingoCurve -v -timeout 0   (CURVE_GAMES 6000, CURVE_SEED 7)
//
// TestNinetiesMatch: 90s Wally (default config: bingo + hotspot defense) vs
// plain Wally, each deal played twice. NW_BOARDONLY=1: bingo defense ignores
// the unseen tiles (BingoDefenseConfig.BoardOnly), as before 2026-12-14.
//
//   go test -run TestNinetiesMatch -v -timeout 0   (NW_GAMES 20000, NW_SEED 1)

import (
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
	macondomove "github.com/domino14/macondo/move"
	"github.com/domino14/macondo/movegen"
	"github.com/domino14/word-golib/kwg"
	"github.com/domino14/word-golib/tilemapping"
)

// ninetiesGame plays one game. pick0 chooses player 0's move; player 1 is
// plain Wally. onMove (optional) sees every move: the player, the board
// after it, tiles left in the bag after it, whether it was a bingo, and the
// tiles the mover can't see after it (bag + opponent's rack).
func ninetiesGame(gd *kwg.KWG, first int, rng *rand.Rand,
	pick0 func(bd *board.GameBoard, rack string, bagLen, my, opp int, unseen string) champChoice,
	onMove func(p int, bd *board.GameBoard, bagAfter int, bingo bool, unseen string)) [2]int {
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
			c = pick0(bd, racks[0], len(bag), scores[0], scores[1], string(bag)+racks[1])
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
			onMove(p, bd, len(bag), bingo, string(bag)+racks[1-p])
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
	measure := boardOpenness
	if os.Getenv("CURVE_ONCE") == "1" {
		measure = opennessOncePerSpot
	}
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
					func(p int, bd *board.GameBoard, bagAfter int, bingo bool, _ string) {
						if pending >= 0 {
							mine = append(mine, obs{pending, bingo})
						}
						pending = -1
						if bagAfter > 0 {
							pending = measure(bd)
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
	{ // correlation between openness and the opponent bingoing next turn
		var sx, sy, sxx, sxy float64
		for _, o := range all {
			y := 0.0
			if o.bingo {
				y = 1
			}
			sx, sy, sxx, sxy = sx+o.open, sy+y, sxx+o.open*o.open, sxy+o.open*y
		}
		n := float64(len(all))
		mx, my := sx/n, sy/n
		r := (sxy/n - mx*my) / math.Sqrt((sxx/n-mx*mx)*my*(1-my))
		fmt.Printf("correlation r = %.3f (bingo rate %.1f%%)\n", r, 100*my)
		for _, q := range []float64{0.1, 0.25, 0.5, 0.75, 0.9} {
			lo := int(q * n)
			fmt.Printf("  %2.0f%% of turns below openness %.2f\n", 100*q, all[lo].open)
		}
	}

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
	label := "90s Wally"
	var cfg RulesBotConfig
	if os.Getenv("NW_BOARDONLY") == "1" {
		cfg.BingoDefense.BoardOnly = true
		label = "90s Wally (bingo chance from the board only)"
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
				pick := func(bd *board.GameBoard, rack string, bagLen, my, opp int, unseen string) champChoice {
					cands := champCandidates(gd, bd, rack, bagLen)
					if len(cands) == 0 {
						return champChoice{kind: champPass, leave: sortLeaveString(rack)}
					}
					myMoves++
					sc := make([]scoredCandidate, len(cands))
					for i, c := range cands {
						sc[i] = scoredCandidate{isExchange: c.kind == champExchange, move: c.m, exchangeTiles: c.exch, leave: c.leave, total: c.total}
					}
					idx, _, _ := rulesBotPick(cfg, sc, bd, gd, my, opp, bagLen, unseen)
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

// TestNinetiesSampleBoards writes boards from Wally-vs-Wally games in the
// PROBE_BOARDS format: SAMPLE_PER (3) each early (bag about 75), middle
// (about 45) and late (about 15), each from its own game, to SAMPLE_OUT.
func TestNinetiesSampleBoards(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	per, seed := envInt("SAMPLE_PER", 3), int64(envInt("SAMPLE_SEED", 21))
	stages := []struct {
		name string
		bag  int
	}{{"early", 75}, {"middle", 45}, {"late", 15}}
	var out strings.Builder
	g := 0
	for _, st := range stages {
		for k := 0; k < per; k++ {
			g++
			taken := false
			ninetiesGame(gd, g%2, rand.New(rand.NewSource(seed*1000003+int64(g))), nil,
				func(p int, bd *board.GameBoard, bagAfter int, bingo bool, _ string) {
					if taken || bagAfter > st.bag {
						return
					}
					taken = true
					s := probeBoardString(bd)
					fmt.Fprintf(&out, "%s %d (bag %d)\n", st.name, k+1, bagAfter)
					for r := 0; r < 15; r++ {
						out.WriteString(s[r*15:r*15+15] + "\n")
					}
					out.WriteString("\n")
				})
		}
	}
	if err := os.WriteFile(os.Getenv("SAMPLE_OUT"), []byte(out.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestOpennessBingoCheck: does openness rank boards by how bingo-friendly
// they are? CHECK_POSITIONS (10) boards from Wally-vs-Wally games at random
// stages (bag 10-85); for each, CHECK_RACKS (1000) random 7-tile racks from
// the tiles not on the board, and how often any bingo fits (move generator,
// any 7-tile play). Then correlation with openness, boardOpenness ("old": every lane) and opennessOncePerSpot ("new").
// CHECK_OUT (optional) writes the boards in PROBE_BOARDS format.
func TestOpennessBingoCheck(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	nPos, nRacks, seed := envInt("CHECK_POSITIONS", 10), envInt("CHECK_RACKS", 1000), int64(envInt("CHECK_SEED", 31))
	type pos struct {
		name          string
		bd            *board.GameBoard
		pool          []rune
		bag           int
		newO, oldO, p float64
	}
	var ps []*pos
	for g := 0; len(ps) < nPos; g++ {
		rng := rand.New(rand.NewSource(seed*1000003 + int64(g)))
		target := 10 + rng.Intn(76)
		var got *pos
		ninetiesGame(gd, g%2, rng, nil, func(p int, bd *board.GameBoard, bagAfter int, bingo bool, _ string) {
			if got != nil || bagAfter > target {
				return
			}
			s := probeBoardString(bd)
			pool := map[rune]int{}
			for _, r := range standardTilePool {
				pool[r]++
			}
			for _, r := range s {
				switch {
				case r == '.':
				case r >= 'a' && r <= 'z':
					pool['?']--
				default:
					pool[r]--
				}
			}
			var unseen []rune
			for r, n := range pool {
				for i := 0; i < n; i++ {
					unseen = append(unseen, r)
				}
			}
			sort.Slice(unseen, func(i, j int) bool { return unseen[i] < unseen[j] })
			got = &pos{bd: bd.Copy(), pool: unseen, bag: bagAfter}
		})
		if got == nil {
			continue
		}
		got.name = fmt.Sprintf("board %d (bag %d)", len(ps)+1, got.bag)
		got.oldO = boardOpenness(got.bd)
		got.newO = opennessOncePerSpot(got.bd)
		ps = append(ps, got)
	}
	if out := os.Getenv("CHECK_OUT"); out != "" {
		var b strings.Builder
		for _, p := range ps {
			s := probeBoardString(p.bd)
			b.WriteString(p.name + "\n")
			for r := 0; r < 15; r++ {
				b.WriteString(s[r*15:r*15+15] + "\n")
			}
			b.WriteString("\n")
		}
		os.WriteFile(out, []byte(b.String()), 0o644)
	}
	start := time.Now()
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < champWorkerCount(); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				p := ps[i]
				gen := movegen.NewGordonGenerator(gd, p.bd, ld)
				rng := rand.New(rand.NewSource(seed*7919 + int64(i)))
				pool := append([]rune(nil), p.pool...)
				hits := 0
				for k := 0; k < nRacks; k++ {
					rng.Shuffle(len(pool), func(a, b int) { pool[a], pool[b] = pool[b], pool[a] })
					for _, m := range gen.GenAll(tilemapping.RackFromString(string(pool[:7]), alph), false) {
						if m.Action() == macondomove.MoveTypePlay && m.TilesPlayed() == 7 {
							hits++
							break
						}
					}
				}
				p.p = float64(hits) / float64(nRacks)
			}
		}()
	}
	for i := range ps {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	if out := os.Getenv("CHECK_CSV"); out != "" { // per board, for fitting other measures
		var b strings.Builder
		b.WriteString("bag,bingo,old,new,o7,o8,pool,board\n")
		for _, p := range ps {
			opennessParts := []float64{sevenLetterOpenness(p.bd), eightLetterOpenness(p.bd)}
			fmt.Fprintf(&b, "%d,%.4f,%.4f,%.4f,%.4f,%.4f,%s,%s\n", p.bag, p.p, p.oldO, p.newO, opennessParts[0], opennessParts[1], string(p.pool), probeBoardString(p.bd))
		}
		os.WriteFile(out, []byte(b.String()), 0o644)
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].p < ps[j].p })
	if len(ps) <= 30 {
		fmt.Printf("%-20s %8s %8s %8s\n", "", "bingo%", "new", "old")
		for _, p := range ps {
			fmt.Printf("%-20s %7.1f%% %8.2f %8.2f\n", p.name, 100*p.p, p.newO, p.oldO)
		}
	}
	pearson := func(x, y []float64) float64 {
		var sx, sy, sxx, syy, sxy float64
		for i := range x {
			sx, sy, sxx, syy, sxy = sx+x[i], sy+y[i], sxx+x[i]*x[i], syy+y[i]*y[i], sxy+x[i]*y[i]
		}
		n := float64(len(x))
		return (sxy/n - sx/n*sy/n) / math.Sqrt((sxx/n-sx*sx/n/n)*(syy/n-sy*sy/n/n))
	}
	ranks := func(v []float64) []float64 {
		idx := make([]int, len(v))
		for i := range idx {
			idx[i] = i
		}
		sort.Slice(idx, func(a, b int) bool { return v[idx[a]] < v[idx[b]] })
		r := make([]float64, len(v))
		for k, i := range idx {
			r[i] = float64(k)
		}
		return r
	}
	var bp, nw, od []float64
	for _, p := range ps {
		bp, nw, od = append(bp, p.p), append(nw, p.newO), append(od, p.oldO)
	}
	fmt.Printf("\n%d boards x %d racks in %.0fs\n", len(ps), nRacks, time.Since(start).Seconds())
	fmt.Printf("new (each spot once): r = %.2f, rank r = %.2f\n", pearson(nw, bp), pearson(ranks(nw), ranks(bp)))
	fmt.Printf("old (every lane):     r = %.2f, rank r = %.2f\n", pearson(od, bp), pearson(ranks(od), ranks(bp)))
	// Bag size: its own link to bingo %, openness controlling for it, and
	// openness within bag bands.
	var bg []float64
	for _, p := range ps {
		bg = append(bg, float64(p.bag))
	}
	partial := func(x []float64) float64 {
		rxy, rxz, ryz := pearson(x, bp), pearson(x, bg), pearson(bp, bg)
		return (rxy - rxz*ryz) / math.Sqrt((1-rxz*rxz)*(1-ryz*ryz))
	}
	fmt.Printf("bag size vs bingo %%: r = %.2f; bag vs openness: new %.2f, old %.2f\n", pearson(bg, bp), pearson(bg, nw), pearson(bg, od))
	fmt.Printf("controlling for bag size: new r = %.2f, old r = %.2f\n", partial(nw), partial(od))
	// Openness standardized by bag size: compared with typical openness at
	// that bag size (from CHECK_REF Wally-vs-Wally games, bag groups of 5).
	{
		type acc struct{ n, s, ss float64 }
		ref := map[int]*acc{}
		var refAll [][2]float64 // bag group, openness
		for g := 0; g < envInt("CHECK_REF", 3000); g++ {
			ninetiesGame(gd, g%2, rand.New(rand.NewSource(seed*31337+int64(g))), nil, func(p int, bd *board.GameBoard, bagAfter int, bingo bool, unseen string) {
				if bagAfter == 0 {
					return
				}
				o, k := boardOpenness(bd), bagAfter/5
				if ref[k] == nil {
					ref[k] = &acc{}
				}
				ref[k].n, ref[k].s, ref[k].ss = ref[k].n+1, ref[k].s+o, ref[k].ss+o*o
				refAll = append(refAll, [2]float64{float64(k), o})
			})
		}
		var z, pct []float64
		for _, p := range ps {
			k := p.bag / 5
			a := ref[k]
			m := a.s / a.n
			sd := math.Sqrt(a.ss/a.n - m*m)
			z = append(z, (p.oldO-m)/sd)
			below, tot := 0.0, 0.0
			for _, r := range refAll {
				if int(r[0]) == k {
					tot++
					if r[1] < p.oldO {
						below++
					}
				}
			}
			pct = append(pct, below/tot)
		}
		fmt.Printf("old openness standardized by bag size: z-score r = %.2f, percentile-at-that-bag r = %.2f (raw r = %.2f)\n", pearson(z, bp), pearson(pct, bp), pearson(od, bp))
		fmt.Printf("  bag size + standardized openness together: R = %.2f; bag + raw openness: R = %.2f\n", multiR(bg, z, bp, pearson), multiR(bg, od, bp, pearson))
	}
	for _, band := range [][2]int{{10, 34}, {35, 59}, {60, 85}} {
		var b2, n2, o2 []float64
		for _, p := range ps {
			if p.bag >= band[0] && p.bag <= band[1] {
				b2, n2, o2 = append(b2, p.p), append(n2, p.newO), append(o2, p.oldO)
			}
		}
		if len(b2) > 5 {
			fmt.Printf("  bag %d-%d (%d boards): new r = %.2f, old r = %.2f\n", band[0], band[1], len(b2), pearson(n2, b2), pearson(o2, b2))
		}
	}
}

// multiR: multiple correlation of y on two predictors.
func multiR(x1, x2, y []float64, pearson func(a, b []float64) float64) float64 {
	r1, r2, r12 := pearson(x1, y), pearson(x2, y), pearson(x1, x2)
	return math.Sqrt((r1*r1 + r2*r2 - 2*r1*r2*r12) / (1 - r12*r12))
}

// TestNinetiesBingoFit writes Wally-vs-Wally turns for fitting opponent bingo
// chance: after every move made with tiles left in the bag, the board's
// openness, the tiles the mover can't see (bag + opponent rack), and whether
// the opponent bingoed next turn. FIT_OUT (csv), FIT_GAMES 10000, FIT_SEED 9.
func TestNinetiesBingoFit(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	games, seed := envInt("FIT_GAMES", 10000), int64(envInt("FIT_SEED", 9))
	var mu sync.Mutex
	var b strings.Builder
	b.WriteString("open,bag,unseen,bingo\n")
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < champWorkerCount(); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for g := range jobs {
				var rows []string
				pending := ""
				ninetiesGame(gd, g%2, rand.New(rand.NewSource(seed*1000003+int64(g))), nil,
					func(p int, bd *board.GameBoard, bagAfter int, bingo bool, unseen string) {
						if pending != "" {
							y := 0
							if bingo {
								y = 1
							}
							rows = append(rows, fmt.Sprintf("%s,%d", pending, y))
						}
						pending = ""
						if bagAfter > 0 {
							pending = fmt.Sprintf("%.4f,%d,%s", boardOpenness(bd), bagAfter, unseen)
						}
					})
				mu.Lock()
				for _, r := range rows {
					b.WriteString(r + "\n")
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
	if err := os.WriteFile(os.Getenv("FIT_OUT"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}
