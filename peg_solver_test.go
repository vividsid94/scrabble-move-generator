package main

import (
	"context"
	"math/rand"
	"os"
	"testing"
	"time"

	"github.com/domino14/word-golib/kwg"
)

// plainEnd is the endgame with no shortcuts at all: every play and the pass,
// all the way to the end.
func plainEnd(w *pegWorker, ply, p, lead, zeros int, nodes *int) int {
	if *nodes++; *nodes > 60000 || ply >= pegMaxPly {
		*nodes = 1 << 30
		return 0
	}
	f := w.frames[ply]
	f.listPlays(p)
	best := -2
	for i := 0; i <= len(f.plays); i++ {
		v := 0
		if i < len(f.plays) && f.plays[i].out {
			v = signOf(lead + f.plays[i].score + 2*f.racks[1-p].ScoreOn(ld))
		} else if i == len(f.plays) && zeros > 0 {
			v = signOf(lead - f.racks[p].ScoreOn(ld) + f.racks[1-p].ScoreOn(ld))
		} else {
			next := w.frames[ply+1]
			next.copyFrom(f)
			if i < len(f.plays) {
				next.play(w.gd, f.plays[i].m, p)
				v = -plainEnd(w, ply+1, 1-p, -(lead + f.plays[i].score), 0, nodes)
			} else {
				v = -plainEnd(w, ply+1, 1-p, -lead, zeros+1, nodes)
			}
		}
		if *nodes >= 1<<30 {
			return 0
		}
		best = max(best, v)
	}
	return best
}

func latePosition(gd *kwg.KWG, rng *rand.Rand, bag int) testPosition {
	for {
		g := testGame(gd, rng)
		for _, p := range g {
			if len(p.bag)-7 == bag {
				return p
			}
		}
	}
}

func pegTestWorker(gd *kwg.KWG, p testPosition) *pegWorker {
	w := newPegWorker(gd, p.bd)
	w.ctx = context.Background()
	return w
}

// Small endgames against the plain search: every "solved" is right.
func TestPegSearch(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, _ := resolveLexicon("")
	rng := rand.New(rand.NewSource(5))
	checked, counts := 0, map[int]int{}
	for tries := 0; checked < 150 && tries < 1000; tries++ {
		pos := latePosition(gd, rng, 1+rng.Intn(2))
		all := []rune(pos.bag + pos.rack)
		rng.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
		a, b := 1+rng.Intn(3), 1+rng.Intn(3)
		mine, theirs := string(all[:a]), string(all[a:a+b])
		lead := rng.Intn(71) - 55
		w := pegTestWorker(gd, pos)
		w.setUp(pos.bd, mine, theirs)
		nodes := 0
		want := plainEnd(w, 0, 0, lead, 0, &nodes)
		if nodes >= 1<<30 {
			continue
		}
		w.setUp(pos.bd, mine, theirs)
		got, solved := w.solveEnd(0, lead, pegMaxPly, time.Now().Add(20*time.Second))
		if !solved || got != want {
			t.Errorf("%s v %s, lead %d: %d (solved %v), plain search says %d", mine, theirs, lead, got, solved, want)
		}
		checked++
		counts[want]++
	}
	t.Logf("%d endgames right: %v", checked, counts)
	if checked < 100 {
		t.Errorf("only %d were small enough to check", checked)
	}
}

func TestPegDraws(t *testing.T) {
	ways := func(ds []pegDraw) (n int) {
		for _, d := range ds {
			n += d.ways
		}
		return
	}
	one, two := pegDraws([]rune("AABCDEF?"), 1), pegDraws([]rune("AABCDEF?G"), 2)
	if ways(one) != 8 || len(one) != 7 || ways(two) != 36 || len(two) != 29 {
		t.Errorf("%d/%d, %d/%d", ways(one), len(one), ways(two), len(two))
	}
}

// Whole draws, racks and scores and all, against the other endgame solver
// (endgame_solver.go). That one stops looking after three turns, so a few
// differences are its mistakes.
func TestPegAgainstEndgameSolver(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, _ := resolveLexicon("")
	rng := rand.New(rand.NewSource(21))
	same, all := 0, 0
	for i := 0; i < 12; i++ {
		pos := latePosition(gd, rng, 1)
		lead := rng.Intn(61) - 30
		root := &champRoot{gd: gd, bd: pos.bd, rack: pos.rack, unseen: []rune(pos.bag), myScore: 300 + lead, oppScore: 300}
		s := newPegSolver(context.Background(), root, champCandidates(gd, pos.bd, pos.rack, 1)[:3], champWorkerCount())
		s.pass(pegMaxPly, time.Now().Add(6*time.Second), false, nil)
		for _, m := range s.moves {
			for d, r := range m.draws {
				if !r.solved {
					continue
				}
				tile := s.draws[d].tiles
				_, them, us := endgameSearch(context.Background(), gd, m.bd.Copy(), removeRackFromPool(pos.bag, tile), m.choice.leave+tile,
					300, 300+lead+m.choice.score, 1, 0, endgameDepthBudget, -endgameAlphaBetaInfinity, endgameAlphaBetaInfinity, nil)
				all++
				if toWin(signOf(us-them)) == r.win {
					same++
				}
			}
		}
	}
	t.Logf("%d of %d solved draws agree", same, all)
	if all < 50 || float64(same) < 0.9*float64(all) {
		t.Errorf("too few agree")
	}
}

