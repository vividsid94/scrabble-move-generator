package main

// Opponent bingo chance for 90s Wally, the rules bot: a fixed table, measured
// from Wally-vs-Wally games. Each point is a board openness (7-letter +
// 8-letter openness after a move) and how often the opponent played a bingo
// on the very next turn, kept from going down as openness rises. Looked up at
// play time; no simulation.
//
// Re-measured 2026-12-13 when openness changed to count each hook spot and
// floater once (its best lane): 589,039 turns from 30,000 games
// (TestNinetiesBingoCurve); openness exactly 0, then 15 equal-count groups.
// (The first curve, 2026-10-20, was on the old counting: about 118,000 turns.)
var opponentBingoCurve = [][2]float64{
	{0, 0.0685},
	{0.069, 0.0855},
	{0.186, 0.1361},
	{0.292, 0.1656},
	{0.39, 0.1824},
	{0.482, 0.1926},
	{0.571, 0.202},
	{0.661, 0.2109},
	{0.754, 0.2191},
	{0.851, 0.2288},
	{0.956, 0.2324},
	{1.072, 0.2375},
	{1.207, 0.2441},
	{1.386, 0.2474},
	{1.665, 0.2515},
	{2.274, 0.2538},
}

// netBingoCost: what an opponent bingo costs in points - their average
// next-turn score with a bingo (78.6) minus without one (29.5), measured from
// the same games. Steady through the game (49.5 early, 48.6 middle, 49.4 late).
const netBingoCost = 49.1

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
