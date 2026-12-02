package main

// /puzzle-run: Equity puzzles' Wally-vs-Wally hunt, done in one request.
//
// Before this, the browser asked /generate-moves once per move (board,
// rack, pauseMode), played the top move itself, drew tiles, and asked
// again - one round trip per move, which lags on slow connections. Here
// the whole hunt runs on the server: rank the mover's plays exactly like
// /generate-moves (rankMovesForRequest), check the same pause rule
// (decideGeneratePauseReason), and if it doesn't pause, play the top move,
// draw, and hand over to the other side. If a game runs out with no puzzle
// in it, the server deals a fresh one itself (newGames) and keeps looking,
// so one request normally ends on a puzzle. It stops at the first pause,
// or after maxGames games / maxTurns turns.
//
// The browser then plays the returned turns out on the board quickly
// (puzzleFunctions.js) - no network waits between moves. That works
// because the bag is deterministic: the browser keeps the bag pre-shuffled
// and always draws from the FRONT (rackFunctions.js's drawTiles), putting
// exchanged tiles on the END - this file does exactly the same, so both
// sides draw identical tiles. Every turn carries the mover's rack before
// it so the browser can check it stayed in step, and fall back to the old
// per-move loop if not.
//
// A separate endpoint, not a flag on /generate-moves, so Play / Endgame /
// Analysis keep an endpoint that never changes under them.

import (
	"encoding/json"
	"math/rand"
	"net/http"
	"sort"
	"strings"
)

type PuzzleRunRequest struct {
	Board         [][]string `json:"board"`         // blanks lowercase, same as /generate-moves
	Racks         [2]string  `json:"racks"`         // player 1, player 2
	CurrentPlayer int        `json:"currentPlayer"` // 1 or 2: who moves first
	Pool          []string   `json:"pool"`          // the bag, in draw order
	PauseMode     string     `json:"pauseMode"`
	Lexicon       string     `json:"lexicon,omitempty"`
	TopN          int        `json:"topN,omitempty"`
	// Scoreless turns in a row before this run (passes and 0-point
	// exchanges); six ends the game, same as the browser's rule.
	ScorelessTurns int `json:"scorelessTurns,omitempty"`
	MaxTurns       int `json:"maxTurns,omitempty"`
	// NewGames lets the server deal a fresh game when this one runs out
	// before a puzzle turns up (the browser used to do that itself). The
	// Daily Puzzle leaves it off: its one game is the day's game.
	NewGames bool `json:"newGames,omitempty"`
	MaxGames int  `json:"maxGames,omitempty"`
}

// PuzzleRunDeal is a game the server dealt itself. The browser starts that
// game from exactly this before playing out the turns.
type PuzzleRunDeal struct {
	Racks         [2]string `json:"racks"`
	Pool          []string  `json:"pool"`
	CurrentPlayer int       `json:"currentPlayer"`
}

// PuzzleRunTurn is one move the server played. Move is nil for a pass
// (nothing to play).
type PuzzleRunTurn struct {
	Player     int    `json:"player"`
	RackBefore string `json:"rackBefore"`
	Move       *Move  `json:"move"`
}

type PuzzleRunPause struct {
	Player      int    `json:"player"`
	Rack        string `json:"rack"`
	Moves       []Move `json:"moves"`
	PauseReason string `json:"pauseReason"`
	Difficulty  string `json:"difficulty,omitempty"`
}

type PuzzleRunResponse struct {
	// Set when the turns below belong to a game the server dealt (the
	// request's own game ran out). Turns from games that ran out are
	// dropped - only the last game is shown.
	NewGame *PuzzleRunDeal  `json:"newGame,omitempty"`
	Turns   []PuzzleRunTurn `json:"turns"`
	Pause   *PuzzleRunPause `json:"pause,omitempty"`
	Stop    string          `json:"stop"` // "pause" | "gameOver" | "limit"
	Lexicon string          `json:"lexicon"`
}

const (
	defaultPuzzleRunTurns = 150
	maxPuzzleRunTurns     = 200
	defaultPuzzleRunGames = 3
	maxPuzzleRunGames     = 5
)

// The full 100-tile bag - must match the browser's origPool
// (src/data/staticData.js).
const puzzleRunBag = "AAAAAAAAABBCCDDDDEEEEEEEEEEEEFFGGGHHIIIIIIIIIJKLLLLMMNNNNNNOOOOOOOOPPQRRRRRRSSSSTTTTTTUUUUVVWWXYYZ??"

// dealPuzzleGame shuffles a full bag and deals 7 to each side, like the
// browser's initializeGame.
func dealPuzzleGame(rng *rand.Rand) PuzzleRunDeal {
	bag := splitTiles(puzzleRunBag)
	rng.Shuffle(len(bag), func(i, j int) { bag[i], bag[j] = bag[j], bag[i] })
	r1, r2 := append([]string(nil), bag[:7]...), append([]string(nil), bag[7:14]...)
	sort.Strings(r1)
	sort.Strings(r2)
	return PuzzleRunDeal{
		Racks:         [2]string{strings.Join(r1, ""), strings.Join(r2, "")},
		Pool:          append([]string(nil), bag[14:]...),
		CurrentPlayer: 1 + rng.Intn(2),
	}
}

