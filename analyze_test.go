package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
	macondomove "github.com/domino14/macondo/move"
	"github.com/domino14/macondo/movegen"
	"github.com/domino14/word-golib/kwg"
	"github.com/domino14/word-golib/tilemapping"
)

const allTiles = "AAAAAAAAABBCCDDDDEEEEEEEEEEEEFFGGGHHIIIIIIIIIJKLLLLMMNNNNNNOOOOOOOOPPQRRRRRRSSSSTTTTTTUUUUVVWWXYYZ??"

type testPosition struct {
	bd        *board.GameBoard
	rack, bag string // the side to move; everything else unseen
}

func (p testPosition) rows() [][]string {
	rows := make([][]string, 15)
	for r := range rows {
		rows[r] = make([]string, 15)
		for c := range rows[r] {
			if l := p.bd.GetLetter(r, c); l != 0 {
				rows[r][c] = l.UserVisible(alph, false)
			}
		}
	}
	return rows
}

// testGame plays one static game and returns the position before every turn
// with a tile or more in the bag.
func testGame(gd *kwg.KWG, rng *rand.Rand) []testPosition {
	pool := []rune(allTiles)
	rng.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
	racks := [2]string{string(pool[:7]), string(pool[7:14])}
	bag := pool[14:]
	bd := board.MakeBoard(board.CrosswordGameBoard)
	cross_set.GenAllCrossSets(bd, gd, ld)
	bd.UpdateAllAnchors()
	var out []testPosition
	for p := 0; len(bag) > 0; p = 1 - p {
		out = append(out, testPosition{bd: bd.Copy(), rack: racks[p], bag: string(bag) + racks[1-p]})
		c := champStaticBest(movegen.NewGordonGenerator(gd, bd, ld), racks[p], len(bag), 0)
		if c.kind != champPlay {
			break
		}
		bd.PlayMove(c.m)
		cross_set.UpdateCrossSetsForMove(bd, c.m, gd, ld)
		n := min(7-len([]rune(c.leave)), len(bag))
		racks[p] = c.leave + string(bag[:n])
		bag = bag[n:]
	}
	return out
}

func bingosFor(gd *kwg.KWG, bd *board.GameBoard, rack string) []*macondomove.Move {
	var out []*macondomove.Move
	for _, m := range movegen.NewGordonGenerator(gd, bd, ld).GenAll(tilemapping.RackFromString(rack, alph), false) {
		if m.Action() == macondomove.MoveTypePlay && m.TilesPlayed() == 7 {
			out = append(out, m)
		}
	}
	return out
}

func fullWord(bd *board.GameBoard, m *macondomove.Move) (string, string) {
	var t analyzeTally
	t.addReply(bd, m, true)
	for k := range t.replies {
		return k.position, k.word
	}
	return "", ""
}

// The list against the move generator, both ways: every bingo a random rack
// has is on it, and every bingo on it can be played for exactly that score.
func TestWorstCaseAgainstMoveGenerator(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, _ := resolveLexicon("")
	rng := rand.New(rand.NewSource(1230))
	positions, listed, dealt, withBlank := 0, 0, 0, 0
	var slowest time.Duration
	games := 3 // 25 took 7 minutes and found nothing (2026-12-30)
	for game := 0; game < games; game++ {
		for _, pos := range testGame(gd, rng) {
			positions++
			start := time.Now()
			list := findBingos(gd, pos.bd, pos.bag)
			if d := time.Since(start); d > slowest {
				slowest = d
			}
			best := map[string]*worstBingo{}
			for i := range list.bingos {
				b := &list.bingos[i]
				key := positionLabel(b.row, b.col, b.down) + strings.ToUpper(b.word)
				if best[key] != nil {
					t.Fatalf("%s listed twice", key)
				}
				best[key] = b
			}
			tiles := []rune(pos.bag)
			for i := 0; i < 40; i++ {
				rng.Shuffle(len(tiles), func(a, b int) { tiles[a], tiles[b] = tiles[b], tiles[a] })
				rack := string(tiles[:7])
				for _, m := range bingosFor(gd, pos.bd, rack) {
					dealt++
					at, word := fullWord(pos.bd, m)
					b := best[at+strings.ToUpper(word)]
					if b == nil {
						t.Fatalf("%s %s (rack %s) is missing", at, word, rack)
					}
					if m.Score() > b.score {
						t.Fatalf("%s %s scores %d, listed at %d", at, word, m.Score(), b.score)
					}
				}
			}
			for i := 0; i < 60 && len(list.bingos) > 0; i++ {
				b := &list.bingos[rng.Intn(len(list.bingos))]
				rack := []byte(string(b.letters[:]))
				for x, l := range rack {
					if l >= 'a' {
						rack[x] = '?'
					}
				}
				listed++
				if bytes.ContainsRune(rack, '?') {
					withBlank++
				}
				top, exact := -1, false
				for _, m := range bingosFor(gd, pos.bd, string(rack)) {
					at, word := fullWord(pos.bd, m)
					if at != positionLabel(b.row, b.col, b.down) || !strings.EqualFold(word, b.word) {
						continue
					}
					top = max(top, m.Score())
					exact = exact || (word == b.word && m.Score() == b.score)
				}
				if !exact || top != b.score {
					t.Fatalf("%s %s listed at %d, the generator says %d", positionLabel(b.row, b.col, b.down), b.word, b.score, top)
				}
			}
		}
	}
	t.Logf("%d positions: %d dealt bingos all listed, %d listed bingos (%d with a blank) all playable for that score; slowest list %s", positions, dealt, listed, withBlank, slowest)
}

