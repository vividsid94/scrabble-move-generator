package main

// Sid's own defense rules for Winny ("sid1", 2026-12-11), tested against
// Wally with WINNY_ALGO=sid1 (winny_matchup_test.go). Each turn:
//
//  0. Candidates: Wally's top 10 moves by equity. If one of them is a bingo
//     and the rack has no blank, only the bingos count (never give up a
//     bingo without a blank to keep).
//  1. Standout: a move whose opponent average is at least 2.5 below every
//     other move's AND whose opponent bingo % is at least 2 below every
//     other's - play it wherever it is in the top 10. Two moves standing
//     out together: the one in the top 5 if the other is in the bottom 5,
//     otherwise the better defense figure.
//  2. Otherwise: the best defense figure (50% opp average + 50% bingo %)
//     among moves less than 10 equity behind the best.
//  3. When ahead, a move further behind also counts if the equity it gives
//     up is at most 1.5 x the opponent-average points it saves (versus the
//     best-equity move).
//
// With the bag empty she runs the endgame solver, as Winny does.
//
// "sid2" (2026-12-11) drops rule 2: rule 2 gave up equity for any defense
// edge however small (5.8 equity for 0.1 opp points in one game). Without a
// standout she plays Wally's move, unless she is ahead and rule 3's trade
// (equity given up <= 1.5 x opp average saved) finds something better.
//
// "sid3" (2026-12-11) adds a ratio rule in rule 2's place: a move also
// counts if its defense figure is better than Wally's move's by at least
// 2 x the equity it gives up (ZA over AZOTED: 8.0 better for 1.9). Of the
// moves that count, the best defense figure.

import (
	"math"
	"math/rand"
	"strconv"
	"strings"
	"time"

	"github.com/domino14/macondo/board"
	macondomove "github.com/domino14/macondo/move"
	"github.com/domino14/word-golib/kwg"
)

const (
	sid1Cands       = 10
	sid1StandoutPts = 2.5
	sid1StandoutBng = 2.0
	sid1MaxBehind   = 10.0
	sid1AheadRatio  = 1.5
)

// sid1Cand is what the rules look at for one move.
type sid1Cand struct {
	rank    int // 1-10 on Wally's list (before any bingo filter)
	equity  float64
	avg     float64 // opponent's average reply
	bingo   float64 // opponent's bingo %
	isBingo bool    // the move itself is a bingo (sid7)
}

// sid7 (2026-12-12) = sid6 plus limits on standouts: a standout (or the
// pick of a standout pair) may give up at most 12 equity, and may not pass
// up a bingo when Wally's move is one (OX 24 over CAREX 65, OLEIC 22 over
// COLLIEd 69, VENOMING 70 over REMOVING 87).
const sid7StandoutMax = 12.0

// sid8 (2026-12-12) = sid7 without the bingo condition: the 12-equity limit
// alone keeps COLLIEd over OLEIC (15.8 behind) and allows GNAW over
// WARGAmER (9.7 behind, keeping the blank).

func (c sid1Cand) figure() float64 { return 0.5*c.avg + 0.5*c.bingo }

// stands reports whether c beats every move in others (except skip) by the
// standout margins.
func (c sid1Cand) stands(others []sid1Cand, self, skip int) bool {
	for j, o := range others {
		if j == self || j == skip {
			continue
		}
		if c.avg > o.avg-sid1StandoutPts || c.bingo > o.bingo-sid1StandoutBng {
			return false
		}
	}
	return true
}

// sid1Choose returns the index of the move to play and which rule chose it.
// cands are in equity order, best first.
const sid3Ratio = 2.0

