package main

import "testing"

// Minefield (Kevin, 2026-12-31): a tile from either player in the zone ends
// the game as a loss for its holder, and a bot never plays in its own zone.
func TestMinefield(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	id := 38
	losses := 0
	for i := 0; i < 40; i++ {
		bots := [3]BotConfig{1: {Rank: 1}, 2: {Rank: 1}}
		holder := 1 + i%2
		bots[holder].DrawbackID = &id
		g := simulateOneGame(lexica[defaultLexicon], bots[1], bots[2])
		hit := false
		for j, turn := range g.Turns {
			if turn.Type != "play" || !placesInZone(turn.Tiles, g.ClaustroZones) {
				continue
			}
			hit = true
			if turn.Player == holder {
				t.Errorf("game %d: the bot played in its own zone", i)
			}
			if j != len(g.Turns)-1 {
				t.Errorf("game %d went on after a tile in the zone", i)
			}
		}
		if lost := g.EndReason == "drawbackLoss" && g.LossPlayer == holder; lost != hit {
			t.Errorf("game %d: tile in the zone %v, holder lost %v", i, hit, lost)
		}
		if hit {
			losses++
		}
	}
	if losses == 0 {
		t.Error("no game was lost to the zone, so nothing was checked")
	}
}
