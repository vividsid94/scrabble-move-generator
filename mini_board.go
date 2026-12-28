package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand"
	"net/http"
	"sort"
	"strings"

	"github.com/domino14/macondo/board"
	macondomove "github.com/domino14/macondo/move"
)

// The mini daily (whiffers design/__mini-daily.html): a game on a smaller
// board with its own bonus squares and a smaller tile set, against a weak
// bot that only knows common words.
//
// /generate-moves takes any odd-sized board from minBoardDim to 15. On a
// board under 15x15 the bonus squares are exactly the ones sent (none, if
// none are sent); a 15x15 board still starts from the standard layout. Every
// other endpoint is 15x15 only.

const minBoardDim = 9

// validateBoardSize returns an error message, or "" for a square board of a
// size we take. Odd sizes only, so there is a centre square to start on.
func validateBoardSize(cells [][]string) string {
	n := len(cells)
	if n < minBoardDim || n > boardSize || n%2 == 0 {
		return fmt.Sprintf("Board must be square, with an odd size from %d to %d", minBoardDim, boardSize)
	}
	for _, row := range cells {
		if len(row) != n {
			return "Board must be square"
		}
	}
	return ""
}

// boardLayoutFor is the bonus square layout for a board of size n.
func boardLayoutFor(n int, premiumSquares []PremiumSquare) []string {
	if n == boardSize {
		return createCustomBoardLayout(premiumSquares)
	}
	layout := make([][]byte, n)
	for i := range layout {
		layout[i] = []byte(strings.Repeat(" ", n))
	}
	// Same symbols as createCustomBoardLayout.
	symbols := map[string]byte{"DLS": '\'', "TLS": '"', "DWS": '-', "TWS": '=', "CENTER": '-'}
	for _, ps := range premiumSquares {
		if ps.Row < 0 || ps.Row >= n || ps.Col < 0 || ps.Col >= n {
			continue
		}
		if s, ok := symbols[strings.ToUpper(ps.Type)]; ok {
			layout[ps.Row][ps.Col] = s
		}
	}
	rows := make([]string, n)
	for i := range layout {
		rows[i] = string(layout[i])
	}
	return rows
}

// Common words: see THIRD_PARTY_CEL.md.
//
//go:embed common_words.txt
var commonWordsData string

var commonWords = func() map[string]bool {
	words := map[string]bool{}
	for _, w := range strings.Fields(commonWordsData) {
		words[w] = true
	}
	return words
}()

// onlyCommonWords: is every word this play makes a common one? bd is the
// board before the play.
func onlyCommonWords(m *macondomove.Move, bd *board.GameBoard) bool {
	words, err := bd.FormedWords(m)
	if err != nil {
		return false
	}
	for _, w := range words {
		if !commonWords[strings.ToUpper(w.UserVisible(alph))] {
			return false
		}
	}
	return true
}

// The weak bot. It aims for a share of the best score it can see, give or
// take, and picks one of the few plays nearest to that. So it stays about
// equally weak whatever the board and rack, where "the 15th best move" would
// not: late in a small game there may only be ten.
const (
	weakBotMaxWord   = 6 // longest word it plays
	weakBotMaxTiles  = 5 // most tiles it lays
	weakBotSpread    = 0.3
	weakBotShortlist = 4
)

type MiniBotTurnRequest struct {
	Board          [][]string      `json:"board"`
	PremiumSquares []PremiumSquare `json:"premiumSquares,omitempty"`
	Rack           string          `json:"rack"`
	Lexicon        string          `json:"lexicon,omitempty"`
	// Share of the best score to aim for, above 0 and up to 1: 0.45 is easy,
	// 0.7 harder.
	Share float64 `json:"share"`
	// Seed fixes the random pick: the same seed, board and rack always give
	// the same play, so everyone meets the same bot on the same day.
	Seed string `json:"seed"`
}

type MiniBotTurnResponse struct {
	Move    *Move  `json:"move"` // null: no play, so it passes
	Lexicon string `json:"lexicon"`
}

func pickWeakMove(moves []Move, share float64, seed string) *Move {
	newTiles := func(m Move) int {
		n := 0
		for _, t := range m.Tiles {
			if t.IsNew {
				n++
			}
		}
		return n
	}
	var easy []Move
	for _, m := range moves {
		if len(m.Tiles) <= weakBotMaxWord && newTiles(m) <= weakBotMaxTiles {
			easy = append(easy, m)
		}
	}
	if len(easy) == 0 {
		easy = append(easy, moves...)
	}
	if len(easy) == 0 {
		return nil
	}
	best := 0
	for _, m := range easy {
		best = max(best, m.Score)
	}
	h := fnv.New64a()
	h.Write([]byte(seed))
	rng := rand.New(rand.NewSource(int64(h.Sum64())))
	want := float64(best) * math.Min(1, share+(rng.Float64()-0.5)*weakBotSpread)
	off := func(m Move) float64 { return math.Abs(float64(m.Score) - want) }
	// Ties are broken by the play itself, so the order never depends on how
	// the moves were generated.
	sort.Slice(easy, func(i, j int) bool {
		a, b := easy[i], easy[j]
		if off(a) != off(b) {
			return off(a) < off(b)
		}
		if a.Score != b.Score {
			return a.Score < b.Score
		}
		if a.Position != b.Position {
			return a.Position < b.Position
		}
		return a.Word < b.Word
	})
	return &easy[rng.Intn(min(weakBotShortlist, len(easy)))]
}

func miniBotTurnHandler(w http.ResponseWriter, r *http.Request) {
	setCORSHeaders(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req MiniBotTurnRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	msg := validateBoardSize(req.Board)
	if req.Rack == "" {
		msg = "Rack is required"
	} else if msg == "" && !(req.Share > 0 && req.Share <= 1) {
		msg = "Share must be above 0 and up to 1"
	}
	if msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return
	}
	moves, _, lexiconName, err := rankMovesForRequest(GenerateMovesRequest{
		Rack: req.Rack, Board: req.Board, PremiumSquares: req.PremiumSquares,
		Lexicon: req.Lexicon, CommonWordsOnly: true, TopN: math.MaxInt,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(MiniBotTurnResponse{Move: pickWeakMove(moves, req.Share, req.Seed), Lexicon: lexiconName})
}
