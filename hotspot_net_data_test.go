package main

// Hotspot net, step 1: training data (2026-12-14). Test only.
//
// Boards come from Wally-vs-Wally games (about half the moves made with
// tiles left in the bag, chosen at random). For each board, NET_RACKS random
// racks are dealt from the tiles the mover can't see (bag + the opponent's
// rack - where the opponent's next rack really comes from), and plain Wally
// picks his move with each, as in Visualize. Per board we keep the
// average score, the bingo rate, and how often each square got a new tile.
// Sims run here only, offline: the model trained on this reads the board.
//
//   NET_OUT=data.jsonl go test -run TestHotspotNetData -v -timeout 0
//   (NET_GAMES 1700, NET_RACKS 128, NET_SEED 1)

import (
	"bufio"
	"encoding/json"
	"math"
	"math/rand"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/movegen"
)

type netBoard struct {
	Game    int       `json:"game"`
	Board   string    `json:"board"`  // 225 chars, '.' empty, lower case = blank
	Unseen  string    `json:"unseen"` // tiles the player to move can't see
	Bag     int       `json:"bag"`
	Racks   int       `json:"racks"`
	Score   float64   `json:"score"` // average score of Wally's pick
	ScoreSD float64   `json:"scoreSD"`
	Bingo   float64   `json:"bingo"` // share of racks that bingo
	Heat    []float64 `json:"heat"`  // 225: share of racks putting a new tile there
	// Non-bingo racks only (exchanges count 0): average score, its sd, how
	// many racks, and their heat (share of those racks).
	NonBingo   float64   `json:"nonBingo"`
	NonBingoSD float64   `json:"nonBingoSD"`
	NonBingoN  int       `json:"nonBingoN"`
	NBHeat     []float64 `json:"nbHeat"`
}

type netNB struct {
	n                   int
	sum, sum2, mean, sd float64
	heat                []float64
}

// netSimBoard deals racks from unseen and records what Wally does.
func netSimBoard(gen *movegen.GordonGenerator, unseen []rune, bag, racks int, rng *rand.Rand) (score, sd, bingo float64, heat []float64, nb netNB) {
	heat = make([]float64, 225)
	nb.heat = make([]float64, 225)
	pool := append([]rune(nil), unseen...)
	n := min(7, len(pool))
	var sum, sum2 float64
	for k := 0; k < racks; k++ {
		rng.Shuffle(len(pool), func(a, b int) { pool[a], pool[b] = pool[b], pool[a] })
		rack := string(pool[:n])
		c := champStaticBest(gen, rack, bag, 0)
		s := 0.0
		isBingo := false
		if c.kind == champPlay {
			s = float64(c.score)
			if c.m.TilesPlayed() == 7 {
				bingo++
				isBingo = true
			}
			r, col, vertical := c.m.CoordsAndVertical()
			for i, t := range c.m.Tiles() {
				if t == 0 {
					continue
				}
				rr, cc := r, col+i
				if vertical {
					rr, cc = r+i, col
				}
				heat[rr*15+cc]++
				if !isBingo {
					nb.heat[rr*15+cc]++
				}
			}
		}
		if !isBingo {
			nb.n++
			nb.sum += s
			nb.sum2 += s * s
		}
		sum += s
		sum2 += s * s
	}
	fr := float64(racks)
	score = sum / fr
	sd = sum2/fr - score*score
	if sd > 0 {
		sd = math.Sqrt(sd)
	} else {
		sd = 0
	}
	for i := range heat {
		heat[i] /= fr
	}
	if nb.n > 0 {
		k := float64(nb.n)
		nb.mean = nb.sum / k
		nb.sd = math.Sqrt(math.Max(0, nb.sum2/k-nb.mean*nb.mean))
		for i := range nb.heat {
			nb.heat[i] /= k
		}
	}
	return score, sd, bingo / fr, heat, nb
}

func TestHotspotNetData(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	nGames, nRacks, seed := envInt("NET_GAMES", 1700), envInt("NET_RACKS", 128), int64(envInt("NET_SEED", 1))
	f, err := os.Create(os.Getenv("NET_OUT"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	defer w.Flush()
	var mu sync.Mutex
	done, boards := 0, 0
	start := time.Now()
	jobs := make(chan int)
	var wg sync.WaitGroup
	for k := 0; k < champWorkerCount(); k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for g := range jobs {
				rng := rand.New(rand.NewSource(seed*1000003 + int64(g)))
				pick := rand.New(rand.NewSource(seed*7919 + int64(g)))
				var out []netBoard
				ninetiesGame(gd, g%2, rng, nil, func(p int, bd *board.GameBoard, bagAfter int, bingo bool, unseen string) {
					if bagAfter == 0 || pick.Intn(2) == 1 {
						return
					}
					cp := bd.Copy()
					gen := movegen.NewGordonGenerator(gd, cp, ld)
					s, sd, b, h, nb := netSimBoard(gen, []rune(unseen), bagAfter, nRacks, pick)
					out = append(out, netBoard{Game: g, Board: probeBoardString(cp), Unseen: unseen, Bag: bagAfter,
						Racks: nRacks, Score: s, ScoreSD: sd, Bingo: b, Heat: h,
						NonBingo: nb.mean, NonBingoSD: nb.sd, NonBingoN: nb.n, NBHeat: nb.heat})
				})
				mu.Lock()
				for _, nb := range out {
					js, _ := json.Marshal(nb)
					w.Write(js)
					w.WriteByte('\n')
				}
				boards += len(out)
				done++
				if done%100 == 0 {
					t.Logf("%d games, %d boards, %s", done, boards, time.Since(start).Round(time.Second))
				}
				mu.Unlock()
			}
		}()
	}
	for g := 0; g < nGames; g++ {
		jobs <- g
	}
	close(jobs)
	wg.Wait()
	t.Logf("done: %d games, %d boards, %s", done, boards, time.Since(start).Round(time.Second))
}
