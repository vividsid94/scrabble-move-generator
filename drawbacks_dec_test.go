package main

import (
	"strings"
	"testing"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
)

// An opening play's candidates on an empty board.
func openingCandidates(t *testing.T, rack string) ([]scoredCandidate, *board.GameBoard) {
	t.Helper()
	if lexica == nil {
		if err := initService(); err != nil {
			t.Fatal(err)
		}
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	bd := board.MakeBoard(board.CrosswordGameBoard)
	cross_set.GenAllCrossSets(bd, gd, ld)
	bd.UpdateAllAnchors()
	all := turnCandidates(bd, gd, rack, 86)
	var plays []scoredCandidate
	for _, c := range all {
		if !c.isExchange {
			plays = append(plays, c)
		}
	}
	if len(plays) == 0 {
		t.Fatal("no plays")
	}
	return plays, bd
}

// customScore with no changes is the normal score, for every opening play.
func TestCustomScoreMatchesNormal(t *testing.T) {
	plays, bd := openingCandidates(t, "QUIZESR")
	for i := range plays {
		if got, want := customScore(&plays[i], bd, "", 0), plays[i].detailed.Score; got != want {
			t.Fatalf("%s: custom %d, normal %d", plays[i].detailed.Word, got, want)
		}
	}
}

func TestDecRescoring(t *testing.T) {
	plays, bd := openingCandidates(t, "QUIZESR")
	for i := range plays {
		c := &plays[i]
		normal := c.detailed.Score
		// Opening plays sit on the centre DWS: "weaker" drops it to plain,
		// so a play's whole sum is its letters (plus 50 for a bingo).
		if w := customScore(c, bd, "weaker", 0); w > normal {
			t.Fatalf("%s: weaker %d > normal %d", c.detailed.Word, w, normal)
		}
		if u := customScore(c, bd, "upgraded", 0); u < normal {
			t.Fatalf("%s: upgraded %d < normal %d", c.detailed.Word, u, normal)
		}
		if z := customScore(c, bd, "", 7); newTileCount(c) == 7 && z != 50 {
			t.Fatalf("%s: all zeroed = %d, want 50 (the bingo bonus)", c.detailed.Word, z)
		} else if newTileCount(c) < 7 && z != 0 {
			t.Fatalf("%s: all zeroed = %d, want 0", c.detailed.Word, z)
		}
	}
	// Half: a DWS sum of 15 is 22, not 22.5 (or 30).
	if got := squareWord("DWS", "half", 15); got != 22 {
		t.Fatalf("half DWS of 15 = %d", got)
	}
	if got := squareLetter("DLS", "half", 5); got != 7 {
		t.Fatalf("half DLS of K = %d, want 7", got)
	}
}

func TestSandbagCountsFromWordStart(t *testing.T) {
	plays, bd := openingCandidates(t, "QUIZESR")
	for i := range plays {
		c := &plays[i]
		if newTileCount(c) < 3 {
			continue
		}
		// Zero the first 2: the rest keep their value.
		first2 := 0
		n := 0
		for _, tl := range c.detailed.Tiles {
			if tl.IsNew && n < 2 {
				first2 += tileLetterValue(tl)
				n++
			}
		}
		got := customScore(c, bd, "", 2)
		if got > c.detailed.Score || (first2 > 0 && got == c.detailed.Score) {
			t.Fatalf("%s: zeroing the first 2 gave %d (normal %d)", c.detailed.Word, got, c.detailed.Score)
		}
		return
	}
}

func TestRavenousAndLetterOfTheLaw(t *testing.T) {
	plays, bd := openingCandidates(t, "EATQXZV")
	rav := DrawbackRule{Type: "formsWord", Letters: "EAT"}
	law := DrawbackRule{Type: "usesLetter", Letter: "K"}
	foundEat := false
	for i := range plays {
		w := plays[i].detailed.Word
		if formsWordOrLetter(rav, &plays[i], bd) != (w == "EAT") {
			t.Fatalf("Ravenous judged %s wrong", w)
		}
		if w == "EAT" {
			foundEat = true
		}
		if formsWordOrLetter(law, &plays[i], bd) {
			t.Fatalf("Letter Of The Law: %s has no K", w)
		}
	}
	if !foundEat {
		t.Fatal("EAT not among the plays")
	}
}

func TestLackOfFocusTwiceInARow(t *testing.T) {
	play := func(player, score int) SimTurn { return SimTurn{Player: player, Type: "play", Score: score} }
	rest := SimTurn{Player: 1, Type: "exchange"}
	gifted := play(1, 40)
	gifted.GiftBonus = 20
	for _, c := range []struct {
		turns []SimTurn
		want  bool
	}{
		{nil, false},
		{[]SimTurn{play(1, 26)}, true},
		{[]SimTurn{play(1, 25)}, false},
		{[]SimTurn{play(1, 26), play(2, 10)}, true},
		{[]SimTurn{play(2, 80)}, false},
		{[]SimTurn{play(1, 60), rest, rest}, true}, // exchanging doesn't reset it
		{[]SimTurn{play(1, 60), play(1, 12)}, false},
		{[]SimTurn{gifted}, false},
	} {
		if got := lackOfFocusBites(c.turns, 1, 25); got != c.want {
			t.Errorf("%+v: %v", c.turns, got)
		}
	}
}

func TestEndPenalties(t *testing.T) {
	bd := board.MakeBoard(board.CrosswordGameBoard)
	chromo := DrawbackRule{Type: "uncoveredBonusPenalty", Value: 10}
	if got := endPenalty(chromo, bd, nil); got != 61*10 {
		t.Fatalf("empty board Chromophobia = %d, want 610 (61 bonus squares incl. the star)", got)
	}
	blast := DrawbackRule{Type: "uncoveredMarkedPenalty", Value: 50, N: 8}
	marked := rollMarkedSquares(8)
	if len(marked) != 8 {
		t.Fatal("8 marks")
	}
	if got := endPenalty(blast, bd, marked); got != 400 {
		t.Fatalf("Blast Door on an empty board = %d", got)
	}
}

// Letter Of The Law finds the letter anywhere in a word formed.
func TestLetterOfTheLawFindsLetter(t *testing.T) {
	plays, bd := openingCandidates(t, "EATQXZV")
	law := DrawbackRule{Type: "usesLetter", Letter: "Q"}
	for i := range plays {
		if got, want := formsWordOrLetter(law, &plays[i], bd), strings.Contains(plays[i].detailed.Word, "Q"); got != want {
			t.Fatalf("%s: got %v", plays[i].detailed.Word, got)
		}
	}
}
