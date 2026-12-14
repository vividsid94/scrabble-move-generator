package main

import (
	"math"
	"strings"
)

// Opponent bingo chance for 90s Wally, the rules bot: a fixed table, measured
// once (2026-10-20) from about 118,000 turns of Wally-vs-Wally games. Each
// point is a board openness (7-letter + 8-letter openness after a move) and
// how often the opponent played a bingo on the very next turn, smoothed so it
// never goes down as openness rises. Looked up at play time; no simulation.
var opponentBingoCurve = [][2]float64{
	{0, 0.0634},
	{0.048, 0.0684},
	{0.15, 0.1111},
	{0.25, 0.1395},
	{0.4, 0.153},
	{0.574, 0.1747},
	{0.726, 0.1776},
	{0.898, 0.2008},
	{1.121, 0.2074},
	{1.371, 0.2257},
	{1.622, 0.2365},
	{1.871, 0.2425},
	{2.232, 0.2481},
	{2.737, 0.261},
	{3.443, 0.2649},
	{4.738, 0.2715},
}

// netBingoCost: what an opponent bingo costs in points - their average
// next-turn score with a bingo (78.6) minus without one (29.5), measured from
// the same games. Steady through the game (49.5 early, 48.6 middle, 49.4 late).
const netBingoCost = 49.1

// opponentBingoChanceWithUnseen adjusts the curve's chance by the tiles the
// player can't see (bag + opponent rack; '?' for blanks): a logistic model
// on the curve's log-odds plus the unseen tiles' make-up. Fit 2026-12-14 on
// 392,923 Wally-vs-Wally turns (TestNinetiesBingoFit; 80/20 held out):
// held-out log loss 0.4756 vs 0.4920 for the curve alone (0.5012 for a flat
// rate). Checked on 1000 boards x 1000 random racks: correlation with each
// board's bingo % 0.88-0.89, vs 0.60-0.64 for the curve alone. Blanks unseen
// matter most. An empty unseen string falls back to the curve.
func opponentBingoChanceWithUnseen(openness float64, unseen string) float64 {
	p := opponentBingoChance(openness)
	n := float64(len(unseen))
	if n == 0 {
		return p
	}
	var blank, s, vowels, good, hard float64
	counts := map[rune]float64{}
	for _, r := range strings.ToUpper(unseen) {
		counts[r]++
		switch {
		case r == '?':
			blank++
		case r == 'S':
			s++
		}
		if strings.ContainsRune("AEIOU", r) {
			vowels++
		}
		if strings.ContainsRune("AEINRST", r) {
			good++
		}
		if strings.ContainsRune("JQXZVKW", r) {
			hard++
		}
	}
	dup := 0.0
	for _, c := range counts {
		dup += (c / n) * (c / n)
	}
	z := -1.390 + 1.070*math.Log(p/(1-p)) +
		17.038*blank/n + 3.292*s/n - 1.212*math.Abs(vowels/n-0.4) +
		3.446*good/n - 4.830*hard/n - 5.414*dup
	return 1 / (1 + math.Exp(-z))
}

// opponentBingoChance reads the curve, with straight lines between points
// and flat beyond the ends.
func opponentBingoChance(openness float64) float64 {
	curve := opponentBingoCurve
	if openness <= curve[0][0] {
		return curve[0][1]
	}
	for i := 1; i < len(curve); i++ {
		if openness <= curve[i][0] {
			x0, p0, x1, p1 := curve[i-1][0], curve[i-1][1], curve[i][0], curve[i][1]
			return p0 + (p1-p0)*(openness-x0)/(x1-x0)
		}
	}
	return curve[len(curve)-1][1]
}
