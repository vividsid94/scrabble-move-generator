package main

// Kevin's December drawbacks (2026-12-18): Bing0, Ravenous, Lack of Focus,
// Letter Of The Law, Chromophobia, Divine Gift, Blast Door, Sandbag and the
// two Budget Shortages. The registry entries are in drawbacks.go; the
// helpers they share live here.

import (
	"math/rand"
	"strings"

	"github.com/domino14/macondo/board"
)

// squareLetter / squareWord: what a bonus square does to a tile's value or a
// word's sum under squareRule - "" normal, "weaker" (Budget Shortage: one
// step down, doubles plain), "half" (Budget Shortage redux: doubles x1.5
// rounded down at once, triples x2), "upgraded" (Divine Gift: one step up,
// triples x4).
func squareLetter(sq, squareRule string, v int) int {
	switch sq {
	case "DLS":
		switch squareRule {
		case "weaker":
			return v
		case "half":
			return v * 3 / 2
		case "upgraded":
			return v * 3
		}
		return v * 2
	case "TLS":
		switch squareRule {
		case "weaker", "half":
			return v * 2
		case "upgraded":
			return v * 4
		}
		return v * 3
	}
	return v
}

func squareWord(sq, squareRule string, s int) int {
	switch sq {
	case "DWS":
		switch squareRule {
		case "weaker":
			return s
		case "half":
			return s * 3 / 2
		case "upgraded":
			return s * 3
		}
		return s * 2
	case "TWS":
		switch squareRule {
		case "weaker", "half":
			return s * 2
		case "upgraded":
			return s * 4
		}
		return s * 3
	}
	return s
}

// customScore: candidate c's score with bonus squares scoring by squareRule
// and the first zeroFirst new tiles (in the main word's order, from its
// start) worth 0 - in every word they're part of. bd is the board before
// the move. With "" and 0 it's the normal score.
func customScore(c *scoredCandidate, bd *board.GameBoard, squareRule string, zeroFirst int) int {
	return customScoreWith(c, bd, squareRule, zeroFirst, false)
}

// customScoreWith: customScore, with the tiles already on the board worth 0
// when deadBoard is set (Dead Weight).
func customScoreWith(c *scoredCandidate, bd *board.GameBoard, squareRule string, zeroFirst int, deadBoard bool) int {
	newValue := map[rcPos]int{}
	newCount := 0
	for _, t := range c.detailed.Tiles {
		if !t.IsNew {
			continue
		}
		v := tileLetterValue(t)
		if newCount < zeroFirst {
			v = 0
		}
		newCount++
		newValue[rcPos{t.Row, t.Col}] = v
	}
	total := 0
	for i, word := range wordsFormed(c, bd) {
		if i == 0 && len(word) < 2 {
			continue // a one-tile play's real word is its cross word
		}
		sum := 0
		var wordSquares []string
		for _, t := range word {
			pos := rcPos{t.Row, t.Col}
			if v, isNew := newValue[pos]; isNew {
				sq, _ := premiumTypeAt(t.Row, t.Col, bd)
				sum += squareLetter(sq, squareRule, v)
				if sq == "DWS" || sq == "TWS" {
					wordSquares = append(wordSquares, sq)
				}
			} else if !deadBoard {
				sum += tileLetterValue(t)
			}
		}
		for _, sq := range wordSquares {
			sum = squareWord(sq, squareRule, sum)
		}
		total += sum
	}
	if newCount == 7 {
		total += 50
	}
	return total
}

// customDelta: how much customScore's rules change c's normal score.
func customDelta(c *scoredCandidate, bd *board.GameBoard, squareRule string, zeroFirst int) int {
	return customScore(c, bd, squareRule, zeroFirst) - customScore(c, bd, "", 0)
}

// sandbagLeft (Sandbag): how many of the holder's first Value tiles are
// still to be placed (and score 0).
func sandbagLeft(rule DrawbackRule, turns []SimTurn, player int) int {
	return max(0, int(rule.Value)-tilesPlacedTotal(turns, player))
}

// addToScore changes a candidate's score (and both totals) by delta, on a
// copy of its DetailedMove so the caller's unfiltered snapshot is untouched.
func addToScore(c scoredCandidate, delta int) scoredCandidate {
	if delta == 0 || c.isExchange {
		return c
	}
	d := *c.detailed
	d.Score += delta
	c.detailed = &d
	c.total += float64(delta)
	c.baselineTotal += float64(delta)
	return c
}

