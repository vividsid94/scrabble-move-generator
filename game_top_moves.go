package main

// /game-top-moves: Ask Wally for every turn of a game in one request.
//
// The Viewer's Ask Wally "Auto" switch shows Wally's choices for each
// position as you step through a finished game. Asking /generate-moves once
// per turn meant one round trip per step; here the browser sends every
// position at once (board before the move, the mover's rack, tiles left in
// the bag) and gets every turn's ranked list back, ranked exactly like
// /generate-moves (rankMovesForRequest). Positions with no rack come back
// with no moves rather than failing the whole request.
//
// A separate endpoint, not a flag on /generate-moves, so the callers that
// use that one keep an endpoint that never changes under them.

import (
	"encoding/json"
	"net/http"
)

// A game is at most ~50 turns; this leaves room and caps the work.
const maxGameTopMovesPositions = 120

type GameTopMovesPosition struct {
	Board    [][]string `json:"board"` // blanks lowercase, same as /generate-moves
	Rack     string     `json:"rack"`
	PoolSize int        `json:"poolSize,omitempty"`
}

type GameTopMovesRequest struct {
	Positions []GameTopMovesPosition `json:"positions"`
	Lexicon   string                 `json:"lexicon,omitempty"`
	TopN      int                    `json:"topN,omitempty"`
}

type GameTopMovesTurn struct {
	Moves []Move `json:"moves"`
	Total int    `json:"total"`
	// Set when this one position couldn't be ranked (bad board, unknown
	// letters); the rest of the game still comes back.
	Error string `json:"error,omitempty"`
}

type GameTopMovesResponse struct {
	Turns   []GameTopMovesTurn `json:"turns"`
	Lexicon string             `json:"lexicon"`
}

func gameTopMovesHandler(w http.ResponseWriter, r *http.Request) {
	setCORSHeaders(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req GameTopMovesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	if len(req.Positions) == 0 {
		http.Error(w, "positions is required", http.StatusBadRequest)
		return
	}
	if len(req.Positions) > maxGameTopMovesPositions {
		http.Error(w, "Too many positions", http.StatusBadRequest)
		return
	}
	if req.TopN <= 0 {
		req.TopN = 10
	}
	// Check the dictionary once up front, so a bad one is a 400 rather than
	// the same error repeated on every turn.
	_, lexiconName, err := resolveLexicon(req.Lexicon)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	resp := GameTopMovesResponse{Turns: make([]GameTopMovesTurn, len(req.Positions)), Lexicon: lexiconName}
	for i, p := range req.Positions {
		resp.Turns[i] = rankGamePosition(p, req.Lexicon, req.TopN)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func rankGamePosition(p GameTopMovesPosition, lexicon string, topN int) GameTopMovesTurn {
	if p.Rack == "" {
		return GameTopMovesTurn{Moves: []Move{}}
	}
	one := GenerateMovesRequest{Rack: p.Rack, Board: p.Board, PoolSize: p.PoolSize, Lexicon: lexicon, TopN: topN}
	if msg := validateMovesRequest(&one); msg != "" {
		return GameTopMovesTurn{Moves: []Move{}, Error: msg}
	}
	moves, total, _, err := rankMovesForRequest(one)
	if err != nil {
		return GameTopMovesTurn{Moves: []Move{}, Error: err.Error()}
	}
	if moves == nil {
		moves = []Move{}
	}
	return GameTopMovesTurn{Moves: moves, Total: total}
}
