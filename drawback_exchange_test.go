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

// Climbing the Ranks (2026-12-18 rework): the previous turn's count, one
// fewer or one more after a scoring play; 6 or fewer after a turn that
// didn't score; anything before the first turn.
func TestClimbRange(t *testing.T) {
	tiles := func(n int) []MoveTile {
		out := make([]MoveTile, n)
		for i := range out {
			out[i] = MoveTile{IsNew: true}
		}
		return out
	}
	cases := []struct {
		turns  []SimTurn
		lo, hi int
	}{
		{nil, 1, 7},
		{[]SimTurn{{Player: 1, Type: "play", Score: 20, Tiles: tiles(4)}}, 3, 5},
		{[]SimTurn{{Player: 1, Type: "play", Score: 20, Tiles: tiles(1)}}, 1, 2},
		{[]SimTurn{{Player: 1, Type: "play", Score: 80, Tiles: tiles(7)}}, 6, 7},
		{[]SimTurn{{Player: 1, Type: "play", Score: 0, Tiles: tiles(4)}}, 1, 6},
		{[]SimTurn{{Player: 1, Type: "play", Score: 20, Tiles: tiles(4)}, {Player: 1, Type: "exchange"}}, 1, 6},
		{[]SimTurn{{Player: 1, Type: "pass"}, {Player: 2, Type: "play", Score: 9, Tiles: tiles(2)}}, 1, 6},
	}
	for i, c := range cases {
		if lo, hi := climbRange(c.turns, 1, 7); lo != c.lo || hi != c.hi {
			t.Fatalf("case %d: got %d-%d, want %d-%d", i, lo, hi, c.lo, c.hi)
		}
	}
}