// sid4 (2026-12-11) = sid3 plus:
//   - Opening bingo (board empty, a bingo in the top 10): play a bingo.
//     Equity minus 6 for a vowel between two DLS (row 8 columns C/G/I/M
//     when across), minus 10 for an S on the star; the best of those, and
//     the best defense figure among ties (RiBBONS/ROBBiNS 8D/8G, game 1).
//   - Far behind late (80+ behind, under 30 in the bag): Wally's move
//     (BUTYRIC for 28 over CENTURY for 48 at -112, game 1).
//
// sidLevel: 1 for "sid1", 10 for "sid10" (each version adds to the last).
func sidLevel(algo string) int {
	if !strings.HasPrefix(algo, "sid") {
		return 0
	}
	n, err := strconv.Atoi(algo[3:])
	if err != nil {
		return 0
	}
	return n
}

// sid6 (2026-12-12) = sid5 plus "closed board, take points": with no
// standout, look at every move within 6 equity of Wally's move (not just
// the top 10); keep those with opponent bingo <= 6% and opponent average
// within 3 of the lowest of those; play the highest raw score. Game 19:
// VERDIN 28 over VIN 12, SURA 25 over a 5-point fish, TURD 29 over DOWED 12.
// Only when that outscores Wally's move.
const (
	sid6Window   = 6.0
	sid6MaxBingo = 6.0
	sid6AvgSlack = 3.0
	sid6MaxMoves = 30
	// sid9 (2026-12-12): the points move may not give the opponent more
	// than 1 point more on average than Wally's move does (DERE 23 at opp
	// 34.6 over RE 16 at opp 30.2, game 21: on a closed board the
	// opponent's average matters a lot).
	sid9AvgOverWally = 1.0
)

// sid6Points: the closed-board rule over full (equity order). ok is false
// when no move qualifies.
func sid6Points(gd *kwg.KWG, bd *board.GameBoard, full []champChoice, unseen []rune, bagLen int, cfg WinnyConfig, rng *rand.Rand) (winnyTurn, bool) {
	var wide []champChoice
	for _, c := range full {
		if c.total < full[0].total-sid6Window-1e-9 || len(wide) == sid6MaxMoves {
			break
		}
		wide = append(wide, c)
	}
	if len(wide) < 2 {
		return winnyTurn{}, false
	}
	stats := winnyDefense(gd, bd, wide, unseen, bagLen, cfg.Sims, rng)
	minAvg := math.Inf(1)
	for _, s := range stats {
		if s.BingoPct <= sid6MaxBingo {
			minAvg = math.Min(minAvg, s.AvgReply)
		}
	}
	pick := -1
	for i, s := range stats {
		stats[i].staticRank = i + 1
		stats[i].Defense = 0.5*s.AvgReply + 0.5*s.BingoPct
		stats[i].Value = -stats[i].Defense
		if s.BingoPct > sid6MaxBingo || s.AvgReply > minAvg+sid6AvgSlack {
			continue
		}
		if pick < 0 || s.choice.score > stats[pick].choice.score ||
			(s.choice.score == stats[pick].choice.score && stats[i].Defense < stats[pick].Defense) {
			pick = i
		}
	}
	// It takes points: never a move scoring less than Wally's (BIRO 14 over
	// TAHR 24 just because TAHR's 8% bingo left BIRO the only one under 6%).
	if pick < 0 || stats[pick].choice.score <= full[0].score {
		return winnyTurn{}, false
	}
	if sidLevel(cfg.Algo) >= 9 && stats[pick].AvgReply > stats[0].AvgReply+sid9AvgOverWally {
		// Try the next-best scorer that does respect it.
		pick = -1
		for i, s := range stats {
			if s.BingoPct > sid6MaxBingo || s.AvgReply > minAvg+sid6AvgSlack || s.AvgReply > stats[0].AvgReply+sid9AvgOverWally {
				continue
			}
			if pick < 0 || s.choice.score > stats[pick].choice.score ||
				(s.choice.score == stats[pick].choice.score && stats[i].Defense < stats[pick].Defense) {
				pick = i
			}
		}
		if pick < 0 || stats[pick].choice.score <= full[0].score {
			return winnyTurn{}, false
		}
	}
	turn := winnyTurn{how: "defense", rule: "closed board points", behind: full[0].total - stats[pick].choice.total}
	stats[0], stats[pick] = stats[pick], stats[0]
	turn.choice, turn.candidates = stats[0].choice, stats
	return turn, true
}

