package main

import (
	"math/rand"
	"strings"
	"testing"
)

// Plays to an empty bag; replaying the turns from the deal must keep every
// reported rack in step, and finish with the bag empty and both racks held.
func TestRunEndgameReplaysInStep(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	logMoveCounts = false
	for seed := int64(1); seed <= 3; seed++ {
		rng := rand.New(rand.NewSource(seed))
		deal := dealPuzzleGame(rng)
		empty := make([][]string, 15)
		for r := range empty {
			empty[r] = make([]string, 15)
		}
		resp, err := runEndgame(EndgameRunRequest{
			Board: empty, Racks: deal.Racks, CurrentPlayer: deal.CurrentPlayer, Pool: deal.Pool, NewGames: true,
		}, rng)
		if err != nil {
			t.Fatal(err)
		}
		if resp.Stop != "endgame" {
			t.Fatalf("seed %d: stop=%s, want endgame", seed, resp.Stop)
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
		if len(pool) != 0 || len(racks[0]) == 0 || len(racks[1]) == 0 {
			t.Fatalf("seed %d: pool %d, racks %v", seed, len(pool), racks)
		}
		t.Logf("seed %d: %d turns to an empty bag, newGame=%v", seed, len(resp.Turns), resp.NewGame != nil)
	}
}

// A game that ends early (here the sixth pass in a row: a rack with no
// plays on an empty board) gets a fresh deal when newGames is on, which is
// then played to an empty bag; with it off the run stops as gameOver.
func TestRunEndgameDealsNewGame(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	logMoveCounts = false
	empty := make([][]string, 15)
	for r := range empty {
		empty[r] = make([]string, 15)
	}
	req := EndgameRunRequest{Board: empty, Racks: [2]string{"QQQQQQQ", "AEINRST"}, CurrentPlayer: 1, Pool: splitTiles("ABC"), ConsecutivePasses: 5}

	off, err := runEndgame(req, rand.New(rand.NewSource(3)))
	if err != nil || off.Stop != "gameOver" || off.NewGame != nil {
		t.Fatalf("newGames off: stop=%q newGame=%v err=%v", off.Stop, off.NewGame, err)
	}
	req.NewGames = true
	on, err := runEndgame(req, rand.New(rand.NewSource(3)))
	if err != nil || on.Stop != "endgame" || on.NewGame == nil || len(on.Turns) == 0 {
		t.Fatalf("newGames on: stop=%q newGame=%v turns=%d err=%v", on.Stop, on.NewGame != nil, len(on.Turns), err)
	}
}
