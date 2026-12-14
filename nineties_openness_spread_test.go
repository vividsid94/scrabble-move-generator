package main

// TestOpennessSpread: how 90s Wally's board openness is spread across real
// Wally-vs-Wally positions, overall and at a given number of tiles down
// (OPEN_MIN..OPEN_MAX tiles on the board). Quick: no sims.
//
//   go test -run TestOpennessSpread -v   (OPEN_GAMES 2000, OPEN_MIN 50, OPEN_MAX 62)

import (
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
	"github.com/domino14/macondo/movegen"
)

func TestOpennessSpread(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	games, lo, hi := envInt("OPEN_GAMES", 2000), envInt("OPEN_MIN", 50), envInt("OPEN_MAX", 62)
	measure := boardOpenness
	marks := []float64{0.02, 0.06, 1.67}
	if os.Getenv("OPEN_MEASURE") == "once" {
		measure = opennessOncePerSpot
		marks = []float64{0.02, 0.06, 0.83, 1.00}
	}
	if os.Getenv("OPEN_MEASURE") == "hotspot" {
		measure = hotspotLoad
		marks = []float64{126.3, 166.5, 949.4}
	}
	var all, band []float64
	for g := 0; g < games; g++ {
		rng := rand.New(rand.NewSource(int64(g)*104729 + 7))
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
		p, down := 0, 0
		for turn := 0; turn < 60 && len(bag) > 0; turn++ {
			c := champStaticBest(gen, racks[p], len(bag), 0)
			if c.kind == champPlay {
				bd.PlayMove(c.m)
				cross_set.UpdateCrossSetsForMove(bd, c.m, gd, ld)
				down += len([]rune(usedTilesOf(c.m)))
				racks[p] = c.leave + draw(7-len([]rune(c.leave)))
				o := measure(bd)
				all = append(all, o)
				if down >= lo && down <= hi {
					band = append(band, o)
				}
			} else if c.kind == champExchange {
				drawn := draw(7 - len([]rune(c.leave)))
				bag = append(bag, []rune(c.exch)...)
				rng.Shuffle(len(bag), func(i, j int) { bag[i], bag[j] = bag[j], bag[i] })
				racks[p] = c.leave + drawn
			}
			p = 1 - p
		}
	}
	pct := func(xs []float64, v float64) float64 {
		n := 0
		for _, x := range xs {
			if x < v {
				n++
			}
		}
		return 100 * float64(n) / float64(len(xs))
	}
	for _, set := range []struct {
		name string
		xs   []float64
	}{{"all positions", all}, {"tiles down in range", band}} {
		xs := append([]float64(nil), set.xs...)
		sort.Float64s(xs)
		q := func(p float64) float64 { return xs[int(p*float64(len(xs)-1))] }
		t.Logf("%s (%d): 10%% %.2f  25%% %.2f  median %.2f  75%% %.2f  90%% %.2f  max %.2f", set.name, len(xs), q(.1), q(.25), q(.5), q(.75), q(.9), xs[len(xs)-1])
		for _, v := range marks {
			t.Logf("   %.2f is above %.0f%% of them", v, pct(xs, v))
		}
	}
}

// BenchmarkOpenness: cost of one boardOpenness call on a mid-game board,
// next to one move generation for a 7-tile rack on the same board.
//
//	go test -run XXX -bench Openness -benchtime 2s
func BenchmarkOpenness(b *testing.B) {
	if err := initService(); err != nil {
		b.Fatal(err)
	}
	gd, _, _ := resolveLexicon("")
	pos, _ := func() (probePosition, bool) {
		lexiconForProbe = gd
		for g := 0; ; g++ {
			if p, ok := probeFindPosition(rand.New(rand.NewSource(int64(g)))); ok {
				return p, true
			}
		}
	}()
	b.Run("openness", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			boardOpenness(pos.bd)
		}
	})
	gen := movegen.NewGordonGenerator(gd, pos.bd, ld)
	rack := string(pos.pool[:7])
	b.Run("movegen-7-tiles", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			champStaticBest(gen, rack, pos.bagLen, 0)
		}
	})
}

// TestKeptLeaves: how often Wally keeps each leave (1-5 tiles) in
// Wally-vs-Wally games, written as "leave,count" lines to KEPT_OUT.
func TestKeptLeaves(t *testing.T) {
	out := os.Getenv("KEPT_OUT")
	if out == "" {
		t.Skip("set KEPT_OUT")
	}
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, _ := resolveLexicon("")
	counts := map[string]int{}
	for g := 0; g < envInt("KEPT_GAMES", 3000); g++ {
		rng := rand.New(rand.NewSource(int64(g)*7919 + 3))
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
		p := 0
		for turn := 0; turn < 60 && len(bag) > 0; turn++ {
			c := champStaticBest(gen, racks[p], len(bag), 0)
			if n := len([]rune(c.leave)); n >= 1 && n <= 5 && c.kind != champPass {
				counts[c.leave]++
			}
			if c.kind == champPlay {
				bd.PlayMove(c.m)
				cross_set.UpdateCrossSetsForMove(bd, c.m, gd, ld)
				racks[p] = c.leave + draw(7-len([]rune(c.leave)))
			} else if c.kind == champExchange {
				drawn := draw(7 - len([]rune(c.leave)))
				bag = append(bag, []rune(c.exch)...)
				rng.Shuffle(len(bag), func(i, j int) { bag[i], bag[j] = bag[j], bag[i] })
				racks[p] = c.leave + drawn
			} else {
				break
			}
			p = 1 - p
		}
	}
	var b strings.Builder
	for k, n := range counts {
		fmt.Fprintf(&b, "%s,%d\n", k, n)
	}
	os.WriteFile(out, []byte(b.String()), 0o644)
	t.Logf("%d distinct leaves", len(counts))
}