// sid10 (2026-12-12): far behind late (80+ down, under 30 in the bag), play
// Wilma's quick-sim pick - the best win chance over all 33 candidates -
// not Wally's move. Game 22: SOLO 26 (Wally's move) wins 0%, 13N LO 4
// (Wally's #26) about 30%. Also, with 14 or fewer unseen (bag 1-7), the
// win chance at any score.
const (
	sid10MinIter = 200
	sid10MaxIter = 500
)

func sid10WinChance(gd *kwg.KWG, bd *board.GameBoard, rack string, full []champChoice, unseen []rune, myScore, oppScore, bagLen int, wally champChoice, rule string) winnyTurn {
	root := &champRoot{gd: gd, bd: bd, rack: rack, unseen: unseen, myScore: myScore, oppScore: oppScore, plies: 2}
	if bagLen <= 14 {
		root.plies = -1
	}
	// A light sim: the point is to avoid moves like SOLO, not to split hairs.
	stats, _ := champRank(root, full, champConfig{candidates: champMaxCandidates, minIterations: sid10MinIter, maxIterations: sid10MaxIter, budget: 8 * time.Second})
	if len(stats) == 0 {
		return winnyTurn{choice: wally, how: "static", rule: "far behind late"}
	}
	return winnyTurn{choice: stats[0].choice, how: "static", rule: rule, behind: wally.total - stats[0].choice.total}
}

// sid5 (2026-12-12) = sid4 plus: on her first turn (after the opening
// bingo rule), the best exchange whenever it is within 10 of Wally's move.
const sid5ExchGap = 10.0

const (
	sid4VowelDLS = 6.0
	sid4StarS    = 10.0
)

// sid4OpeningPenalty: the opening-bingo penalties for move m.
func sid4OpeningPenalty(bd *board.GameBoard, m *macondomove.Move) float64 {
	row, col, vertical := m.CoordsAndVertical()
	vowel, starS := false, false
	for k, ml := range m.Tiles() {
		r, c := row, col+k
		if vertical {
			r, c = row+k, col
		}
		letter := ml.Unblank()
		if r == 7 && c == 7 && letter.UserVisible(alph, false) == "S" {
			starS = true
		}
		if !letter.IsVowel(ld) {
			continue
		}
		// The two squares beside it, across the play's direction.
		r1, c1, r2, c2 := r-1, c, r+1, c
		if vertical {
			r1, c1, r2, c2 = r, c-1, r, c+1
		}
		if r1 >= 0 && r2 < 15 && c1 >= 0 && c2 < 15 &&
			bd.GetBonus(r1, c1) == board.Bonus2LS && bd.GetBonus(r2, c2) == board.Bonus2LS {
			vowel = true
		}
	}
	p := 0.0
	if vowel {
		p += sid4VowelDLS
	}
	if starS {
		p += sid4StarS
	}
	return p
}

func sid1Choose(cands []sid1Cand, ahead bool) (int, string) { return sidChoose(cands, ahead, "sid1") }

