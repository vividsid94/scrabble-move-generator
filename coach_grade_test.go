package main

import (
	"bytes"
	"encoding/json"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func postCoach(t *testing.T, req CoachGradeRequest) (int, CoachGradeResponse) {
	t.Helper()
	body, _ := json.Marshal(req)
	rec := httptest.NewRecorder()
	coachGradeHandler(rec, httptest.NewRequest(http.MethodPost, "/coach-grade", bytes.NewReader(body)))
	var out CoachGradeResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
	}
	return rec.Code, out
}

func TestCoachGrade(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	logMoveCounts = false
	empty := make([][]string, 15)
	for r := range empty {
		empty[r] = make([]string, 15)
	}
	const all = "AAAAAAAAABBCCDDDDEEEEEEEEEEEEFFGGGHHIIIIIIIIIJKLLLLMMNNNNNNOOOOOOOOPPQRRRRRRSSSSTTTTTTUUUUVVWWXYYZ??"
	open := CoachGradeRequest{Rack: "RETAINS", Board: empty, Unseen: removeRackFromPool(all, "RETAINS"), Iterations: 300}

	// Passing up a bingo is a big mistake, whichever way you do it.
	word := func(col int, s string) CoachPlayed {
		var p CoachPlayed
		for i, c := range s {
			p.Tiles = append(p.Tiles, MoveTile{Row: 7, Col: col + i, Letter: string(c)})
		}
		return p
	}
	for name, played := range map[string]CoachPlayed{"pass": {}, "exchange": {Exchange: "RIN"}, "tin": word(7, "TIN")} {
		req := open
		req.Played = played
		code, got := postCoach(t, req)
		if code != http.StatusOK || got.Lost < 0.05 || len(got.Best.Move.Tiles) != 7 {
			t.Errorf("%s: code %d lost %.3f best %s", name, code, got.Lost, got.Best.Move.Word)
		}
	}
	// Why it's worse: the parts add up to the points lost, two plies on.
	req := open
	req.Played = word(7, "TIN")
	_, got := postCoach(t, req)
	if got.Why == nil || got.Early {
		t.Fatalf("no reason given: %+v", got)
	}
	after, mine := got.Why.Best, got.Why.Played
	sum := float64(got.Best.Move.Score-got.Played.Move.Score) + mine.Reply - after.Reply + after.Next - mine.Next + after.Leaves - mine.Leaves
	if math.Abs(sum-got.SpreadLost) > 0.01 {
		t.Errorf("parts add up to %.2f, lost %.2f", sum, got.SpreadLost)
	}
	lanes := 0.0
	for _, v := range got.Why.LaneGain {
		lanes += v
	}
	if math.Abs(lanes-(mine.Reply-after.Reply)) > 0.01 {
		t.Errorf("lanes add up to %.2f, reply %.2f", lanes, mine.Reply-after.Reply)
	}
	// A mistake still gets the full run; the best move stops early.
	req.StopBelow = 0.05
	if _, got = postCoach(t, req); got.Early || got.Why == nil {
		t.Errorf("a mistake was let off early: %+v", got)
	}
	req.Played, req.Iterations = CoachPlayed{Tiles: newTilesOnly(got.Best.Move.Tiles)}, 1000
	if _, got = postCoach(t, req); !got.Early || got.Iterations >= 1000 || got.Lost > 0.05 {
		t.Errorf("the best move took the full run: %+v", got)
	}

	req = open
	req.Played = word(7, "ZZZ")
	code, _ := postCoach(t, req)
	if code != http.StatusBadRequest {
		t.Errorf("impossible move: code %d", code)
	}

	// More at once than there are slots: the rest wait their turn.
	var wg sync.WaitGroup
	for i := 0; i < coachMaxAtOnce+2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			q := open
			q.Played, q.Iterations = word(7, "TIN"), 50
			if code, _ := postCoach(t, q); code != http.StatusOK {
				t.Errorf("queued grade: code %d", code)
			}
		}()
	}
	wg.Wait()

	// An empty bag is solved, and the best move comes back as a real move.
	rng := rand.New(rand.NewSource(1))
	deal := dealPuzzleGame(rng)
	run, err := runEndgame(EndgameRunRequest{Board: empty, Racks: deal.Racks, CurrentPlayer: deal.CurrentPlayer, Pool: deal.Pool, NewGames: true}, rng)
	if err != nil || run.Stop != "endgame" {
		t.Fatalf("no endgame: %v %s", err, run.Stop)
	}
	if run.NewGame != nil {
		deal = *run.NewGame
	}
	board := make([][]string, 15)
	for r := range board {
		board[r] = make([]string, 15)
	}
	racks := [2][]string{splitTiles(deal.Racks[0]), splitTiles(deal.Racks[1])}
	pool, p := append([]string(nil), deal.Pool...), deal.CurrentPlayer
	for _, turn := range run.Turns {
		if turn.Move != nil {
			racks[p-1], pool = applyPuzzleRunMove(board, racks[p-1], pool, *turn.Move)
		}
		p = 3 - p
	}
	code, got = postCoach(t, CoachGradeRequest{StopBelow: 0.05, Board: board, Rack: strings.Join(racks[p-1], ""), Unseen: strings.Join(racks[2-p], "")})
	if code != http.StatusOK || !got.Endgame || got.PointsLost <= 0 || got.Best.StaticRank == 0 {
		t.Errorf("endgame: code %d %+v", code, got)
	}
}
