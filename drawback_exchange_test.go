package main

import (
	"fmt"
	"testing"
)

// Every drawback allows any exchange (2026-12-08) - including the ones that
// used to hold exchanges to the rule: Quota (tile count), the leave rule,
// pool parity, Peer Pressure and Restless Tiles.
func TestExchangesAlwaysAllowed(t *testing.T) {
	exchanges := []scoredCandidate{
		{isExchange: true, exchangeTiles: "A", leave: "BCDEFG"},
		{isExchange: true, exchangeTiles: "ABCD", leave: "EFG"},
		{isExchange: true, exchangeTiles: "ABCDEFG"},
	}
	rules := []DrawbackRule{
		{Type: "randomTileCountQuota"},
		{Type: "leaveValue", Comparator: "lt", Value: 0, AppliesToExchanges: true, AllowEmptyLeave: true},
		{Type: "poolParityAfterMove", Parity: "even", AppliesToExchanges: true},
		{Type: "useHighlightedTiles", Highlight: 4, Need: 3, AppliesToExchanges: true},
		{Type: "restlessTiles", Value: 2, AppliesToExchanges: true},
		{Type: "exceedOpponentLastPlayTileCount"},
	}
	for _, rule := range rules {
		got, _ := filterCandidatesByDrawback(append([]scoredCandidate{}, exchanges...), rule, "ABCDEFG", nil, 50, nil, 1, drawbackExtras{Quota: []int{2, 5}})
		if len(got) != len(exchanges) {
			t.Errorf("%s: kept %d of %d exchanges", rule.Type, len(got), len(exchanges))
		}
	}
}

// Quota's own roll (sims, and any caller without a server roll) never
// gives the same number twice.
func TestQuotaRollsTwoDifferentNumbers(t *testing.T) {
	for i := 0; i < 500; i++ {
		_, debug := filterCandidatesByDrawback(nil, DrawbackRule{Type: "randomTileCountQuota"}, "ABCDEFG", nil, 50, nil, 1, drawbackExtras{})
		var a, b int
		if _, err := fmtSscanf(debug, &a, &b); err != nil {
			t.Fatalf("unexpected debug note %q", debug)
		}
		if a == b || a < 1 || a > 7 || b < 1 || b > 7 {
			t.Fatalf("bad roll %d, %d", a, b)
		}
	}
}

func fmtSscanf(s string, a, b *int) (int, error) {
	return fmt.Sscanf(s, "Quota: needed %d or %d tiles this turn", a, b)
}

// Climbing the Ranks reports the drop: at rank 6 with no 6-tile play but a
// 5-tile one (and a 2-tile one), this turn calls for 5 - not 6, not 2.
func TestClimbTilesThisTurnDrops(t *testing.T) {
	tiles := func(n int) []MoveTile {
		out := make([]MoveTile, n)
		for i := range out {
			out[i] = MoveTile{IsNew: true}
		}
		return out
	}
	play := func(n int) scoredCandidate { return scoredCandidate{detailed: &DetailedMove{Tiles: tiles(n)}} }
	turns := []SimTurn{{Player: 1, Type: "play", Tiles: tiles(5)}} // last play 5 tiles -> rank 6
	candidates := []scoredCandidate{play(5), play(2), {isExchange: true, exchangeTiles: "ABCDEF"}}
	if got := climbTilesThisTurn(candidates, turns, 1, 7); got != 5 {
		t.Fatalf("climb tiles = %d, want 5", got)
	}
	if got := climbTilesThisTurn([]scoredCandidate{play(6), play(5)}, turns, 1, 7); got != 6 {
		t.Fatalf("climb tiles with a 6-tile play = %d, want 6", got)
	}
	if got := climbTilesThisTurn(nil, turns, 1, 7); got != 0 {
		t.Fatalf("climb tiles with no plays = %d, want 0", got)
	}
}
