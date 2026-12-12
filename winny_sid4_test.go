package main

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
)

// Game 1's opening rack: sid4 should end on RiBBONS/ROBBiNS at 8D or 8G.
func TestSid4Opening(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd := lexica[defaultLexicon]
	bd := board.MakeBoard(board.CrosswordGameBoard)
	cross_set.GenAllCrossSets(bd, gd, ld)
	bd.UpdateAllAnchors()
	all := champCandidates(gd, bd, "RBON?SB", 86)
	if len(all) > sid1Cands {
		all = all[:sid1Cands]
	}
	for i, c := range all {
		t.Logf("#%-2d %-14s equity %5.1f  penalty %4.1f", i+1, c.m.ShortDescription(), c.total, sid4OpeningPenalty(bd, c.m))
	}
	unseen := []rune{}
	for _, r := range standardTilePool {
		unseen = append(unseen, r)
	}
	turn, ok := sid4Opening(gd, bd, all, unseen, 86, WinnyConfig{Sims: 1000}, rand.New(rand.NewSource(1)))
	if !ok {
		t.Fatal("no opening bingo")
	}
	pos := strings.TrimSpace(turn.choice.m.ShortDescription())
	t.Logf("plays %s (%s), %d tied", pos, turn.rule, len(turn.candidates))
	if pos[:2] != "8D" && pos[:2] != "8G" {
		t.Errorf("played %s, want 8D or 8G", pos)
	}
}