// sidChoose: algo is "sid1", "sid2" or "sid3" (see the top of the file).
func sidChoose(cands []sid1Cand, ahead bool, algo string) (int, string) {
	rule2 := algo == "sid1"
	ratioOK := func(c sid1Cand) bool {
		return sidLevel(algo) >= 3 && cands[0].figure()-c.figure() >= sid3Ratio*(cands[0].equity-c.equity)
	}
	if len(cands) == 1 {
		return 0, "only"
	}
	better := func(a, b int) int { // lower figure, then higher equity
		fa, fb := cands[a].figure(), cands[b].figure()
		if fa < fb || (fa == fb && cands[a].equity > cands[b].equity) {
			return a
		}
		return b
	}
	// 1. A standout, or a standout pair.
	allowed := func(i int) bool {
		if sidLevel(algo) < 7 {
			return true
		}
		c := cands[i]
		within := cands[0].equity-c.equity <= sid7StandoutMax+1e-9
		if sidLevel(algo) == 7 {
			return within && !(cands[0].isBingo && !c.isBingo)
		}
		return within
	}
	for i, c := range cands {
		if c.stands(cands, i, -1) && allowed(i) {
			return i, "standout"
		}
	}
	// A pair needs a third move to stand out from (with only two moves,
	// both "stand out" - DISCHING for 66 over DISCING for 86, deal 13).
	for i := 0; i < len(cands) && len(cands) > 2; i++ {
		for k := i + 1; k < len(cands); k++ {
			if !cands[i].stands(cands, i, k) || !cands[k].stands(cands, k, i) {
				continue
			}
			ti, tk := cands[i].rank <= 5, cands[k].rank <= 5
			pick, why := better(i, k), "standout pair"
			switch {
			case ti && !tk:
				pick, why = i, "standout pair (top 5)"
			case tk && !ti:
				pick, why = k, "standout pair (top 5)"
			}
			if allowed(pick) {
				return pick, why
			}
		}
	}
	// 2 & 3. Best defense figure within reach.
	best := cands[0]
	pick := -1
	for i, c := range cands {
		behind := best.equity - c.equity
		ok := behind < sid1MaxBehind
		if !rule2 {
			ok = i == 0 || ratioOK(c)
		}
		if !ok && ahead {
			ok = behind <= sid1AheadRatio*(best.avg-c.avg)
		}
		if !ok {
			continue
		}
		if pick < 0 {
			pick = i
		} else {
			pick = better(pick, i)
		}
	}
	if ahead && best.equity-cands[pick].equity >= sid1MaxBehind {
		return pick, "ahead: sacrifice"
	}
	if !rule2 {
		if pick == 0 {
			return 0, "Wally's move"
		}
		if ratioOK(cands[pick]) {
			return pick, "ratio"
		}
		return pick, "ahead: trade"
	}
	return pick, "best defense"
}

func isBingo(c champChoice) bool {
	return c.kind == champPlay && len([]rune(usedTilesOf(c.m))) == 7
}

