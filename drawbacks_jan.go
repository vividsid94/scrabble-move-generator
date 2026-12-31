package main

// Kevin's drawbacks of 2026-12-31: Scorched Earth, Demolition Derby, Dead
// Weight (scored in drawbacks_dec.go) and Foxblock. In a server game
// whiffers-api keeps the squares and bombs; here is the Sandbox's own copy.

import (
	"math/rand"
	"sort"
	"strings"

	"github.com/domino14/macondo/board"
	"github.com/domino14/word-golib/kwg"
)

// Squares are row*15 + col.
const centerSquare = 7*15 + 7

// markEmptySquares adds n random empty squares to marked, never one already
// in it, nor the centre (the opening play has to cover it).
func markEmptySquares(bd *board.GameBoard, marked map[int]bool, n int) {
	var free []int
	for sq := 0; sq < 225; sq++ {
		if sq != centerSquare && !marked[sq] && bd.GetLetter(sq/15, sq%15) == 0 {
			free = append(free, sq)
		}
	}
	rand.Shuffle(len(free), func(i, j int) { free[i], free[j] = free[j], free[i] })
	for _, sq := range free[:min(n, len(free))] {
		marked[sq] = true
	}
}

// placesOnSquares: does a play put a new tile on any of the squares?
func placesOnSquares(tiles []MoveTile, squares map[int]bool) bool {
	for _, t := range tiles {
		if t.IsNew && squares[t.Row*15+t.Col] {
			return true
		}
	}
	return false
}

// bombsHit (Demolition Derby): the bombs a play lands on.
func bombsHit(c *scoredCandidate, bombs map[int]bool) []int {
	if c == nil || c.isExchange {
		return nil
	}
	var hit []int
	for _, t := range c.detailed.Tiles {
		if sq := t.Row*15 + t.Col; t.IsNew && bombs[sq] {
			hit = append(hit, sq)
		}
	}
	return hit
}

// foxblockSquares (Foxblock): where the top play of a random rack from the
// unseen tiles would go - its new tiles, less the centre. On an empty board
// it's turned to run down: the Sandbox's bots only open across, and a real
// game's holder can always open the other way.
func foxblockSquares(gd *kwg.KWG, bd *board.GameBoard, unseen string) map[int]bool {
	plays := turnCandidates(bd, gd, drawRandomTiles(unseen, 7), 0) // 0: word plays only
	squares := map[int]bool{}
	if len(plays) == 0 {
		return squares
	}
	sort.SliceStable(plays, func(i, j int) bool { return plays[i].total > plays[j].total })
	opening := bd.GetLetter(7, 7) == 0
	for _, t := range plays[0].detailed.Tiles {
		sq := t.Row*15 + t.Col
		if opening {
			sq = t.Col*15 + t.Row
		}
		if t.IsNew && sq != centerSquare {
			squares[sq] = true
		}
	}
	return squares
}

// hasDuplicates (Lonerism): is any tile on the rack held more than once?
func hasDuplicates(rack string) bool {
	for _, r := range rack {
		if strings.Count(rack, string(r)) > 1 {
			return true
		}
	}
	return false
}
