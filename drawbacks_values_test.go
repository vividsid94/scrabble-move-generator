package main

import "testing"

// Kevin's Decay plays (2026-12-28): a blank worth -3 counts as -3, and the
// copy the player chose is the one scored.
func TestDecayValues(t *testing.T) {
	openingCandidates(t, "QUIZESR") // loads the lexica
	board := make([][]string, 15)
	for r := range board {
		board[r] = make([]string, 15)
	}
	across := func(row, col int, word string) {
		for i, l := range word {
			board[row][col+i] = string(l)
		}
	}
	across(11, 8, "CHARGED")
	across(13, 8, "INCOG")
	for i, l := range "HIRTED" {
		board[6+i][14] = string(l)
	}
	judge := func(rack string, values []TileValue, tiles []MoveTile, chosen [][3]int) int {
		resp, err := judgeDrawbackTurn(DrawbackMovesRequest{
			Board: board, Rack: rack, PoolSize: 0, DrawbackID: 52, Player: 1,
			RackValues: values, Proposed: tiles, ProposedValues: chosen,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !resp.ProposedAllowed {
			t.Fatalf("refused: %s", resp.ProposedReason)
		}
		return resp.Proposed.Score
	}

	// PEAs / INCOGs / PE with P 2, A -1, blank -3:
	// (2+1-1-3)x2 + (8-3)x2 + (2+1) = -2 + 10 + 3.
	peas := []MoveTile{{Row: 10, Col: 13, Letter: "P"}, {Row: 12, Col: 13, Letter: "A"}, {Row: 13, Col: 13, Letter: "S", IsBlank: true}}
	if got := judge("PA?", []TileValue{{"P", 2}, {"A", -1}, {"?", -3}}, peas, nil); got != 11 {
		t.Errorf("PEAs = %d, want 11", got)
	}
	// A normal blank is still 0.
	if got := judge("PA?", []TileValue{{"P", 2}, {"A", -1}, {"?", 0}}, peas, nil); got != 23 {
		t.Errorf("PEAs with a fresh blank = %d, want 23", got)
	}

	// Two A's, 1 and -4: the chosen one is scored, else the higher.
	pea := []MoveTile{{Row: 10, Col: 13, Letter: "P"}, {Row: 12, Col: 13, Letter: "A"}, {Row: 13, Col: 13, Letter: "S", IsBlank: true}}
	vals := []TileValue{{"P", 3}, {"A", 1}, {"A", -4}, {"?", 0}}
	high := judge("PAA?", vals, pea, nil)
	low := judge("PAA?", vals, pea, [][3]int{{10, 13, 3}, {12, 13, -4}, {13, 13, 0}})
	if high-low != 10 { // 5 points on a double word
		t.Errorf("high copy %d, low copy %d: want 10 apart", high, low)
	}
}