// runPuzzle is the loop itself, apart from HTTP so tests can call it. rng
// deals any new games; nil means a fresh random one.
func runPuzzle(req PuzzleRunRequest, rng *rand.Rand) (PuzzleRunResponse, error) {
	if req.TopN <= 0 {
		req.TopN = 10
	}
	if req.MaxTurns <= 0 {
		req.MaxTurns = defaultPuzzleRunTurns
	}
	if req.MaxTurns > maxPuzzleRunTurns {
		req.MaxTurns = maxPuzzleRunTurns
	}
	if req.MaxGames <= 0 {
		req.MaxGames = defaultPuzzleRunGames
	}
	if req.MaxGames > maxPuzzleRunGames {
		req.MaxGames = maxPuzzleRunGames
	}
	_, lexiconName, err := resolveLexicon(req.Lexicon)
	if err != nil {
		return PuzzleRunResponse{}, err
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
	scoreless := req.ScorelessTurns
	resp := PuzzleRunResponse{Turns: []PuzzleRunTurn{}, Lexicon: lexiconName}
	games := 1

	for turn := 0; turn < req.MaxTurns; turn++ {
		// The browser's own game-over rules: under 7 in the bag ends an
		// Equity puzzle game (no exchanges possible), and so do six
		// scoreless turns.
		if len(pool) < 7 || scoreless >= 6 {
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
			player, scoreless = deal.CurrentPlayer, 0
			resp.NewGame = &deal
			resp.Turns = []PuzzleRunTurn{}
		}

		rack := racks[player-1]
		rackStr := strings.Join(rack, "")
		moves, _, _, err := rankMovesForRequest(GenerateMovesRequest{
			Board: board, Rack: rackStr, TopN: req.TopN, PoolSize: len(pool), Lexicon: lexiconName,
		})
		if err != nil {
			return PuzzleRunResponse{}, err
		}
		moves = playableMoves(moves)

		if len(moves) == 0 {
			resp.Turns = append(resp.Turns, PuzzleRunTurn{Player: player, RackBefore: rackStr})
			scoreless++
			player = 3 - player
			continue
		}

		if reason := decideGeneratePauseReason(moves, req.PauseMode); reason != "" {
			resp.Pause = &PuzzleRunPause{
				Player: player, Rack: rackStr, Moves: moves, PauseReason: reason,
				Difficulty: decidePuzzleDifficulty(moves, lexiconName),
			}
			resp.Stop = "pause"
			return resp, nil
		}

		best := moves[0]
		resp.Turns = append(resp.Turns, PuzzleRunTurn{Player: player, RackBefore: rackStr, Move: &best})
		racks[player-1], pool = applyPuzzleRunMove(board, rack, pool, best)
		if best.IsExchange || best.Score == 0 {
			scoreless++
		} else {
			scoreless = 0
		}
		player = 3 - player
	}
	resp.Stop = "limit"
	return resp, nil
}

// Same filter the browser applies to /generate-moves results: a word play
// is real when it has tiles, even if its word string came back empty.
func playableMoves(moves []Move) []Move {
	kept := make([]Move, 0, len(moves))
	for _, m := range moves {
		if m.IsExchange || len(m.Tiles) > 0 {
			kept = append(kept, m)
		}
	}
	return kept
}

// applyPuzzleRunMove mirrors botFunctions.js's commitBotMove: place the new
// tiles (blanks lowercase on the board), take them off the rack, draw from
// the front of the bag; an exchange draws first, then puts the exchanged
// tiles on the end of the bag in the order given.
func applyPuzzleRunMove(board [][]string, rack, pool []string, m Move) ([]string, []string) {
	var used []string
	if m.IsExchange {
		for _, t := range m.Tiles {
			used = append(used, t.Letter)
		}
	} else {
		for _, t := range m.Tiles {
			if !t.IsNew {
				continue
			}
			letter := strings.ToUpper(t.Letter)
			if t.IsBlank {
				board[t.Row][t.Col] = strings.ToLower(letter)
				used = append(used, "?")
			} else {
				board[t.Row][t.Col] = letter
				used = append(used, letter)
			}
		}
	}
	newRack := removeTiles(rack, used)
	for len(newRack) < 7 && len(pool) > 0 {
		newRack = append(newRack, pool[0])
		pool = pool[1:]
	}
	if m.IsExchange {
		pool = append(append([]string(nil), pool...), used...)
	}
	return newRack, pool
}

func splitTiles(s string) []string {
	out := make([]string, 0, len(s))
	for _, r := range s {
		out = append(out, string(r))
	}
	return out
}

// removeTiles takes one of each used tile off the rack (like the browser's
// removeTilesByCount); the order of what's left doesn't matter.
func removeTiles(rack, used []string) []string {
	counts := map[string]int{}
	for _, u := range used {
		counts[u]++
	}
	out := make([]string, 0, len(rack))
	for _, t := range rack {
		if counts[t] > 0 {
			counts[t]--
			continue
		}
		out = append(out, t)
	}
	return out
}

func puzzleRunHandler(w http.ResponseWriter, r *http.Request) {
	setCORSHeaders(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req PuzzleRunRequest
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
	if req.Racks[0] == "" || req.Racks[1] == "" {
		http.Error(w, "Both racks are required", http.StatusBadRequest)
		return
	}
	if req.PauseMode == "" {
		http.Error(w, "pauseMode is required", http.StatusBadRequest)
		return
	}
	resp, err := runPuzzle(req, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}