// winnyPickSid1 is winnyPick with Sid's rules (cfg.Algo == "sid1").
func winnyPickSid1(gd *kwg.KWG, bd *board.GameBoard, rack string, unseen []rune, myScore, oppScore, bagLen, scoreless int, cfg WinnyConfig, rng *rand.Rand) winnyTurn {
	if bagLen == 0 && !cfg.NoSolver {
		return winnyEndgame(gd, bd, rack, string(unseen), myScore, oppScore, scoreless)
	}
	all := champCandidates(gd, bd, rack, bagLen)
	if len(all) == 0 {
		return winnyTurn{choice: champChoice{kind: champPass, leave: sortLeaveString(rack)}, how: "static"}
	}
	full := all
	if len(all) > sid1Cands {
		all = all[:sid1Cands]
	}
	if sidLevel(cfg.Algo) >= 4 {
		// sid10: 14 or fewer unseen (bag 1-7), Wilma's win chance at any score.
		if sidLevel(cfg.Algo) >= 10 && bagLen >= 1 && bagLen <= 7 {
			return sid10WinChance(gd, bd, rack, full, unseen, myScore, oppScore, bagLen, all[0], "late: win chance")
		}
		if myScore-oppScore <= -80 && bagLen < 30 {
			if sidLevel(cfg.Algo) >= 10 && bagLen >= 1 {
				return sid10WinChance(gd, bd, rack, full, unseen, myScore, oppScore, bagLen, all[0], "far behind: win chance")
			}
			return winnyTurn{choice: all[0], how: "static", rule: "far behind late"}
		}
		if bd.IsEmpty() {
			if t, ok := sid4Opening(gd, bd, all, unseen, bagLen, cfg, rng); ok {
				return t
			}
		}
		// sid5: on her first turn, the best exchange if it is within
		// sid5ExchGap of Wally's move (exchange QOY over ONERY, game 9).
		if sidLevel(cfg.Algo) >= 5 && cfg.FirstTurn {
			for _, c := range full {
				if c.kind != champExchange {
					continue
				}
				if c.total >= all[0].total-sid5ExchGap {
					return winnyTurn{choice: c, how: "static", rule: "first-turn exchange", behind: all[0].total - c.total}
				}
				break // full is in equity order: the first exchange is the best
			}
		}
	}
	ranks := make([]int, 0, len(all))
	pool := make([]champChoice, 0, len(all))
	if !strings.ContainsRune(rack, '?') {
		for i, c := range all {
			if isBingo(c) {
				pool, ranks = append(pool, c), append(ranks, i+1)
			}
		}
	}
	if len(pool) == 0 {
		pool, ranks = all, ranks[:0]
		for i := range all {
			ranks = append(ranks, i+1)
		}
	}
	if len(pool) == 1 {
		return winnyTurn{choice: pool[0], how: "static", rule: "one option", behind: all[0].total - pool[0].total}
	}
	stats := winnyDefense(gd, bd, pool, unseen, bagLen, cfg.Sims, rng)
	cands := make([]sid1Cand, len(stats))
	for i, s := range stats {
		cands[i] = sid1Cand{rank: ranks[i], equity: s.choice.total, avg: s.AvgReply, bingo: s.BingoPct, isBingo: isBingo(s.choice)}
		stats[i].staticRank = ranks[i]
		stats[i].Defense = cands[i].figure()
		stats[i].Value = -stats[i].Defense
	}
	pick, rule := sidChoose(cands, myScore > oppScore, cfg.Algo)
	if sidLevel(cfg.Algo) >= 6 && len(pool) == len(all) && !strings.HasPrefix(rule, "standout") {
		if t, ok := sid6Points(gd, bd, full, unseen, bagLen, cfg, rng); ok {
			return t
		}
	}
	turn := winnyTurn{how: "defense", rule: rule, behind: all[0].total - cands[pick].equity}
	if ranks[0] == 1 { // Wally's move was simmed too
		turn.saved = cands[0].avg - cands[pick].avg
	}
	if len(pool) < len(all) {
		turn.rule = "bingos only, " + rule
	}
	// The chosen move first (callers read candidates[0] as the pick).
	stats[0], stats[pick] = stats[pick], stats[0]
	turn.choice, turn.candidates = stats[0].choice, stats
	return turn
}

// sid4Opening: the opening-bingo rule; ok is false with no bingo in the list.
func sid4Opening(gd *kwg.KWG, bd *board.GameBoard, all []champChoice, unseen []rune, bagLen int, cfg WinnyConfig, rng *rand.Rand) (winnyTurn, bool) {
	best := math.Inf(-1)
	adj := make([]float64, len(all))
	for i, c := range all {
		adj[i] = math.Inf(-1)
		if isBingo(c) {
			adj[i] = c.total - sid4OpeningPenalty(bd, c.m)
			best = math.Max(best, adj[i])
		}
	}
	if math.IsInf(best, -1) {
		return winnyTurn{}, false
	}
	var tied []champChoice
	var ranks []int
	for i, c := range all {
		if adj[i] >= best-0.01 {
			tied, ranks = append(tied, c), append(ranks, i+1)
		}
	}
	turn := winnyTurn{how: "static", rule: "opening bingo", behind: all[0].total - tied[0].total}
	if len(tied) == 1 {
		turn.choice = tied[0]
		return turn, true
	}
	stats := winnyDefense(gd, bd, tied, unseen, bagLen, cfg.Sims, rng)
	pick := 0
	for i := range stats {
		stats[i].staticRank = ranks[i]
		stats[i].Defense = 0.5*stats[i].AvgReply + 0.5*stats[i].BingoPct
		stats[i].Value = -stats[i].Defense
		if stats[i].Defense < stats[pick].Defense {
			pick = i
		}
	}
	stats[0], stats[pick] = stats[pick], stats[0]
	turn.how, turn.choice, turn.candidates = "defense", stats[0].choice, stats
	turn.behind = all[0].total - stats[0].choice.total
	return turn, true
}