// The chances against every possible rack, dealt one by one.
func TestWorstCaseChances(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, _ := resolveLexicon("")
	rng := rand.New(rand.NewSource(7))
	checked, bingos := 0, 0
	for game := 0; game < 30; game++ {
		for _, pos := range testGame(gd, rng) {
			tiles := []byte(pos.bag)
			if len(tiles) > 13 {
				continue
			}
			list := findBingos(gd, pos.bd, pos.bag)
			total, any := 0, 0
			each := map[string]int{}
			found := map[string][]string{} // rack -> its bingos
			var deal func(from int, rack []byte)
			deal = func(from int, rack []byte) {
				if len(rack) == 7 {
					total++
					s := append([]byte{}, rack...)
					sort.Slice(s, func(a, b int) bool { return s[a] < s[b] })
					keys, ok := found[string(s)]
					if !ok {
						seen := map[string]bool{}
						for _, m := range bingosFor(gd, pos.bd, string(s)) {
							at, word := fullWord(pos.bd, m)
							if k := at + strings.ToUpper(word); !seen[k] {
								seen[k] = true
								keys = append(keys, k)
							}
						}
						found[string(s)] = keys
					}
					if len(keys) > 0 {
						any++
					}
					for _, k := range keys {
						each[k]++
					}
					return
				}
				for i := from; i < len(tiles); i++ {
					deal(i+1, append(rack, tiles[i]))
				}
			}
			deal(0, nil)
			if float64(total) != list.total {
				t.Fatalf("%d racks, expected %.0f", total, list.total)
			}
			if len(each) != len(list.bingos) {
				t.Fatalf("%d bingos listed, %d by dealing every rack", len(list.bingos), len(each))
			}
			ways, held := 0.0, map[int32]bool{}
			for i := range list.bingos {
				b := &list.bingos[i]
				if k := positionLabel(b.row, b.col, b.down) + strings.ToUpper(b.word); float64(each[k]) != b.racks.ways {
					t.Fatalf("%s: %.0f ways, dealing says %d", k, b.racks.ways, each[k])
				}
				for _, id := range b.racks.ids {
					if !held[id] {
						held[id] = true
						ways += list.ways[id]
					}
				}
			}
			if ways != float64(any) {
				t.Fatalf("at least one: %.0f, dealing says %d", ways, any)
			}
			checked++
			bingos += len(list.bingos)
		}
	}
	t.Logf("%d positions, %d bingos: every chance exact", checked, bingos)
}

type analyzeLine struct {
	Type        string        `json:"type"`
	Moves       []Move        `json:"moves"`
	RepliesOnly bool          `json:"repliesOnly"`
	Stats       []AnalyzeStat `json:"stats"`
	Progress    float64       `json:"progress"`
	ElapsedMs   int64         `json:"elapsedMs"`
	TimedOut    bool          `json:"timedOut"`
	Peg         bool          `json:"peg"`
	Draws       [][2]any      `json:"draws"`
	Results     []PegStat     `json:"results"`
}

