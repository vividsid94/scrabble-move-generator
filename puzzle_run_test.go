package main

import (
	"math/rand"
	"sort"
	"strings"
	"testing"
)

func sortedTiles(s string) string {
	t := splitTiles(s)
	sort.Strings(t)
	return strings.Join(t, "")
}

// Draws come off the front of the bag; exchanged tiles go on the end after
// drawing - the browser's drawTiles / commitBotMove order.
func TestApplyPuzzleRunMoveDrawOrder(t *testing.T) {
	board := make([][]string, 15)
	for r := range board {
		board[r] = make([]string, 15)
	}
	rack := splitTiles("CATSXYZ")
	pool := splitTiles("ABCDEFGH")
	play := Move{Score: 10, Tiles: []MoveTile{
		{Row: 7, Col: 7, Letter: "C", IsNew: true},
		{Row: 7, Col: 8, Letter: "A", IsNew: true},
		{Row: 7, Col: 9, Letter: "T", IsNew: true, IsBlank: true},
	}}
	rack = append(rack[:6:6], "?") // CATSXY?
	newRack, newPool := applyPuzzleRunMove(board, rack, pool, play)
	if got := strings.Join(newRack, ""); got != "TSXYABC" {
		t.Fatalf("rack after play = %q, want TSXYABC", got)
	}
	if got := strings.Join(newPool, ""); got != "DEFGH" {
		t.Fatalf("pool after play = %q", got)
	}
	if board[7][9] != "t" || board[7][7] != "C" {
		t.Fatalf("blank should be lowercase on the board: %q %q", board[7][7], board[7][9])
	}

	ex := Move{IsExchange: true, Tiles: exchangeTilesToMoveTiles("XY")}
	newRack, newPool = applyPuzzleRunMove(board, newRack, newPool, ex)
	if got := strings.Join(newRack, ""); got != "TSABCDE" {
		t.Fatalf("rack after exchange = %q", got)
	}
	if got := strings.Join(newPool, ""); got != "FGHXY" {
		t.Fatalf("pool after exchange = %q, want FGHXY", got)
	}
}

// A real run: replay every returned turn the way the browser does and check
// each rack the server reports is the rack the replay holds.
func TestRunPuzzleReplaysInStep(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	logMoveCounts = false
	for _, mode := range []string{"significant-best", "only-bingo"} {
		for seed := int64(1); seed <= 3; seed++ {
			rng := rand.New(rand.NewSource(seed))
			deal := dealPuzzleGame(rng)
			empty := make([][]string, 15)
			for r := range empty {
				empty[r] = make([]string, 15)
			}
			resp, err := runPuzzle(PuzzleRunRequest{
				Board: empty, Racks: deal.Racks, CurrentPlayer: deal.CurrentPlayer, Pool: deal.Pool,
				PauseMode: mode, NewGames: true,
			}, rng)
			if err != nil {
				t.Fatal(err)
			}

			start := deal
			if resp.NewGame != nil {
				start = *resp.NewGame
			}
			board := make([][]string, 15)
			for r := range board {
				board[r] = make([]string, 15)
			}
			racks := [2][]string{splitTiles(start.Racks[0]), splitTiles(start.Racks[1])}
			pool := append([]string(nil), start.Pool...)
			player := start.CurrentPlayer
			for i, turn := range resp.Turns {
				if turn.Player != player {
					t.Fatalf("seed %d turn %d: player %d, want %d", seed, i, turn.Player, player)
				}
				if got, want := sortedTiles(strings.Join(racks[player-1], "")), sortedTiles(turn.RackBefore); got != want {
					t.Fatalf("seed %d turn %d: replay rack %s, server %s", seed, i, got, want)
				}
				if turn.Move != nil {
					racks[player-1], pool = applyPuzzleRunMove(board, racks[player-1], pool, *turn.Move)
				}
				player = 3 - player
			}
			t.Logf("%s seed %d: stop=%s newGame=%v turns=%d", mode, seed, resp.Stop, resp.NewGame != nil, len(resp.Turns))
			if resp.Stop == "pause" {
				if resp.Pause.Player != player || sortedTiles(resp.Pause.Rack) != sortedTiles(strings.Join(racks[player-1], "")) {
					t.Fatalf("seed %d: pause rack %s for player %d out of step", seed, resp.Pause.Rack, resp.Pause.Player)
				}
				if len(resp.Pause.Moves) == 0 || resp.Pause.PauseReason == "" {
					t.Fatalf("seed %d: empty pause", seed)
				}
			}
		}
	}
}

// A game that's already over (bag under 7) gets a fresh deal from the
// server when newGames is on, and stops as gameOver when it's off.
func TestRunPuzzleDealsNewGame(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	logMoveCounts = false
	empty := make([][]string, 15)
	for r := range empty {
		empty[r] = make([]string, 15)
	}
	req := PuzzleRunRequest{Board: empty, Racks: [2]string{"AEINRST", "DEGLOPU"}, CurrentPlayer: 1, Pool: splitTiles("ABC"), PauseMode: "bingo"}

	off, err := runPuzzle(req, rand.New(rand.NewSource(7)))
	if err != nil || off.Stop != "gameOver" || off.NewGame != nil || len(off.Turns) != 0 {
		t.Fatalf("newGames off: stop=%q newGame=%v turns=%d err=%v", off.Stop, off.NewGame, len(off.Turns), err)
	}

	req.NewGames = true
	on, err := runPuzzle(req, rand.New(rand.NewSource(7)))
	if err != nil {
		t.Fatal(err)
	}
	if on.NewGame == nil || len(on.NewGame.Pool) != 86 || len(on.NewGame.Racks[0]) != 7 {
		t.Fatalf("expected a fresh 100-tile deal, got %+v", on.NewGame)
	}
	t.Logf("new game: stop=%s turns=%d", on.Stop, len(on.Turns))
}