// rescoreForDecDrawbacks: Bing0, Sandbag, Dead Weight and the Budget Shortages change what
// the holder's plays score. ok is false for any other rule.
func rescoreForDecDrawbacks(candidates []scoredCandidate, rule DrawbackRule, bd *board.GameBoard, turns []SimTurn, player int) ([]scoredCandidate, bool) {
	var delta func(c *scoredCandidate) int
	switch rule.Type {
	case "noBingoBonus":
		delta = func(c *scoredCandidate) int {
			if newTileCount(c) == 7 {
				return -50
			}
			return 0
		}
	case "sandbag":
		left := sandbagLeft(rule, turns, player)
		delta = func(c *scoredCandidate) int { return customDelta(c, bd, "", left) }
	case "deadBoardTiles":
		delta = func(c *scoredCandidate) int {
			return customScoreWith(c, bd, "", 0, true) - customScore(c, bd, "", 0)
		}
	case "budgetSquares":
		delta = func(c *scoredCandidate) int { return customDelta(c, bd, rule.SquareRule, 0) }
	default:
		return candidates, false
	}
	out := make([]scoredCandidate, len(candidates))
	for i, c := range candidates {
		if c.isExchange {
			out[i] = c
		} else {
			out[i] = addToScore(c, delta(&c))
		}
	}
	return out, true
}

// giftBonus (Divine Gift): what the holder's opponent really scores on top
// of the normal score - their bonus squares are a step stronger.
func giftBonus(c *scoredCandidate, bd *board.GameBoard) int {
	if c == nil || c.isExchange {
		return 0
	}
	return customDelta(c, bd, "upgraded", 0)
}

// holdsGift: does this drawback id give its holder's opponent Divine Gift's
// stronger squares?
func holdsGift(id int) bool {
	def, ok := drawbackByID[id]
	return ok && def.Rule.Type == "giftSquares"
}

// formsWordOrLetter (Ravenous, Letter Of The Law): does any word the play
// forms spell rule.Letters exactly (Ravenous), or contain rule.Letter
// (Letter Of The Law)? Board tiles count; a blank counts as its letter.
func formsWordOrLetter(rule DrawbackRule, c *scoredCandidate, bd *board.GameBoard) bool {
	for i, word := range wordsFormed(c, bd) {
		if i == 0 && len(word) < 2 {
			continue
		}
		var b strings.Builder
		for _, t := range word {
			b.WriteString(strings.ToUpper(t.Letter))
		}
		w := b.String()
		switch rule.Type {
		case "formsWord":
			if w == rule.Letters {
				return true
			}
		case "usesLetter":
			if rule.Letter != "" && strings.Contains(w, strings.ToUpper(rule.Letter)) {
				return true
			}
		}
	}
	return false
}

// rollLawLetter: Letter Of The Law's letter, A-Z with equal chances.
func rollLawLetter() string {
	return string(rune('A' + rand.Intn(26)))
}

// lackOfFocusBites: Lack of Focus caps the holder's next play after one that
// scored over limit. Exchanges and passes in between change nothing. An
// opponent's Divine Gift isn't counted: the holder can't see it.
func lackOfFocusBites(turns []SimTurn, player int, limit float64) bool {
	for i := len(turns) - 1; i >= 0; i-- {
		if turns[i].Player == player && turns[i].Type == "play" {
			return float64(turns[i].Score-turns[i].GiftBonus) > limit
		}
	}
	return false
}

// rollMarkedSquares (Blast Door): n random squares, never the centre.
func rollMarkedSquares(n int) [][2]int {
	var all [][2]int
	for r := 0; r < 15; r++ {
		for c := 0; c < 15; c++ {
			if r != 7 || c != 7 {
				all = append(all, [2]int{r, c})
			}
		}
	}
	rand.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
	return all[:n]
}

// endPenalty (Chromophobia, Blast Door): points the holder loses once the
// game is over - Value for each bonus square (Chromophobia) or marked square
// (Blast Door) still uncovered, whoever could have covered it.
func endPenalty(rule DrawbackRule, bd *board.GameBoard, marked [][2]int) int {
	n := 0
	switch rule.Type {
	case "uncoveredBonusPenalty":
		for r := 0; r < 15; r++ {
			for c := 0; c < 15; c++ {
				if sq, ok := premiumTypeAt(r, c, bd); ok && sq != "" {
					n++
				}
			}
		}
	case "uncoveredMarkedPenalty":
		for _, sq := range marked {
			if bd.GetLetter(sq[0], sq[1]) == 0 {
				n++
			}
		}
	default:
		return 0
	}
	return n * int(rule.Value)
}
