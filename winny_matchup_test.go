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
	"sort"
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
	rules                 map[string]*ruleTally
	gcg                   []string // the game as GCG lines (WINNY_GCG set)
}

// ruleTally: how often a sid1 rule chose the move, how often that wasn't
// Wally's move, and the equity given up / opponent average saved.
type ruleTally struct {
	n, moved      int
	behind, saved float64
}

func (r winnyResult) addRule(rule string, behind, saved float64) {
	t := r.rules[rule]
	if t == nil {
		t = &ruleTally{}
		r.rules[rule] = t
	}
	t.n++
	if behind > 0.01 {
		t.moved++
	}
	t.behind += behind
	t.saved += saved
}

// winnyNote: the GCG note under one of Winny's moves - how she chose it
// and, for defense turns, the moves she weighed in Wally's order.
func winnyNote(t winnyTurn) []string {
	how := t.how
	if t.rule != "" {
		how = t.rule
	}
	out := []string{fmt.Sprintf("Winny: %s", how)}
	if len(t.candidates) == 0 {
		return out
	}
	rows := append([]WinnyCandidate(nil), t.candidates...)
	sort.Slice(rows, func(i, j int) bool { return rows[i].staticRank < rows[j].staticRank })
	for _, c := range rows {
		d := "exch " + c.choice.exch
		if c.choice.kind == champPlay {
			d = c.choice.m.ShortDescription()
		}
		mark := "  "
		if c.choice == t.choice {
			mark = "->"
		}
		out = append(out, fmt.Sprintf("%s #%d %s (%d)  equity %.1f  opp %.1f  bingo %.0f%%", mark, c.staticRank, d, c.choice.score, c.choice.total, c.AvgReply, c.BingoPct))
	}
	return out
}

