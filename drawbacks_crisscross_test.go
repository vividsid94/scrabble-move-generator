package main

import "testing"

func crisscrossTurn(player int, dir string, newTiles int) SimTurn {
	tiles := []MoveTile{{IsNew: false}}
	for i := 0; i < newTiles; i++ {
		tiles = append(tiles, MoveTile{IsNew: true})
	}
	return SimTurn{Player: player, Type: "play", Direction: dir, Tiles: tiles}
}

func TestCrisscrossOneTilePlaysFlip(t *testing.T) {
	down, across := crisscrossTurn(1, "down", 4), crisscrossTurn(1, "right", 4)
	// The engine reads a lone tile as either direction; it must not matter.
	oneR, oneD := crisscrossTurn(1, "right", 1), crisscrossTurn(1, "down", 1)
	swap := SimTurn{Player: 1, Type: "exchange", Direction: "exchange"}
	for _, tc := range []struct {
		name  string
		turns []SimTurn
		want  string
	}{
		{"nothing yet", nil, ""},
		{"down", []SimTurn{down}, "down"},
		{"down, one tile", []SimTurn{down, oneR}, "right"},
		{"down, one tile read as down", []SimTurn{down, oneD}, "right"},
		{"across, one tile", []SimTurn{across, oneR}, "down"},
		{"two one-tile plays", []SimTurn{down, oneR, oneD}, "down"},
		{"exchange changes nothing", []SimTurn{down, oneR, swap}, "right"},
		{"one tile first", []SimTurn{oneR}, ""},
		{"opponent's plays don't count", []SimTurn{down, crisscrossTurn(2, "right", 1), crisscrossTurn(2, "right", 5)}, "down"},
	} {
		if got := crisscrossLastDirection(tc.turns, 1); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}

	// Through the rule itself: down, then one tile, so down is due again.
	plays, bd := openingCandidates(t, "QUIZESR")
	rule := DrawbackRule{Type: "mustAlternateDirection"}
	turns := []SimTurn{down, oneR}
	for i := range plays {
		c := &plays[i]
		want := newTileCount(c) <= 1 || c.detailed.Direction == "down"
		if got := evaluateDrawback(rule, c, "QUIZESR", bd, 80, turns, 1); got != want {
			t.Fatalf("%s %s: allowed %v, want %v", c.detailed.Word, c.detailed.Direction, got, want)
		}
	}
}