// Through /analyze: the list, every draw's result, and one of the moves asked
// for by itself.
func TestAnalyzePeg(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, _ := resolveLexicon("")
	rng := rand.New(rand.NewSource(3))
	for bag := 1; bag <= 2; bag++ {
		pos := latePosition(gd, rng, bag)
		req := AnalyzeRequest{Rack: pos.rack, Board: pos.rows(), Unseen: pos.bag, MyScore: 350, OpponentScore: 350, WithReplies: true}
		for round := 0; round < 2; round++ {
			code, lines, raw := postAnalyze(t, req)
			if code != 200 {
				t.Fatalf("%d %s", code, raw)
			}
			var list, last analyzeLine
			replies, elapsed := 0, int64(0)
			for _, l := range lines {
				switch l.Type {
				case "moves":
					list = l
				case "peg":
					last = l
				case "round":
					for _, s := range l.Stats {
						replies += s.N
					}
				case "done":
					elapsed = l.ElapsedMs
				}
			}
			ways := 0.0
			for _, d := range list.Draws {
				ways += d[1].(float64)
			}
			if !list.Peg || ways != float64(1+(bag-1)*2)*float64(8+(bag-1)*4) || len(last.Results) != len(list.Moves) || replies < 100 {
				t.Fatalf("bag %d: peg %v, %.0f draws, %d results for %d moves, %d replies", bag, list.Peg, ways, len(last.Results), len(list.Moves), replies)
			}
			for _, r := range last.Results {
				if r.Win < 0 || r.Win > 1 || len(r.Draws) != len(list.Draws) {
					t.Errorf("%+v", r)
				}
			}
			t.Logf("bag %d: %d moves, %d ms", bag, len(list.Moves), elapsed)
			var a AnalyzeMove
			for _, mt := range list.Moves[0].Tiles {
				if mt.IsNew {
					a.Tiles = append(a.Tiles, AnalyzeMoveTile{Row: mt.Row, Col: mt.Col, Letter: mt.Letter, IsBlank: mt.IsBlank})
				}
			}
			req.Moves = []AnalyzeMove{a}
		}
	}
}

// How fast, how much gets solved, and does it beat playing by score + leave?
// PEG_BENCH=1 go test -run TestPegBench -v
func TestPegBench(t *testing.T) {
	if os.Getenv("PEG_BENCH") == "" {
		t.Skip()
	}
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, _ := resolveLexicon("")
	rng := rand.New(rand.NewSource(11))
	for _, bag := range []int{1, 2} {
		for i := 0; i < 8; i++ {
			pos := latePosition(gd, rng, bag)
			my := 350 + rng.Intn(61) - 30
			root := &champRoot{gd: gd, bd: pos.bd, rack: pos.rack, unseen: []rune(pos.bag), myScore: my, oppScore: 350}
			cands := champCandidates(gd, pos.bd, pos.rack, bag)
			cands = cands[:min(len(cands), pegQuickMoves)]
			start := time.Now()
			s := newPegSolver(context.Background(), root, cands, champWorkerCount())
			s.shortlist(10, 5*time.Second, func(float64) {})
			short := time.Since(start)
			before := s.stats()
			all := s.pass(pegMaxPly, time.Now().Add(9*time.Second), false, nil)
			solved, moved, jobs := 0, 0, 0
			for k, st := range s.stats() {
				for d := range st.Draws {
					jobs++
					if s.moves[k].draws[d].solved {
						solved++
					}
					if st.Draws[d] != before[k].Draws[d] {
						moved++
					}
				}
			}
			s.rank()
			top := s.stats()[0]
			t.Logf("bag %d, %d moves, lead %d: shortlist %s, all %s (finished %v); draws solved %d/%d, changed by the deep search %d; best %.1f%% (by score + leave: #%d)",
				bag, len(cands), my-350, short.Round(time.Millisecond), time.Since(start).Round(time.Millisecond), all, solved, jobs, moved, 100*top.Win, top.Move+1)
		}
	}
}
