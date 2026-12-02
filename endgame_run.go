package main

// /endgame-run: Endgame puzzles' fast-forward to an empty bag, in one
// request.
//
// Before this, the browser (endgameFunctions.js's fastForwardToEndgame)
// asked /generate-moves for Wally's move once per turn - 20-30 round trips
// in a row, hidden behind "Thinking" - before it could even ask the solver.
// Here the server plays Wally vs Wally (the top-ranked move each turn,
// ranked exactly like /generate-moves) until the bag is empty, and returns
// the turns. The browser replays them in memory with its own
// applySimulatedTurn (no rendering per move, same as before) and checks
// each rack as it goes.
//
// Same deterministic bag as /puzzle-run (puzzle_run.go): draws come off
// the front, exchanged tiles go on the end. The pass rule mirrors the
// browser's applySimulatedTurn, which differs from Equity puzzles: only
// passes count towards six; an exchange resets the count.
//
// A game that ends before the bag empties (six passes, or someone going
// out on the last draw) has no endgame to solve; with newGames on, the
// server deals a fresh game and keeps going, like the browser used to.
//
// The solver stays its own request (/solve-endgame-exact etc.) because it
// streams progress.

import (
	"encoding/json"
	"math/rand"
	"net/http"
	"strings"
)

type EndgameRunRequest struct {
	Board             [][]string `json:"board"` // blanks lowercase
	Racks             [2]string  `json:"racks"`
	CurrentPlayer     int        `json:"currentPlayer"`
	Pool              []string   `json:"pool"` // the bag, in draw order
	Lexicon           string     `json:"lexicon,omitempty"`
	ConsecutivePasses int        `json:"consecutivePasses,omitempty"`
	NewGames          bool       `json:"newGames,omitempty"`
	MaxGames          int        `json:"maxGames,omitempty"`
}

type EndgameRunResponse struct {
	// Set when the turns belong to a game the server dealt because the
	// request's own game ended early. Only the last game's turns are sent.
	NewGame *PuzzleRunDeal  `json:"newGame,omitempty"`
	Turns   []PuzzleRunTurn `json:"turns"`
	Stop    string          `json:"stop"` // "endgame" | "gameOver" | "limit"
	Lexicon string          `json:"lexicon"`
}

const (
	endgameRunMaxTurns     = 200
	defaultEndgameRunGames = 3
)

func runEndgame(req EndgameRunRequest, rng *rand.Rand) (EndgameRunResponse, error) {
	if req.MaxGames <= 0 {
		req.MaxGames = defaultEndgameRunGames
	}
	if req.MaxGames > maxPuzzleRunGames {
		req.MaxGames = maxPuzzleRunGames
	}
	_, lexiconName, err := resolveLexicon(req.Lexicon)
	if err != nil {
		return EndgameRunResponse{}, err
	}
	if rng == nil {
		rng = rand.New(rand.NewSource(rand.Int63()))
	}

	board := make([][]string, 15)
	for r := range board {
		board[r] = append([]string(nil), req.Board[r]...)
	}
	racks := [2][]string{splitTiles(req.Racks[0]), splitTiles(req.Racks[1])}
	pool := append([]string(nil), req.Pool...)
	player := req.CurrentPlayer
	passes := req.ConsecutivePasses
	resp := EndgameRunResponse{Turns: []PuzzleRunTurn{}, Lexicon: lexiconName}
	games := 1

	for turn := 0; turn < endgameRunMaxTurns; turn++ {
		if len(pool) == 0 {
			resp.Stop = "endgame"
			return resp, nil
		}

		rack := racks[player-1]
		rackStr := strings.Join(rack, "")
		moves, _, _, err := rankMovesForRequest(GenerateMovesRequest{
			Board: board, Rack: rackStr, TopN: 5, PoolSize: len(pool), Lexicon: lexiconName,
		})
		if err != nil {
			return EndgameRunResponse{}, err
		}
		moves = playableMoves(moves)

		endedEarly := false
		if len(moves) == 0 {
			resp.Turns = append(resp.Turns, PuzzleRunTurn{Player: player, RackBefore: rackStr})
			passes++
			endedEarly = passes >= 6
		} else {
			best := moves[0]
			resp.Turns = append(resp.Turns, PuzzleRunTurn{Player: player, RackBefore: rackStr, Move: &best})
			racks[player-1], pool = applyPuzzleRunMove(board, rack, pool, best)
			passes = 0
			endedEarly = len(racks[player-1]) == 0 && len(pool) == 0
		}

		if endedEarly {
			if !req.NewGames || games >= req.MaxGames {
				resp.Stop = "gameOver"
				return resp, nil
			}
			deal := dealPuzzleGame(rng)
			games++
			for r := range board {
				board[r] = make([]string, 15)
			}
			racks = [2][]string{splitTiles(deal.Racks[0]), splitTiles(deal.Racks[1])}
			pool = append([]string(nil), deal.Pool...)
			player, passes = deal.CurrentPlayer, 0
			resp.NewGame = &deal
			resp.Turns = []PuzzleRunTurn{}
			continue
		}
		player = 3 - player
	}
	resp.Stop = "limit"
	return resp, nil
}

func endgameRunHandler(w http.ResponseWriter, r *http.Request) {
	setCORSHeaders(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req EndgameRunRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	if len(req.Board) != 15 {
		http.Error(w, "Board must have 15 rows", http.StatusBadRequest)
		return
	}
	for i := range req.Board {
		if len(req.Board[i]) != 15 {
			http.Error(w, "Each board row must have 15 columns", http.StatusBadRequest)
			return
		}
	}
	if req.CurrentPlayer != 1 && req.CurrentPlayer != 2 {
		http.Error(w, "currentPlayer must be 1 or 2", http.StatusBadRequest)
		return
	}
	resp, err := runEndgame(req, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}
