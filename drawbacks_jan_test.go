package main

import (
	"sort"
	"strings"
	"testing"

)

func multiset(s string) string {
	r := strings.Split(strings.ToUpper(s), "")
	sort.Strings(r)
	return strings.Join(r, "")
}

// Whole games, one side holding each of the 2026-12-31 drawbacks: every play
// the holder makes fits its rule, and no tile is ever lost or made up.
func TestJanDrawbacksInGames(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd := lexica[defaultLexicon]
	bit := map[int]int{}
	for _, id := range []int{6, 49, 73, 74, 75, 76} {
		for i := 0; i < 30; i++ {
			id := id
			bots := [3]BotConfig{1: {Rank: 1}, 2: {Rank: 1}}
			holder := 1 + i%2
			bots[holder].DrawbackID = &id
			g := simulateOneGame(gd, bots[1], bots[2])
			tiles := g.Player1FinalRack + g.Player2FinalRack + g.FinalPool
			plays := 0
			for _, turn := range g.Turns {
				if turn.Type == "play" {
					tiles += newlyUsedLetters(turn.Tiles)
					plays++
				}
				if turn.Player != holder {
					continue
				}
				switch {
				case id == 6 && countVowels(turn.RackBefore) < 4:
					bit[id]++
					if turn.Type == "play" && vowelsPlaced(turn.Tiles) > 0 {
						t.Errorf("Vowelitis: played %s from %s", turn.Word, turn.RackBefore)
					}
				case id == 49 && hasDuplicates(turn.RackBefore):
					bit[id]++
					if turn.Type == "play" && turn.Score > 20 {
						t.Errorf("Lonerism: %s scored %d from %s", turn.Word, turn.Score, turn.RackBefore)
					}
				case id == 74 && strings.Contains(turn.DrawbackDebug, "blown up"):
					bit[id]++
					if turn.Type != "exchange" || turn.Score != 0 || turn.TilesExchanged == "" {
						t.Errorf("Demolition Derby: blown up but %+v", turn)
					}
				case id == 73 || id == 76 || id == 75:
					bit[id]++
				}
			}
			if multiset(tiles) != multiset(standardTilePool) {
				t.Fatalf("drawback %d: tiles don't add up after the game", id)
			}
			if plays < 6 {
				t.Errorf("drawback %d: only %d plays in the game", id, plays)
			}
		}
		if bit[id] == 0 {
			t.Errorf("drawback %d never applied", id)
		}
	}
}

func TestJanSquares(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd := lexica[defaultLexicon]
	cells := make([][]string, 15)
	for r := range cells {
		cells[r] = make([]string, 15)
	}
	empty, _ := boardFromStrings(cells, gd)
	for i, l := range strings.Split("QUOTA", "") {
		cells[7][5+i] = l
	}
	bd, _ := boardFromStrings(cells, gd)

	// Marking: distinct, empty, never the centre.
	marked := map[int]bool{}
	for i := 1; i <= 20; i++ {
		markEmptySquares(bd, marked, 2)
		if len(marked) != 2*i {
			t.Fatalf("%d marked after %d turns", len(marked), i)
		}
	}
	for sq := range marked {
		if bd.GetLetter(sq/15, sq%15) != 0 {
			t.Error("marked a covered square")
		}
	}
	all := map[int]bool{}
	markEmptySquares(empty, all, 500)
	if len(all) != 224 || all[centerSquare] {
		t.Error("the centre can't be marked")
	}

	for i := 0; i < 20; i++ {
		fox := foxblockSquares(gd, bd, "AAEEIIOONNRRTTSSLLDD?")
		if len(fox) == 0 || fox[centerSquare] || len(fox) > 7 {
			t.Errorf("foxblock blocked %d squares", len(fox))
		}
	}

	// Dead Weight: QUOTA+S scores the S alone, with QUOTA's 14 points gone.
	for _, c := range turnCandidates(bd, gd, "S", 0) {
		if c.detailed.Word != "QUOTAS" {
			continue
		}
		dead, _ := rescoreForDecDrawbacks([]scoredCandidate{c}, DrawbackRule{Type: "deadBoardTiles"}, bd, nil, 1)
		if got := c.detailed.Score - dead[0].detailed.Score; got != 14 {
			t.Errorf("QUOTAS lost %d points, want 14", got)
		}
		return
	}
	t.Error("QUOTAS not found")
}