func playWinnyGame(gd *kwg.KWG, cfg WinnyConfig, winnyFirst bool, rng *rand.Rand, logf func(string, ...any)) winnyResult {
	wantGCG := os.Getenv("WINNY_GCG") != ""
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
	res := winnyResult{rules: map[string]*ruleTally{}}

	for turn := 0; turn < 200; turn++ {
		var c champChoice
		how := ""
		rackBefore := racks[p]
		var note []string
		if p == 0 {
			start := time.Now()
			turnCfg := cfg
			turnCfg.FirstTurn = res.winnyTurns == 0
			t := winnyPick(gd, bd, racks[0], []rune(string(bag)+racks[1]), scores[0], scores[1], len(bag), scoreless, turnCfg, rng)
			res.thinking += time.Since(start)
			res.winnyTurns++
			c, how = t.choice, t.how
			winnyLastCandidates = t.candidates
			if t.rule != "" {
				res.addRule(t.rule, t.behind, t.saved)
			}
			if wantGCG {
				note = winnyNote(t)
			}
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
		if wantGCG {
			name := []string{"Winny", "Wally"}[p]
			switch c.kind {
			case champPlay:
				res.gcg = append(res.gcg, fmt.Sprintf(">%s: %s %s +%d %d", name, rackBefore, c.m.ShortDescription(), c.score, scores[p]+c.score))
			case champExchange:
				res.gcg = append(res.gcg, fmt.Sprintf(">%s: %s -%s +0 %d", name, rackBefore, c.exch, scores[p]))
			default:
				res.gcg = append(res.gcg, fmt.Sprintf(">%s: %s - +0 %d", name, rackBefore, scores[p]))
			}
			for _, n := range note {
				res.gcg = append(res.gcg, "#note "+n)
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
			if wantGCG {
				res.gcg = append(res.gcg, fmt.Sprintf(">%s:  (%s) +%d %d", []string{"Winny", "Wally"}[p], racks[1-p], 2*rackPointValue(racks[1-p]), scores[p]))
			}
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

// writeWinnyGCG saves one test game for the Viewer: <dir>/<nnn>-<W|L|D>-<winny>-<wally>.gcg.
func writeWinnyGCG(t *testing.T, dir string, n int, winnyFirst bool, lexicon string, r winnyResult) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	first, second := "Winny", "Wally"
	if !winnyFirst {
		first, second = second, first
	}
	mark := "W"
	if r.winny < r.wally {
		mark = "L"
	} else if r.winny == r.wally {
		mark = "D"
	}
	lines := append([]string{
		"#character-encoding UTF-8",
		fmt.Sprintf("#player1 %s %s", first, first),
		fmt.Sprintf("#player2 %s %s", second, second),
		"#lexicon " + lexicon,
	}, r.gcg...)
	name := fmt.Sprintf("%s/%03d-%s-%d-%d.gcg", dir, n, mark, r.winny, r.wally)
	if err := os.WriteFile(name, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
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
	cfg.Algo = os.Getenv("WINNY_ALGO")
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

	// WINNY_PROGRESS: a file that gets one line after every game (the
	// running score), for watching a long series live.
	var progress *os.File
	if p := os.Getenv("WINNY_PROGRESS"); p != "" {
		if progress, err = os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err != nil {
			t.Fatal(err)
		}
		defer progress.Close()
		fmt.Fprintf(progress, "\n=== %s  %s  algo=%q w=%.2f T=%.0f beta=%.2f sims=%d cands=%d solver=%v, %d games, seed %d\n",
			time.Now().Format("15:04"), os.Getenv("WINNY_LABEL"), cfg.Algo, cfg.Weight, cfg.MaxBehind, cfg.BingoWeight, cfg.Sims, cfg.Candidates, !cfg.NoSolver, games, seed)
	}

	var mu sync.Mutex
	var wins, draws, losses, spreadSum, spreadSq, winnyPoints, wallyPoints float64
	total := winnyResult{rules: map[string]*ruleTally{}}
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
				if dir := os.Getenv("WINNY_GCG"); dir != "" {
					writeWinnyGCG(t, dir, g+1, g%2 == 0, lexName, r)
				}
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
				winnyPoints += float64(r.winny)
				wallyPoints += float64(r.wally)
				spreadSq += spread * spread
				total.defenseTurns += r.defenseTurns
				total.changed += r.changed
				total.solverTurns += r.solverTurns
				total.thinking += r.thinking
				total.winnyTurns += r.winnyTurns
				for k, v := range r.rules {
					if total.rules[k] == nil {
						total.rules[k] = &ruleTally{}
					}
					tt := total.rules[k]
					tt.n += v.n
					tt.moved += v.moved
					tt.behind += v.behind
					tt.saved += v.saved
				}
				done++
				if progress != nil {
					n := float64(done)
					mark := "W"
					if spread < 0 {
						mark = "L"
					} else if spread == 0 {
						mark = "D"
					}
					fmt.Fprintf(progress, "%s  game %3d/%d  %s %3d-%3d   running %.0f-%.0f-%.0f  %.1f%%  avg %+.1f\n",
						time.Now().Format("15:04"), done, games, mark, r.winny, r.wally, wins, losses, draws, 100*(wins+draws/2)/n, spreadSum/n)
				}
				if done%10 == 0 || done == games {
					n := float64(done)
					t.Logf("%4d games  Winny %.1f%%  avg spread %+.1f  (%.0fs)", done, 100*(wins+draws/2)/n, spreadSum/n, time.Since(start).Seconds())
				}
				mu.Unlock()
			}
		}()
	}
	// WINNY_FIRST: start at this deal (1-based), so a run can continue an
	// earlier one on the same seed (deals 51-200 after 1-50).
	first := envInt("WINNY_FIRST", 1) - 1
	for g := first; g < first+games; g++ {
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
	fmt.Printf("RESULT: avg score Winny %.1f, Wally %.1f\n", winnyPoints/n, wallyPoints/n)
	// sid1: which rule chose her moves, and what it cost.
	var breakdown []string
	keys := make([]string, 0, len(total.rules))
	for k := range total.rules {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return total.rules[keys[i]].n > total.rules[keys[j]].n })
	for _, k := range keys {
		r := total.rules[k]
		line := fmt.Sprintf("%-34s %5d turns  %4.0f%% not Wally's move  avg %.1f equity given up, %.1f opp avg saved (per turn)", k, r.n, 100*float64(r.moved)/float64(r.n), r.behind/float64(r.n), r.saved/float64(r.n))
		if r.moved > 0 {
			line += fmt.Sprintf("; when it moved: %.1f given up, %.1f saved", r.behind/float64(r.moved), r.saved/float64(r.moved))
		}
		breakdown = append(breakdown, line)
		fmt.Println("RULE: " + line)
	}
	if progress != nil {
		for _, l := range breakdown {
			fmt.Fprintln(progress, "  "+l)
		}
		fmt.Fprintf(progress, "DONE  Winny %.0f-%.0f-%.0f = %.1f%% (95%%: ±%.1f%%), avg spread %+.1f, avg score %.0f-%.0f\n",
			wins, losses, draws, 100*winRate, 196*se, mean, winnyPoints/n, wallyPoints/n)
	}
}
