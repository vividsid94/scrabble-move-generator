package main

import (
	"testing"

	"github.com/domino14/macondo/board"
)

// Occupancy is all tunnelSquares reads: any non-zero letter counts as filled.
func placeLetters(bd *board.GameBoard, row, col int, word string, down bool) {
	for i := range word {
		r, c := row, col+i
		if down {
			r, c = row+i, col
		}
		bd.SetLetter(r, c, 1)
	}
}

func TestTunnelSquaresIgnoresTilesTheWordRanThrough(t *testing.T) {
	bd := board.MakeBoard(board.CrosswordGameBoard)
	// SORPTIVE across row 5, cols 6-13. ETAMINE down col 10, rows 4-10,
	// using the T that was already on the board.
	placeLetters(bd, 5, 6, "SORPTIVE", false)
	bd.SetLetter(4, 10, 1)  // E
	bd.SetLetter(6, 10, 1)  // A
	bd.SetLetter(7, 10, 1)  // M
	bd.SetLetter(8, 10, 1)  // I
	bd.SetLetter(9, 10, 1)  // N
	bd.SetLetter(10, 10, 1) // E

	turns := []SimTurn{{
		Type: "play",
		Tiles: []MoveTile{
			{Row: 4, Col: 10, Letter: "E", IsNew: true},
			{Row: 5, Col: 10, Letter: "T", IsNew: false},
			{Row: 6, Col: 10, Letter: "A", IsNew: true},
			{Row: 7, Col: 10, Letter: "M", IsNew: true},
			{Row: 8, Col: 10, Letter: "I", IsNew: true},
			{Row: 9, Col: 10, Letter: "N", IsNew: true},
			{Row: 10, Col: 10, Letter: "E", IsNew: true},
		},
	}}

	got := tunnelSquares(turns, bd)
	// Ends of SORPTIVE, reached only by walking left/right from the old T.
	for _, sq := range []rcPos{{5, 5}, {5, 14}} {
		if got[sq] {
			t.Errorf("square %v is beside SORPTIVE, not beside a tile ETAMINE placed", sq)
		}
	}
	// Beside a newly placed ETAMINE tile.
	if !got[rcPos{4, 9}] || !got[rcPos{4, 11}] {
		t.Errorf("expected squares beside the new E of ETAMINE, got %v", got)
	}
}