func postAnalyze(t *testing.T, req AnalyzeRequest) (int, []analyzeLine, string) {
	t.Helper()
	body, _ := json.Marshal(req)
	rec := httptest.NewRecorder()
	analyzeHandler(rec, httptest.NewRequest(http.MethodPost, "/analyze", bytes.NewReader(body)))
	raw := rec.Body.String()
	if rec.Code != http.StatusOK {
		return rec.Code, nil, raw
	}
	var out []analyzeLine
	sc := bufio.NewScanner(strings.NewReader(raw))
	sc.Buffer(nil, 1<<26)
	for sc.Scan() {
		var l analyzeLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		out = append(out, l)
	}
	return rec.Code, out, raw
}

func TestAnalyze(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, _ := resolveLexicon("")
	rng := rand.New(rand.NewSource(99))
	game := testGame(gd, rng)
	for len(game) < 12 {
		game = testGame(gd, rng)
	}
	type sums struct {
		n, opp, bingos int
		win            float64
	}
	run := func(pos testPosition, edit func(*AnalyzeRequest)) ([]Move, []sums, []analyzeLine) {
		req := AnalyzeRequest{Rack: pos.rack, Board: pos.rows(), Unseen: pos.bag, MyScore: 100, OpponentScore: 100, WithReplies: true}
		if edit != nil {
			edit(&req)
		}
		code, lines, raw := postAnalyze(t, req)
		if code != http.StatusOK {
			t.Fatalf("%d %s", code, raw)
		}
		for len(lines) > 0 && lines[0].Type == "progress" {
			lines = lines[1:] // the PEG solver picking its moves
		}
		if lines[0].Type != "moves" || lines[len(lines)-1].Type != "done" {
			t.Fatalf("lines out of order")
		}
		got := make([]sums, len(lines[0].Moves))
		for _, l := range lines[1 : len(lines)-1] {
			for _, s := range l.Stats {
				g := &got[s.Move]
				g.n += s.N
				g.opp += s.Opp
				g.bingos += s.Bingos
				if s.Win != nil {
					g.win += *s.Win
				}
				// The replies add up to the same totals, and use the same squares.
				points, squares := 0, map[int]int{}
				mine := map[int]bool{}
				for _, mt := range lines[0].Moves[s.Move].Tiles {
					if mt.IsNew {
						mine[mt.Row*15+mt.Col] = true
					}
				}
				for _, rep := range s.Replies {
					times := int(rep[3].(float64))
					points += int(rep[2].(float64)) * times
					row, col, down := macondomove.FromBoardGameCoords(rep[0].(string))
					for i := range rep[1].(string) {
						r, c := row, col+i
						if down {
							r, c = row+i, col
						}
						if pos.bd.GetLetter(r, c) == 0 && !mine[r*15+c] {
							squares[r*15+c] += times
						}
					}
				}
				if len(s.Replies) > 0 {
					if points != s.Opp {
						t.Fatalf("replies score %d, total says %d", points, s.Opp)
					}
					for _, q := range s.Squares {
						if squares[q[0]] != q[1] {
							t.Fatalf("square %d: %d vs %d", q[0], squares[q[0]], q[1])
						}
					}
					if len(squares) != len(s.Squares) {
						t.Fatalf("%d squares vs %d", len(squares), len(s.Squares))
					}
				}
			}
		}
		return lines[0].Moves, got, lines
	}

	// A first look: every move simmed, close to champRank's own numbers.
	pos := game[5]
	moves, got, lines := run(pos, nil)
	if len(moves) != analyzeCandidates || lines[len(lines)-1].TimedOut {
		t.Fatalf("%d moves, timed out %v", len(moves), lines[len(lines)-1].TimedOut)
	}
	root := &champRoot{gd: gd, bd: pos.bd, rack: pos.rack, unseen: []rune(pos.bag), myScore: 100, oppScore: 100, plies: 2}
	ranked, _ := champRank(root, champCandidates(gd, pos.bd, pos.rack, len(pos.bag)-7), champConfig{candidates: 10, minIterations: 2500, maxIterations: 2500, budget: time.Minute})
	full := 0
	for _, st := range ranked {
		g := got[st.staticRank-1]
		if g.n < analyzeMinIter {
			t.Errorf("move %d: only %d playouts", st.staticRank, g.n)
		}
		if g.n == analyzeMaxIter {
			full++
		}
		if d := math.Abs(g.win/float64(g.n) - st.win()); d > 0.05 {
			t.Errorf("move %d: %.3f vs champRank %.3f", st.staticRank, g.win/float64(g.n), st.win())
		}
	}
	t.Logf("first look: %d lines, %d ms, %d of %d moves taken to %d", len(lines), lines[len(lines)-1].ElapsedMs, full, len(moves), analyzeMaxIter)

	// Close positions take some moves further.
	far := 0
	for _, p := range game[1:9] {
		_, more, ls := run(p, nil)
		k := 0
		for _, g := range more {
			if g.n == analyzeMaxIter {
				k++
			}
		}
		if k == 1 {
			t.Errorf("only the leader was taken further")
		}
		far += k
		t.Logf("bag %d: %d moves taken further, %d ms", len(p.bag)-7, k, ls[len(ls)-1].ElapsedMs)
	}
	if far == 0 {
		t.Errorf("no move was ever taken further")
	}

	// More playouts for two of them, and an exchange.
	asked := func(m Move) AnalyzeMove {
		var a AnalyzeMove
		for _, mt := range m.Tiles {
			if mt.IsNew {
				a.Tiles = append(a.Tiles, AnalyzeMoveTile{Row: mt.Row, Col: mt.Col, Letter: mt.Letter, IsBlank: mt.IsBlank})
			}
		}
		return a
	}
	more, got, _ := run(pos, func(r *AnalyzeRequest) {
		r.Moves = []AnalyzeMove{asked(moves[3]), asked(moves[0]), {Exchange: pos.rack[:2]}}
		r.Iterations = 330
	})
	if more[0].Word != moves[3].Word || more[1].Position != moves[0].Position || !more[2].IsExchange {
		t.Errorf("wrong moves: %+v", more)
	}
	for i, g := range got {
		if g.n != 330 {
			t.Errorf("asked for 330 playouts of move %d, got %d", i, g.n)
		}
	}
	if code, _, _ := postAnalyze(t, AnalyzeRequest{Rack: pos.rack, Board: pos.rows(), Unseen: pos.bag, Moves: []AnalyzeMove{{Tiles: []AnalyzeMoveTile{{Row: 0, Col: 0, Letter: "Q"}}}}}); code != http.StatusBadRequest {
		t.Errorf("an impossible move: %d", code)
	}

	// Just the replies; and 1 or 2 in the bag, where that's all there is.
	_, got, lines = run(pos, func(r *AnalyzeRequest) { r.RepliesOnly = true; r.WithReplies = false })
	if got[0].n != analyzeRepliesIter || lines[1].Stats[0].Win != nil || lines[1].Stats[0].Replies != nil {
		t.Errorf("replies only: %+v", lines[1].Stats[0])
	}
	t.Logf("replies only: %d ms", lines[len(lines)-1].ElapsedMs)
	late := 0
	for i := 0; late < 3 && i < 400; i++ {
		g := testGame(gd, rng)
		last := g[len(g)-1]
		bag := len(last.bag) - 7
		if bag > 14 {
			continue
		}
		_, got, lines = run(last, nil)
		if lines[0].RepliesOnly != (bag < 3) || lines[0].Peg != (bag < 3) || got[0].n == 0 {
			t.Errorf("bag %d: repliesOnly %v, %d playouts", bag, lines[0].RepliesOnly, got[0].n)
		}
		late++
		t.Logf("bag %d: %d ms, repliesOnly %v", bag, lines[len(lines)-1].ElapsedMs, lines[0].RepliesOnly)
	}
}

// Streamed lines come through the gzip layer as they're sent.
func TestGzipStreams(t *testing.T) {
	release := make(chan bool)
	srv := httptest.NewServer(gzipHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("one\n"))
		w.(http.Flusher).Flush()
		<-release
		w.Write([]byte("two\n"))
	})))
	defer srv.Close()
	res, err := http.Get(srv.URL) // Go's client asks for gzip and unpacks it
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	line := make(chan string)
	go func() { s, _ := bufio.NewReader(res.Body).ReadString('\n'); line <- s }()
	select {
	case s := <-line:
		if s != "one\n" {
			t.Errorf("got %q", s)
		}
	case <-time.After(5 * time.Second):
		t.Error("the first line didn't arrive until the end")
	}
	close(release)
}
