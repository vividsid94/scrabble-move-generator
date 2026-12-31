package main

// Full-game simulator for any matchup of "static" bots - ones that pick a
// fixed rank from a score+leaveValue-ranked candidate list every turn.
// Theo is just rank 1; "Nth static" is any other rank 1-15 the app's UI
// offers. Additive to main-for-scrabble.go: reuses its package-level
// alph/ld and resolveLexicon/lexica (gd itself is request-scoped, not a
// package global - see resolveLexicon's own comment), its DetailedMove/
// MoveTile types, and its toDetailedMove/drawRandomTiles/
// removeRackFromPool helpers rather than duplicating them.
// generateMovesHandler and bulkMoveGenHandler now use this same
// score+leaveValue infrastructure too (getLeaveValue/sortLeaveString/
// allExchangeCandidates below), so this file is no longer the only place
// leave-aware ranking happens - it remains the only one that plays full games.
//
// Ranking is by score + leaveValue, where leaveValue comes from a static,
// context-free lookup table keyed by the sorted leave string (leaves.json,
// embedded below). That table - not whatever internal equity Macondo's own
// GenAll ordering might use - is what decides every move here, so rank 1
// matches the app's existing Theo bot rather than some other
// Macondo-internal notion of "best."
//
// Note: getTopMoves.js (the JS equivalent of this endpoint) discards the Go
// service's own Move.Leave() string and recomputes the leave itself from the
// known rack minus used tiles instead of trusting that formatting. This file
// does the same for the same reason - safer to derive it from data we
// already trust (the rack string, the DetailedMove tiles) than from a
// Macondo-formatted string whose blank/casing convention hasn't been
// independently verified.

import (
	_ "embed"
	"encoding/json"
	"math/rand"
	"net/http"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
	macondomove "github.com/domino14/macondo/move"
	"github.com/domino14/macondo/movegen"
	"github.com/domino14/word-golib/kwg"
	"github.com/domino14/word-golib/tilemapping"
)

// rackSizeFor: how many tiles a bot's rack holds - 7, or a Short-handed
// drawback's Value.
func rackSizeFor(bot BotConfig) int {
	if bot.DrawbackID != nil {
		if def, ok := drawbackByID[*bot.DrawbackID]; ok && def.Rule.Type == "shortHanded" {
			return int(def.Rule.Value)
		}
	}
	return 7
}

// reachableSquares is every square some word play in moves (generated on
// bd) puts a new tile on - I'll Take That's "what can this rack reach".
func reachableSquares(moves []*macondomove.Move, bd *board.GameBoard, alph *tilemapping.TileMapping) map[rcPos]bool {
	squares := map[rcPos]bool{}
	for _, m := range moves {
		if !strings.Contains(m.String(), "play word:") {
			continue
		}
		for _, t := range toDetailedMove(m, bd, alph).Tiles {
			if t.IsNew {
				squares[rcPos{t.Row, t.Col}] = true
			}
		}
	}
	return squares
}

//go:embed leaves.json
var leavesJSONData []byte

var leaveValues map[string]float64

func init() {
	if err := json.Unmarshal(leavesJSONData, &leaveValues); err != nil {
		// Fail loudly at startup rather than silently scoring every leave as
		// 0 - a botched leave table would make every simulated game's move
		// choices wrong in a way that's easy to miss otherwise.
		panic("simulate.go: failed to parse embedded leaves.json: " + err.Error())
	}
}

const standardTilePool = "AAAAAAAAABBCCDDDDEEEEEEEEEEEEFFGGGHHIIIIIIIIIJKLLLLMMNNNNNNOOOOOOOOPPQRRRRRRSSSSTTTTTTUUUUVVWWXYYZ??"

// Standard Scrabble letter values, used only for the end-of-game remaining-
// tile score adjustment - same table as sandboxGameFunctions.js's
// TILE_VALUES on the JS side.
var letterPointValues = map[rune]int{
	'A': 1, 'E': 1, 'I': 1, 'O': 1, 'U': 1, 'L': 1, 'N': 1, 'S': 1, 'T': 1, 'R': 1,
	'D': 2, 'G': 2,
	'B': 3, 'C': 3, 'M': 3, 'P': 3,
	'F': 4, 'H': 4, 'V': 4, 'W': 4, 'Y': 4,
	'K': 5,
	'J': 8, 'X': 8,
	'Q': 10, 'Z': 10,
}

func rackPointValue(rack string) int {
	total := 0
	for _, c := range rack {
		if c == '?' {
			continue
		}
		total += letterPointValues[c]
	}
	return total
}

func getLeaveValue(leave string) float64 {
	if v, ok := leaveValues[leave]; ok {
		return v
	}
	return 0
}

// sortLeaveString mirrors the JS app's `rack.sort().join('')` convention:
// plain code-point ordering, so '?' (blank) sorts before letters, matching
// leaves.json's key format (e.g. "?A").
func sortLeaveString(s string) string {
	runes := []rune(s)
	sort.Slice(runes, func(i, j int) bool { return runes[i] < runes[j] })
	return string(runes)
}

// vowelRunes classifies A/E/I/O/U as vowels for vowelCount/consonantCount
// rules - Y is deliberately excluded (treated as a consonant), matching
// common Scrabble rack-balance convention rather than linguistic rules.
var vowelRunes = map[rune]bool{'A': true, 'E': true, 'I': true, 'O': true, 'U': true}

func countRune(leave string, target rune) int {
	n := 0
	for _, c := range leave {
		if c == target {
			n++
		}
	}
	return n
}

func countVowels(leave string) int {
	n := 0
	for _, c := range leave {
		if vowelRunes[c] {
			n++
		}
	}
	return n
}

func countConsonants(leave string) int {
	n := 0
	for _, c := range leave {
		if c != '?' && !vowelRunes[c] {
			n++
		}
	}
	return n
}

// compareCount applies a rule's comparator ("gte" is the default when
// unset, plus "lte" and "eq") against an actual count and threshold.
func compareCount(actual int, comparator string, threshold int) bool {
	switch comparator {
	case "lte":
		return actual <= threshold
	case "eq":
		return actual == threshold
	default:
		return actual >= threshold
	}
}

// LeaveRule is one adjustment applied to a leave's base leaves.json value
// before ranking candidates - this is what lets a bot be more than just a
// fixed rank off the standard list: two bots at the same rank with
// different rules genuinely rank candidates differently. Bonus is a flat
// addition (negative for a penalty); Multiplier scales the running total
// at the point the rule appears, so a bot can combine several bonus rules
// and/or stack multiple multipliers for a compounding effect.
//
// Type determines which other fields apply:
//   - "containsLetter": Letter present anywhere in the leave -> Bonus
//   - "containsAny": any letter in Letters present -> Bonus
//   - "containsAll": every letter in Letters present -> Bonus
//   - "containsCount": count of Letter compared (Comparator) to Count -> Bonus
//   - "vowelCount": count of vowels (AEIOU) compared to Count -> Bonus
//   - "consonantCount": count of consonants (excludes '?') compared to Count -> Bonus
//   - "hasBlank": leave contains '?' -> Bonus
//   - "lengthEquals": leave length == Count -> Bonus
//   - "multiplier": scales the running total by Multiplier
type LeaveRule struct {
	Type       string  `json:"type"`
	Letter     string  `json:"letter,omitempty"`     // single letter, for containsLetter/containsCount
	Letters    string  `json:"letters,omitempty"`    // set of letters, for containsAny/containsAll
	Comparator string  `json:"comparator,omitempty"` // "gte" (default), "lte", "eq"
	Count      int     `json:"count,omitempty"`
	Bonus      float64 `json:"bonus,omitempty"`
	Multiplier float64 `json:"multiplier,omitempty"`
}

// applyLeaveRules starts from the base leaves.json value for `leave` and
// applies each rule in order.
func applyLeaveRules(leave string, rules []LeaveRule) float64 {
	value := getLeaveValue(leave)

	for _, rule := range rules {
		switch rule.Type {
		case "containsLetter":
			if rule.Letter != "" && countRune(leave, []rune(rule.Letter)[0]) > 0 {
				value += rule.Bonus
			}
		case "containsAny":
			for _, l := range rule.Letters {
				if countRune(leave, l) > 0 {
					value += rule.Bonus
					break
				}
			}
		case "containsAll":
			if rule.Letters == "" {
				break
			}
			all := true
			for _, l := range rule.Letters {
				if countRune(leave, l) == 0 {
					all = false
					break
				}
			}
			if all {
				value += rule.Bonus
			}
		case "containsCount":
			if rule.Letter != "" && compareCount(countRune(leave, []rune(rule.Letter)[0]), rule.Comparator, rule.Count) {
				value += rule.Bonus
			}
		case "vowelCount":
			if compareCount(countVowels(leave), rule.Comparator, rule.Count) {
				value += rule.Bonus
			}
		case "consonantCount":
			if compareCount(countConsonants(leave), rule.Comparator, rule.Count) {
				value += rule.Bonus
			}
		case "hasBlank":
			if countRune(leave, '?') > 0 {
				value += rule.Bonus
			}
		case "lengthEquals":
			if len([]rune(leave)) == rule.Count {
				value += rule.Bonus
			}
		case "multiplier":
			if rule.Multiplier != 0 {
				value *= rule.Multiplier
			}
		}
	}

	return value
}

// BotConfig is one player's simulate-series configuration: a rank into the
// leave-value-ranked candidate list (1 = Theo/best; N = "Nth static"), plus
// an optional list of rules that adjust each leave's value before ranking.
type BotConfig struct {
	Rank       int         `json:"rank,omitempty"`
	LeaveRules []LeaveRule `json:"leaveRules,omitempty"`
	// BingoAversion, if set, makes this bot (comedically) reluctant to
	// play bingos - see BingoAversionRule. Filters the candidate pool
	// before ranking.
	BingoAversion *BingoAversionRule `json:"bingoAversion,omitempty"`
	// DrawbackID, if set, looks up a DrawbackDef from drawbacks.go's
	// registry (see that file) and filters the candidate pool by its rule
	// before ranking - same insertion point as BingoAversion, and like it,
	// exchanges are always left alone. An ID with no matching registry
	// entry is silently ignored (evaluateDrawback's own default case is
	// the same "don't touch anything" no-op), so a caller referencing a
	// not-yet-implemented drawback ID degrades to no drawback rather than
	// erroring.
	DrawbackID *int `json:"drawbackId,omitempty"`
	// SpecialSelection, if set to "longestWord" or "mostTiles", overrides
	// every other selection mechanism entirely - see
	// pickLongestOrMostTilesCandidate. Takes absolute precedence: Rank,
	// LeaveRules, and BingoAversion are all ignored when this is set
	// (checked first in simulateOneGame's turn loop, and BingoAversion's
	// pool filtering is skipped outright) - deliberately no conjunction
	// with any other mode, so there's nothing to reconcile between "play
	// the longest word" and e.g. "but also avoid bingos."
	SpecialSelection string `json:"specialSelection,omitempty"` // "" | "longestWord" | "mostTiles"
	// RulesBot, if set, makes this bot 90s Wally: rank 1 plus hand-written
	// rules (nineties_wally_for_rules_bot.go). An empty object is 90s Wally
	// with every rule at its locked settings. Ignored under SpecialSelection.
	RulesBot *RulesBotConfig `json:"rulesBot,omitempty"`
}

// BingoAversionRule excludes bingo candidates (word plays using all 7 rack
// tiles) from a bot's candidate pool before ranking, via two independent,
// composable mechanisms:
//
//   - Probability (0-1): a per-turn coin flip - this fraction of the time,
//     ALL bingo candidates get excluded together. Checked once per turn
//     (not once per bingo candidate), so a partial value reads as "how
//     often does she chicken out," not "which specific bingo does she
//     skip." 0 or omitted means this mechanism never triggers - callers
//     must send 1 explicitly for "always never bingo," there's no
//     "presence implies always" default anymore now that this field can
//     be used independently of MaxProbabilityRank.
//   - MaxProbabilityRank: deterministically excludes any INDIVIDUAL bingo
//     candidate whose word - if exactly 7 or 8 letters - ranks worse
//     (numerically higher, less probable) than this cutoff in its own
//     length's NWL23 probability-order list (see bingoprobability.go;
//     rank 1 = most probable). A 9+ letter bingo (formed by hooking onto
//     board tiles) or a word simply absent from these lists is never
//     excluded by this - only Probability can filter those. 0 or omitted
//     disables this mechanism.
//
// Both apply every turn a bingo is on offer, in order: MaxProbabilityRank
// first (per-candidate), then Probability's coin flip on whatever bingo
// candidates remain (per-turn, all-or-nothing) - e.g. "she doesn't know
// sufficiently obscure words at all, and even for ones she knows,
// sometimes chickens out anyway."
type BingoAversionRule struct {
	Probability        float64 `json:"probability,omitempty"`
	MaxProbabilityRank int     `json:"maxProbabilityRank,omitempty"`
}

// pickLongestOrMostTilesCandidate implements the "Longest word" / "Most
// tiles played" Speedy override modes: a pure static tiebreak chain, no
// leave-value ranking and no simulation. mode "mostTiles" ranks by count of
// new (rack) tiles placed; anything else ranks by the resulting word's
// letter count (which can exceed 7 via a hook - a different thing than
// tiles placed from the rack). Either way, ties break by score, then by
// plain leaves.json leave value (deliberately getLeaveValue directly, never
// applyLeaveRules - these modes ignore LeaveRules entirely, not just
// de-prioritize them), then randomly among whatever's still tied.
// Exchanges are never considered (0 length, 0 tiles placed, so they could
// never win this comparison anyway) - if there's no legal word play at
// all, this returns nil, the same "pass" fallback every other selection
// mode uses.
func pickLongestOrMostTilesCandidate(candidates []scoredCandidate, mode string) *scoredCandidate {
	var wordPlays []scoredCandidate
	for _, c := range candidates {
		if !c.isExchange {
			wordPlays = append(wordPlays, c)
		}
	}
	if len(wordPlays) == 0 {
		return nil
	}

	metric := func(c *scoredCandidate) int {
		if mode == "mostTiles" {
			n := 0
			for _, t := range c.detailed.Tiles {
				if t.IsNew {
					n++
				}
			}
			return n
		}
		return len([]rune(c.detailed.Word))
	}

	sort.SliceStable(wordPlays, func(i, j int) bool {
		if mi, mj := metric(&wordPlays[i]), metric(&wordPlays[j]); mi != mj {
			return mi > mj
		}
		if wordPlays[i].detailed.Score != wordPlays[j].detailed.Score {
			return wordPlays[i].detailed.Score > wordPlays[j].detailed.Score
		}
		return getLeaveValue(wordPlays[i].leave) > getLeaveValue(wordPlays[j].leave)
	})

	// Ties are contiguous at the front after that stable descending sort -
	// collect every candidate matching the top of the sort on all three
	// criteria, then break the final tie randomly rather than silently
	// taking GenAll's arbitrary internal ordering.
	best := wordPlays[0]
	bestMetric, bestScore, bestLeave := metric(&best), best.detailed.Score, getLeaveValue(best.leave)
	tied := []scoredCandidate{best}
	for i := 1; i < len(wordPlays); i++ {
		c := wordPlays[i]
		if metric(&c) != bestMetric || c.detailed.Score != bestScore || getLeaveValue(c.leave) != bestLeave {
			break
		}
		tied = append(tied, c)
	}
	chosen := tied[rand.Intn(len(tied))]
	return &chosen
}

// allExchangeCandidates enumerates every non-empty subset of rack (up to
// 2^7-1 for a full rack) as its own ranked candidate, valued by the leave it
// would leave behind - mirrors sandboxBotFunctions.js's
// generateExchangeCombinations + calculateExchangeLeave, just done as a
// bitmask scan instead of recursive backtracking. Unlike the single-best
// version this replaced, this returns every candidate so "Nth static" has a
// full combined (word plays + exchanges) list to rank into.
func allExchangeCandidates(rack string) []scoredCandidate {
	tiles := []rune(rack)
	n := len(tiles)
	if n == 0 {
		return nil
	}

	candidates := make([]scoredCandidate, 0, (1<<uint(n))-1)
	// Tiles are picked by position, so a rack with repeated letters would
	// produce the same exchange more than once (the first I vs the second
	// I). The leave identifies an exchange exactly, so keep one per leave.
	seenLeaves := make(map[string]bool)
	for mask := 1; mask < (1 << uint(n)); mask++ {
		var toExchange []rune
		var remaining []rune
		for i := 0; i < n; i++ {
			if mask&(1<<uint(i)) != 0 {
				toExchange = append(toExchange, tiles[i])
			} else {
				remaining = append(remaining, tiles[i])
			}
		}
		leave := sortLeaveString(string(remaining))
		if seenLeaves[leave] {
			continue
		}
		seenLeaves[leave] = true
		candidates = append(candidates, scoredCandidate{
			isExchange:    true,
			exchangeTiles: string(toExchange),
			leave:         leave,
			total:         getLeaveValue(leave),
		})
	}
	return candidates
}

type SimTurn struct {
	Player         int        `json:"player"` // 1 or 2
	Type           string     `json:"type"`   // "play" | "exchange" | "pass"
	Word           string     `json:"word,omitempty"`
	Score          int        `json:"score"`
	Position       string     `json:"position,omitempty"`
	Direction      string     `json:"direction,omitempty"`
	Tiles          []MoveTile `json:"tiles,omitempty"`
	RackBefore     string     `json:"rackBefore"`
	TilesExchanged string     `json:"tilesExchanged,omitempty"`
	RunningTotal   int        `json:"runningTotal"`
	// WordStarts (plays only): the first letter of every word the play
	// formed, cross-words included - Alphabet Soup's memory.
	WordStarts []string `json:"wordStarts,omitempty"`

	// Only set when this player's bot has LeaveRules AND they actually
	// changed the outcome this turn - i.e. re-ranking this exact same
	// candidate list (same board, same rack, no RNG involved) by the plain
	// no-rule leave value would have picked something else. Lets the
	// frontend show which specific plays a custom rule actually affected,
	// vs. turns where it happened to agree with the plain baseline anyway.
	RuleImpacted           bool   `json:"ruleImpacted,omitempty"`
	BaselineType           string `json:"baselineType,omitempty"` // "play" | "exchange"
	BaselineWord           string `json:"baselineWord,omitempty"`
	BaselineScore          int    `json:"baselineScore,omitempty"`
	BaselineTilesExchanged string `json:"baselineTilesExchanged,omitempty"`

	// Same idea as RuleImpacted/Baseline* above, but for BingoAversion: only
	// set when this player's bot has it configured AND it actually removed
	// what would otherwise have been played this turn - i.e. re-running the
	// same selection over the candidate list from BEFORE bingo filtering
	// would have picked something else (almost always a bingo that got
	// excluded).
	BingoAversionImpacted         bool   `json:"bingoAversionImpacted,omitempty"`
	WithoutAversionType           string `json:"withoutAversionType,omitempty"` // "play" | "exchange"
	WithoutAversionWord           string `json:"withoutAversionWord,omitempty"`
	WithoutAversionScore          int    `json:"withoutAversionScore,omitempty"`
	WithoutAversionTilesExchanged string `json:"withoutAversionTilesExchanged,omitempty"`

	// Same idea again, for a Drawback (see drawbacks.go): only set when
	// this player's bot has one active AND it actually changed what got
	// played this turn - i.e. re-running the same rank-based selection
	// over the candidate list from BEFORE the drawback filtered it would
	// have picked something else.
	DrawbackImpacted         bool   `json:"drawbackImpacted,omitempty"`
	WithoutDrawbackType      string `json:"withoutDrawbackType,omitempty"` // "play" | "exchange"
	WithoutDrawbackWord      string `json:"withoutDrawbackWord,omitempty"`
	WithoutDrawbackScore     int    `json:"withoutDrawbackScore,omitempty"`
	WithoutDrawbackExchanged string `json:"withoutDrawbackTilesExchanged,omitempty"`

	// DrawbackActive is true whenever this player had a drawback active
	// this turn at all - independent of DrawbackImpacted (which only
	// answers "did it change the pick") and DrawbackDebug (which is empty
	// for every drawback except Quota). Lets the frontend show every turn
	// worth checking a drawback's own rule against.
	DrawbackActive bool `json:"drawbackActive,omitempty"`
	// DrawbackDebug is a short, human-readable note for whichever active
	// drawback has per-turn state that's otherwise unobservable from the
	// rest of this struct - today, just Quota's own 2 rolled numbers (see
	// filterCandidatesByDrawback's own comment). Empty for every other
	// drawback, and for every turn with no drawback active at all.
	DrawbackDebug string `json:"drawbackDebug,omitempty"`
	// GiftBonus: the part of Score that came from the opponent's Divine Gift.
	GiftBonus int `json:"giftBonus,omitempty"`
	// PoolAfterMove is however many tiles are left in the bag once this
	// turn's own move AND its replacement draw are both done - always
	// populated (not gated on any drawback), so a pool-parity-style rule
	// (Even Steven, #40) can be checked against the real number directly,
	// same motivation as DrawbackDebug above.
	PoolAfterMove int `json:"poolAfterMove"`
	// EightLetterOpennessAfter: the board's 8-letter openness after this move (board openness,
	// board_openness_for_rules_bot.go).
	EightLetterOpennessAfter float64 `json:"eightLetterOpennessAfter"`
	// SevenLetterOpennessAfter: the board's 7-letter openness after this move
	// (seven_letter_lanes_for_rules_bot.go).
	SevenLetterOpennessAfter float64 `json:"sevenLetterOpennessAfter"`
	// HotspotLoadAfter: the board's hotspot load after this move
	// (hotspots_for_rules_bot.go).
	HotspotLoadAfter float64 `json:"hotspotLoadAfter"`
	// RulesBotDebug: what a 90s Wally rule changed this turn (empty when it
	// played Wally's top move).
	RulesBotDebug string `json:"rulesBotDebug,omitempty"`
	// RulesBotSwitch: both moves, when a 90s Wally rule changed the pick.
	RulesBotSwitch *RulesBotSwitch `json:"rulesBotSwitch,omitempty"`
}

type SimGameResult struct {
	Turns            []SimTurn `json:"turns"`
	Player1Score     int       `json:"player1Score"`
	Player2Score     int       `json:"player2Score"`
	Winner           int       `json:"winner"` // 0 = tie, 1, or 2
	EndReason        string    `json:"endReason"`
	Player1FinalRack string    `json:"player1FinalRack"`
	Player2FinalRack string    `json:"player2FinalRack"`
	FinalPool        string    `json:"finalPool"`
	// Set when a lose-condition drawback ended the game (EndReason
	// "drawbackLoss"): who lost and why. The loser is scored 0; the winner
	// keeps their score at that moment.
	LossPlayer int    `json:"lossPlayer,omitempty"`
	LossReason string `json:"lossReason,omitempty"`
	// Minefield zones in play this game (one per holder).
	ClaustroZones []claustroZone `json:"claustroZones,omitempty"`
}

type SimulateSeriesRequest struct {
	Games       int        `json:"games,omitempty"`
	Player1Rank int        `json:"player1Rank,omitempty"` // legacy: rank-only, no rules. Ignored if Player1Bot is set.
	Player2Rank int        `json:"player2Rank,omitempty"`
	Player1Bot  *BotConfig `json:"player1Bot,omitempty"` // rank + optional leave rules; takes precedence over Player1Rank
	Player2Bot  *BotConfig `json:"player2Bot,omitempty"`
	Lexicon     string     `json:"lexicon,omitempty"`
}

type SimulateSeriesResponse struct {
	Games   []SimGameResult `json:"games"`
	Lexicon string          `json:"lexicon,omitempty"`
}

// scoredCandidate is one ranked option for a turn - either a word play
// (isExchange false, move/detailed set) or an exchange (isExchange true,
// exchangeTiles set). Combining both kinds into one ranked list is what
// makes "Nth static" well-defined: it's the Nth-best option overall,
// matching how the original JS Intermediate bot picked from a single
// word-plays+exchanges list sorted by totalValue.
type scoredCandidate struct {
	isExchange    bool
	move          *macondomove.Move
	detailed      *DetailedMove
	exchangeTiles string
	leave         string
	total         float64
	// baselineTotal is the same candidate's score/leave value with NO
	// custom LeaveRules applied - i.e. applyLeaveRules(leave, nil), which
	// is just the plain leaves.json lookup. Always populated (cheap to
	// compute alongside total) so a second ranking pass can determine what
	// a rule-free bot at the same rank would have picked from this exact
	// same candidate list, without re-simulating anything.
	baselineTotal float64
	// isBingo is true for a word play that used all 7 of the tiles in the
	// rack it was generated from - always false for exchanges. Used by
	// BingoAversionRule to filter the candidate pool before ranking.
	isBingo bool
}

// sameCandidate reports whether two candidates represent the same actual
// move - used to tell whether a custom leave rule actually changed this
// turn's outcome, not just its score.
func sameCandidate(a, b *scoredCandidate) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.isExchange != b.isExchange {
		return false
	}
	if a.isExchange {
		return a.exchangeTiles == b.exchangeTiles
	}
	return a.detailed.Word == b.detailed.Word &&
		a.detailed.StartPosition == b.detailed.StartPosition &&
		a.detailed.Direction == b.detailed.Direction
}

// simulateOneGame plays one complete game start to finish between two bots
// (player1Bot/player2Bot) and returns its full turn-by-turn history plus
// final scoring. Every move decision builds the full candidate list (word
// plays + exchanges), scored by score+leaveValue (rather than trusting
// whatever order GenAll returns moves in). A "static" bot (Theo = rank 1,
// or a user-chosen Nth rank) just indexes into that list sorted by total,
// which its own LeaveRules adjust (via applyLeaveRules) - so two static
// bots at the same rank can genuinely play differently.
func simulateOneGame(gd *kwg.KWG, player1Bot, player2Bot BotConfig) SimGameResult {
	bd := board.MakeBoard(board.CrosswordGameBoard)
	cross_set.GenAllCrossSets(bd, gd, ld)
	bd.UpdateAllAnchors()

	pool := standardTilePool
	rack1 := drawRandomTiles(pool, rackSizeFor(player1Bot))
	pool = removeRackFromPool(pool, rack1)
	rack2 := drawRandomTiles(pool, rackSizeFor(player2Bot))
	pool = removeRackFromPool(pool, rack2)
	// Demotion / Unusual: each player's rack tiles that changed letter
	// (Unusual starts on the opening deal).
	changedTiles := map[int][]ChangedTile{}
	// Regicide / Decay / Goose Egg: what tiles are worth to whom.
	tileVals := newSimValues()
	if rule, value := letterRule(player1Bot); rule == "unusualVowels" {
		rack1, changedTiles[1] = letterChanges(rule, value, "", rack1, nil)
	}
	if rule, value := letterRule(player2Bot); rule == "unusualVowels" {
		rack2, changedTiles[2] = letterChanges(rule, value, "", rack2, nil)
	}

	score1, score2 := 0, 0
	consecutiveScoreless := 0
	currentPlayer := 1
	if rand.Float64() < 0.5 {
		currentPlayer = 2
	}

	var turns []SimTurn
	// The board as it was before the most recent play (I'll Take That
	// compares what a rack could reach then and now).
	var boardBeforeLastPlay *board.GameBoard
	// Devil On Your Shoulder: each holder's turns left until they must obey
	// (0 = this turn), set from the rule's cycle on first use. Same count as
	// whiffers-api's devilTurnsLeft: -1 a play, +cycle for obeying.
	devilLeft := map[int]int{}
	devilCycle := 4
	endReason := ""
	lossPlayer, lossReason := 0, ""

	// Minefield (claustroZones below): each holder's 3x3 zone, rolled once
	// per game. The holder loses when either player places a tile inside.
	// Blast Door: each holder's marked squares, rolled once per game.
	markedSquares := map[int][][2]int{}
	for i, bot := range []BotConfig{player1Bot, player2Bot} {
		if bot.DrawbackID != nil {
			if def, ok := drawbackByID[*bot.DrawbackID]; ok && def.Rule.Type == "uncoveredMarkedPenalty" {
				markedSquares[i+1] = rollMarkedSquares(def.Rule.N)
			}
		}
	}
	// Scorched Earth's marked squares and Demolition Derby's bombs, per
	// holder (drawbacks_jan.go).
	burned := map[int]map[int]bool{1: {}, 2: {}}
	bombs := map[int]map[int]bool{1: {}, 2: {}}
	var claustroZones []claustroZone
	for i, bot := range []BotConfig{player1Bot, player2Bot} {
		if bot.DrawbackID != nil {
			if def, ok := drawbackByID[*bot.DrawbackID]; ok && def.Rule.Type == "loseIfPlayInZone" {
				claustroZones = append(claustroZones, rollClaustroZone(i+1))
			}
		}
	}

	for {
		currentRack := rack1
		currentBot := player1Bot
		if currentPlayer == 2 {
			currentRack = rack2
			currentBot = player2Bot
		}
		poolSizeAtTurnStart := len(pool)
		tileVals.startTurn(currentPlayer, currentRack, currentBot)
		// This turn's devil suggestion (Devil On Your Shoulder holders only).
		var devilThisTurn *scoredCandidate

		rack := tilemapping.RackFromString(currentRack, alph)
		generator := movegen.NewGordonGenerator(gd, bd, ld)
		rawMoves := generator.GenAll(rack, false)

		// Word-play candidates first, exchange candidates after - order
		// matters for the stable sort below (see comment there).
		var candidates []scoredCandidate
		for _, m := range rawMoves {
			if !strings.Contains(m.String(), "play word:") {
				continue
			}
			detailed := toDetailedMove(m, bd, alph)

			var used []string
			for _, t := range detailed.Tiles {
				if t.IsNew {
					if t.IsBlank {
						used = append(used, "?")
					} else {
						used = append(used, t.Letter)
					}
				}
			}
			leave := sortLeaveString(removeRackFromPool(currentRack, strings.Join(used, "")))
			baseLeaveValue := getLeaveValue(leave)
			total := float64(detailed.Score) + applyLeaveRules(leave, currentBot.LeaveRules)
			baselineTotal := float64(detailed.Score) + baseLeaveValue
			if len(pool) == 0 {
				// Bag empty: every bot ranks by Quackle's empty-bag equity, no
				// leaves or leave rules (empty_bag_equity.go). The opponent's
				// rack is known exactly here.
				opponentRack := rack2
				if currentPlayer == 2 {
					opponentRack = rack1
				}
				total = emptyBagEquity(detailed.Score, leave, rackPointValue(opponentRack))
				baselineTotal = total
			}

			candidates = append(candidates, scoredCandidate{
				move: m, detailed: detailed, leave: leave, total: total, baselineTotal: baselineTotal,
				isBingo: len(used) == 7,
			})
		}

		canExchange := len(pool) >= 7
		if canExchange {
			// allExchangeCandidates scores against the plain leaves.json table
			// (it's shared with endpoints that have no concept of per-bot
			// rules) - that plain value IS the baseline, so stash it before
			// overwriting total with this bot's rule-adjusted value.
			for _, ex := range allExchangeCandidates(currentRack) {
				ex.baselineTotal = ex.total
				ex.total = applyLeaveRules(ex.leave, currentBot.LeaveRules)
				candidates = append(candidates, ex)
			}
		}

		// Snapshot the pool before bingo-filtering, purely so the
		// BingoAversionImpacted comparison below (rank-based bots only) can
		// later ask "what would this bot have picked with no aversion at
		// all" - cheap to copy, skipped entirely when it'd never be used.
		var unfilteredForBingoCompare []scoredCandidate
		if currentBot.SpecialSelection == "" && currentBot.BingoAversion != nil {
			unfilteredForBingoCompare = make([]scoredCandidate, len(candidates))
			copy(unfilteredForBingoCompare, candidates)
		}

		// Bingo aversion filters the pool before anything else sees it, so
		// the rank-based total sort below is already working from the
		// reduced list - no special-casing needed downstream. Skipped
		// entirely under SpecialSelection - those modes exist to actively
		// seek out bingos, the opposite of what aversion is for, so
		// there's no conjunction to reconcile between the two.
		if ba := currentBot.BingoAversion; ba != nil && currentBot.SpecialSelection == "" {
			// Per-candidate: deterministically drop any individual bingo
			// whose word isn't well-known enough. Words with no rank at
			// all (9+ letters via a hook, or absent from the NWL23 lists)
			// are never excluded here - they're simply not restricted by
			// this mechanism.
			if ba.MaxProbabilityRank > 0 {
				withinKnownRank := make([]scoredCandidate, 0, len(candidates))
				for _, c := range candidates {
					if c.isBingo {
						if rank, ok := bingoProbabilityRank[c.detailed.Word]; ok && rank > ba.MaxProbabilityRank {
							continue // too obscure - drop this one candidate
						}
					}
					withinKnownRank = append(withinKnownRank, c)
				}
				candidates = withinKnownRank
			}

			// Per-turn: a coin flip that, when it lands, excludes every
			// remaining bingo candidate together - layered on top of
			// whatever the rank filter above already left her.
			if ba.Probability > 0 && rand.Float64() < ba.Probability {
				withoutBingos := make([]scoredCandidate, 0, len(candidates))
				for _, c := range candidates {
					if !c.isBingo {
						withoutBingos = append(withoutBingos, c)
					}
				}
				candidates = withoutBingos
			}
		}

		// Tile values (Regicide, Decay, Goose Egg - the player's own, or an
		// opponent's Decay on the board): every play rescored first.
		if vals := tileVals.forTurn(currentPlayer, currentRack, currentBot); vals != nil {
			candidates = rescoreWithValues(candidates, bd, vals)
		}

		// Drawback Scrabble: same insertion point as BingoAversion above,
		// after it (so a bot can carry both a personality quirk and a
		// drawback at once, each narrowing what the other left) but still
		// before the rank-based sort, so "Nth static" is picking from the
		// already-drawback-legal list. Skipped under SpecialSelection for
		// the same reason BingoAversion is - those modes are an absolute
		// override, nothing else gets a say.
		//
		// Snapshot first, same reasoning as unfilteredForBingoCompare above -
		// lets the drawback-impact comparison below ask "what would this
		// bot have picked with no drawback at all."
		var unfilteredForDrawbackCompare []scoredCandidate
		var drawbackDebug string
		if currentBot.DrawbackID != nil && currentBot.SpecialSelection == "" {
			if def, ok := drawbackByID[*currentBot.DrawbackID]; ok {
				unfilteredForDrawbackCompare = make([]scoredCandidate, len(candidates))
				copy(unfilteredForDrawbackCompare, candidates)
				var opened map[rcPos]bool
				if def.Rule.Type == "mustCoverOpenedPremium" && boardBeforeLastPlay != nil {
					reachBefore := reachableSquares(movegen.NewGordonGenerator(gd, boardBeforeLastPlay, ld).GenAll(rack, false), boardBeforeLastPlay, alph)
					opened = openedPremiumSquares(turns, currentPlayer, bd, reachableSquares(rawMoves, bd, alph), reachBefore)
				}
				extras := drawbackExtras{Opened: opened}
				rule := def.Rule
				switch rule.Type {
				case "usesLetter":
					rule.Letter = rollLawLetter() // Letter Of The Law: this turn's letter
				case "burnedSquares":
					if len(turns) > 0 { // the last turn was the opponent's
						markEmptySquares(bd, burned[currentPlayer], rule.N)
					}
					extras.Blocked = burned[currentPlayer]
				case "hiddenBombs":
					markEmptySquares(bd, bombs[currentPlayer], 1)
				case "foxblock":
					opponentRack := rack2
					if currentPlayer == 2 {
						opponentRack = rack1
					}
					extras.Blocked = foxblockSquares(gd, bd, pool+opponentRack)
				}
				if def.Rule.Type == "obeyDevil" {
					if d := devilMove(candidates); d != nil {
						copyOfDevil := *d
						devilThisTurn = &copyOfDevil
					}
					if _, seen := devilLeft[currentPlayer]; !seen {
						devilLeft[currentPlayer] = int(def.Rule.Value) - 1
					}
					devilCycle = int(def.Rule.Value)
					extras.MustObeyDevil = devilLeft[currentPlayer] == 0
				}
				candidates, drawbackDebug = filterCandidatesByDrawback(candidates, rule, currentRack, bd, len(pool), turns, currentPlayer, extras)
				if def.Rule.Type == "obeyDevil" && extras.MustObeyDevil {
					candidates = botObeysDevil(candidates) // see drawback_turn.go
				}
			}
		}

		// Minefield: a bot never plays in its own zone (Kevin, 2026-12-31).
		// The other player's zone is hidden from it.
		ownZones := zonesHeldBy(claustroZones, currentPlayer)
		if len(ownZones) > 0 {
			safe := make([]scoredCandidate, 0, len(candidates))
			for _, c := range candidates {
				if c.isExchange || !placesInZone(c.detailed.Tiles, ownZones) {
					safe = append(safe, c)
				}
			}
			candidates = safe
		}

		// Stable sort: candidates were appended word-plays-first, so on an
		// exact tie in total, a word play keeps its position ahead of a
		// tied exchange, and two tied word plays keep GenAll's original
		// relative order - the same tie-breaking a single-pass max-scan
		// would give rank 1, just generalized to rank N.
		sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].total > candidates[j].total })

		var chosen *scoredCandidate
		// rank stays 0 for SpecialSelection (meaningless there) - only used
		// below for the rank-based rule-impact baseline.
		var rank int
		switch {
		case currentBot.SpecialSelection != "":
			// Absolute override - takes precedence over everything else,
			// by construction rather than by checking flags in combination
			// (see BotConfig.SpecialSelection's comment).
			chosen = pickLongestOrMostTilesCandidate(candidates, currentBot.SpecialSelection)
		default:
			rank = currentBot.Rank
			if rank < 1 {
				rank = 1
			}
			idx := rank - 1
			if idx < 0 || idx >= len(candidates) {
				// Requested rank exceeds how many legal options exist this
				// turn (common late-game) - fall back to the best available,
				// matching the original client-side Intermediate bot's same
				// fallback.
				idx = 0
			}
			if len(candidates) > 0 {
				chosen = &candidates[idx]
			}
		}

		// 90s Wally: its rules may move the pick off the top move.
		var rulesBotDebug string
		var rulesBotSwitch *RulesBotSwitch
		if currentBot.RulesBot != nil && currentBot.SpecialSelection == "" && len(candidates) > 0 {
			myScore, opponentScore := score1, score2
			if currentPlayer == 2 {
				myScore, opponentScore = score2, score1
			}
			unseen := pool + rack2
			if currentPlayer == 2 {
				unseen = pool + rack1
			}
			if pick, note, sw := rulesBotPick(*currentBot.RulesBot, candidates, bd, gd, myScore, opponentScore, len(pool), unseen); pick >= 0 {
				chosen = &candidates[pick]
				rulesBotDebug = note
				rulesBotSwitch = sw
			}
		}

		// Rule-impact check: what would a plain (no custom rules) bot at the
		// same rank have picked from this EXACT same candidate list - same
		// board, same rack, no RNG involved, so this is a clean A/B on the
		// rule alone. Skipped under SpecialSelection, which ignores
		// LeaveRules entirely.
		var ruleImpacted bool
		var baselineChosen *scoredCandidate
		if currentBot.SpecialSelection == "" && len(currentBot.LeaveRules) > 0 && len(candidates) > 0 {
			baseline := make([]scoredCandidate, len(candidates))
			copy(baseline, candidates)
			sort.SliceStable(baseline, func(i, j int) bool { return baseline[i].baselineTotal > baseline[j].baselineTotal })
			bIdx := rank - 1
			if bIdx < 0 || bIdx >= len(baseline) {
				bIdx = 0
			}
			baselineChosen = &baseline[bIdx]
			ruleImpacted = !sameCandidate(chosen, baselineChosen)
		}

		// Bingo-aversion-impact check: what would this bot have picked from
		// the candidate list from BEFORE bingo filtering - same rank, same
		// board/rack, no RNG - i.e. a clean A/B on the aversion alone.
		// unfilteredForBingoCompare is only non-nil when it's worth doing
		// (BingoAversion set, rank-based bot) - see where it's populated.
		var bingoAversionImpacted bool
		var withoutAversionChosen *scoredCandidate
		if unfilteredForBingoCompare != nil && len(unfilteredForBingoCompare) > 0 {
			sort.SliceStable(unfilteredForBingoCompare, func(i, j int) bool {
				return unfilteredForBingoCompare[i].total > unfilteredForBingoCompare[j].total
			})
			wIdx := rank - 1
			if wIdx < 0 || wIdx >= len(unfilteredForBingoCompare) {
				wIdx = 0
			}
			withoutAversionChosen = &unfilteredForBingoCompare[wIdx]
			bingoAversionImpacted = !sameCandidate(chosen, withoutAversionChosen)
		}

		// Drawback-impact check: what would this bot have picked from the
		// candidate list from BEFORE the drawback filtered it - same rank,
		// same board/rack, no RNG - i.e. a clean A/B on the drawback alone.
		// unfilteredForDrawbackCompare is only non-nil when a drawback is
		// actually active (see where it's populated above).
		var drawbackImpacted bool
		var withoutDrawbackChosen *scoredCandidate
		if unfilteredForDrawbackCompare != nil && len(unfilteredForDrawbackCompare) > 0 {
			sort.SliceStable(unfilteredForDrawbackCompare, func(i, j int) bool {
				return unfilteredForDrawbackCompare[i].total > unfilteredForDrawbackCompare[j].total
			})
			dIdx := rank - 1
			if dIdx < 0 || dIdx >= len(unfilteredForDrawbackCompare) {
				dIdx = 0
			}
			withoutDrawbackChosen = &unfilteredForDrawbackCompare[dIdx]
			drawbackImpacted = !sameCandidate(chosen, withoutDrawbackChosen)
		}

		currentScoreBefore := score1
		if currentPlayer == 2 {
			currentScoreBefore = score2
		}

		turn := SimTurn{
			Player: currentPlayer, RackBefore: currentRack,
			RuleImpacted: ruleImpacted, BingoAversionImpacted: bingoAversionImpacted,
			DrawbackImpacted: drawbackImpacted, DrawbackDebug: drawbackDebug,
			// True whenever a drawback was active for this player THIS turn,
			// regardless of whether it changed the pick (DrawbackImpacted) or
			// had anything to say about it (DrawbackDebug) - lets the
			// frontend show every turn worth checking a drawback's own rule
			// against, not just the ones where it visibly did something.
			DrawbackActive: unfilteredForDrawbackCompare != nil,
		}
		turn.RulesBotDebug = rulesBotDebug
		turn.RulesBotSwitch = rulesBotSwitch
		if ruleImpacted {
			if baselineChosen.isExchange {
				turn.BaselineType = "exchange"
				turn.BaselineTilesExchanged = baselineChosen.exchangeTiles
			} else {
				turn.BaselineType = "play"
				turn.BaselineWord = baselineChosen.detailed.Word
				turn.BaselineScore = baselineChosen.detailed.Score
			}
		}
		if bingoAversionImpacted {
			if withoutAversionChosen.isExchange {
				turn.WithoutAversionType = "exchange"
				turn.WithoutAversionTilesExchanged = withoutAversionChosen.exchangeTiles
			} else {
				turn.WithoutAversionType = "play"
				turn.WithoutAversionWord = withoutAversionChosen.detailed.Word
				turn.WithoutAversionScore = withoutAversionChosen.detailed.Score
			}
		}
		if drawbackImpacted {
			if withoutDrawbackChosen.isExchange {
				turn.WithoutDrawbackType = "exchange"
				turn.WithoutDrawbackExchanged = withoutDrawbackChosen.exchangeTiles
			} else {
				turn.WithoutDrawbackType = "play"
				turn.WithoutDrawbackWord = withoutDrawbackChosen.detailed.Word
				turn.WithoutDrawbackScore = withoutDrawbackChosen.detailed.Score
			}
		}
		// Demolition Derby: a play that hits a bomb is blown up - the turn is
		// an exchange of its tiles, whatever's left in the bag.
		if hit := bombsHit(chosen, bombs[currentPlayer]); len(hit) > 0 {
			for _, sq := range hit {
				delete(bombs[currentPlayer], sq)
			}
			turn.DrawbackDebug = "Demolition Derby: " + chosen.detailed.Word + " was blown up"
			letters := newlyUsedLetters(chosen.detailed.Tiles)
			chosen = &scoredCandidate{isExchange: true, exchangeTiles: letters, leave: sortLeaveString(removeRackFromPool(currentRack, letters))}
		}
		var newRack string

		keptTiles, drawnTiles := currentRack, ""
		switch {
		case chosen == nil:
			turn.Type = "pass"
			turn.Score = 0
			turn.RunningTotal = currentScoreBefore
			consecutiveScoreless++
			newRack = currentRack

		case chosen.isExchange:
			turn.Type = "exchange"
			turn.TilesExchanged = chosen.exchangeTiles
			turn.Score = 0
			turn.RunningTotal = currentScoreBefore
			consecutiveScoreless++

			rackAfterRemoval := removeRackFromPool(currentRack, chosen.exchangeTiles)
			needed := rackSizeFor(currentBot) - len([]rune(rackAfterRemoval))
			// A changed tile goes back to the bag as its original letter.
			var returned string
			changedTiles[currentPlayer], returned = takeChanged(changedTiles[currentPlayer], chosen.exchangeTiles)
			// Too few left to swap (a blown-up play): the tiles go in first.
			tilesIn := len(pool) < len([]rune(chosen.exchangeTiles))
			if tilesIn {
				pool = pool + returned
			}
			drawn := drawRandomTiles(pool, needed)
			pool = removeRackFromPool(pool, drawn)
			if !tilesIn {
				pool = pool + returned
			}
			newRack = sortLeaveString(rackAfterRemoval + drawn)
			keptTiles, drawnTiles = rackAfterRemoval, drawn

		default: // word play
			turn.Type = "play"
			turn.Word = chosen.detailed.Word
			turn.Score = chosen.detailed.Score
			// Ghostly Presence: a chance the play scores 0 (rolled once
			// it's chosen, so the bot can't plan around it).
			if currentBot.DrawbackID != nil {
				if def, ok := drawbackByID[*currentBot.DrawbackID]; ok && def.Rule.Type == "ghostlyScore" && rand.Float64() < def.Rule.Value {
					turn.Score = 0
				}
			}
			// Divine Gift (the opponent's): this player's bonus squares are
			// stronger - unknown to them, so it doesn't change their pick.
			oppBot := player1Bot
			if currentPlayer == 1 {
				oppBot = player2Bot
			}
			if oppBot.DrawbackID != nil && holdsGift(*oppBot.DrawbackID) {
				turn.GiftBonus = giftBonus(chosen, bd)
				turn.Score += turn.GiftBonus
			}
			turn.Position = chosen.detailed.StartPosition
			turn.Direction = chosen.detailed.Direction
			turn.Tiles = chosen.detailed.Tiles
			turn.RunningTotal = currentScoreBefore + turn.Score
			turn.WordStarts = wordStartLetters(chosen, bd) // before the tiles go down
			consecutiveScoreless = 0

			boardBeforeLastPlay = bd.Copy()
			bd.PlayMove(chosen.move)
			cross_set.UpdateCrossSetsForMove(bd, chosen.move, gd, ld)
			for _, t := range chosen.detailed.Tiles { // the opponent covers bombs safely
				delete(bombs[3-currentPlayer], t.Row*15+t.Col)
			}

			var used []string
			for _, t := range chosen.detailed.Tiles {
				if t.IsNew {
					if t.IsBlank {
						used = append(used, "?")
					} else {
						used = append(used, t.Letter)
					}
				}
			}
			rackAfterRemoval := removeRackFromPool(currentRack, strings.Join(used, ""))
			needed := rackSizeFor(currentBot) - len([]rune(rackAfterRemoval))
			drawn := drawRandomTiles(pool, needed)
			pool = removeRackFromPool(pool, drawn)
			newRack = sortLeaveString(rackAfterRemoval + drawn)
			changedTiles[currentPlayer], _ = takeChanged(changedTiles[currentPlayer], strings.Join(used, ""))
			keptTiles, drawnTiles = rackAfterRemoval, drawn

			if currentPlayer == 1 {
				score1 = turn.RunningTotal
			} else {
				score2 = turn.RunningTotal
			}
		}

		// Set after the switch above, not before - word play/exchange both
		// mutate pool in there (drawing replacements), so this has to read
		// pool AFTER that to actually mean "what's left in the bag once this
		// move (and its draw) is done." Always populated, not just when a
		// drawback cares about it - cheap, and lets a pool-parity-style rule
		// (Even Steven, #40) be checked by eye against the real number
		// instead of trusting the filter blindly, same motivation as
		// DrawbackDebug above.
		turn.PoolAfterMove = len(pool)
		turn.EightLetterOpennessAfter = eightLetterOpenness(bd)
		turn.SevenLetterOpennessAfter = sevenLetterOpenness(bd)
		turn.HotspotLoadAfter = hotspotLoad(bd)
		turns = append(turns, turn)
		if devilThisTurn != nil && turn.Type == "play" { // exchanges and passes don't count
			left := devilLeft[currentPlayer] - 1
			if sameCandidate(chosen, devilThisTurn) {
				left += devilCycle
			}
			devilLeft[currentPlayer] = max(0, left)
		}

		// Tile values follow the tiles (before Demotion / Unusual change letters).
		switch {
		case chosen == nil:
			tileVals.afterTurn(currentPlayer, currentBot, currentRack, "", "", nil)
		case chosen.isExchange:
			tileVals.afterTurn(currentPlayer, currentBot, currentRack, chosen.exchangeTiles, drawnTiles, nil)
		default:
			usedLetters := ""
			for _, t := range chosen.detailed.Tiles {
				if t.IsNew {
					if t.IsBlank {
						usedLetters += "?"
					} else {
						usedLetters += strings.ToUpper(t.Letter)
					}
				}
			}
			tileVals.afterTurn(currentPlayer, currentBot, currentRack, usedLetters, drawnTiles, chosen.detailed.Tiles)
		}

		// Demotion / Unusual change the tiles after the holder's turn.
		if rule, value := letterRule(currentBot); rule != "" {
			newRack, changedTiles[currentPlayer] = letterChanges(rule, value, keptTiles, drawnTiles, changedTiles[currentPlayer])
		}

		if currentPlayer == 1 {
			rack1 = newRack
		} else {
			rack2 = newRack
		}

		// A lose-condition drawback broken this turn ends the game on the
		// spot. Both players are checked - some rules trigger on the
		// opponent's move or on the turn count, not just on your own move.
		gameEnding := (len(newRack) == 0 && len(pool) == 0) || consecutiveScoreless >= 6
		// If BOTH players break theirs at once, the losses cancel out: the
		// game ends here and is scored normally ("bothDrawbackLoss").
		if lossPlayer == 0 {
			holders, reasons := brokenLoseRules(player1Bot, player2Bot, []int{currentPlayer, 3 - currentPlayer}, func(rule DrawbackRule, holder int) (bool, string) {
				if rule.Type == "loseIfPlayInZone" {
					return turn.Type == "play" && placesInZone(turn.Tiles, zonesHeldBy(claustroZones, holder)), "a tile was placed in the zone"
				}
				return drawbackLossAfterTurn(rule, turn, poolSizeAtTurnStart, turns, holder, gameEnding)
			})
			if len(holders) == 1 {
				lossPlayer, lossReason = holders[0], reasons[0]
			} else if len(holders) == 2 {
				lossReason = strings.Join(reasons, "; ")
				endReason = "bothDrawbackLoss"
				break
			}
		}
		if lossPlayer != 0 {
			endReason = "drawbackLoss"
			break
		}

		if len(newRack) == 0 && len(pool) == 0 {
			endReason = "emptied"
			break
		}
		if consecutiveScoreless >= 6 {
			endReason = "sixPasses"
			break
		}

		currentPlayer = 3 - currentPlayer
	}

	// Rules judged once the game is over (We All Floater Down Here). Both
	// broken: they cancel out, and the game keeps its normal ending and
	// scoring (lossReason still says what happened).
	if endReason != "drawbackLoss" && endReason != "bothDrawbackLoss" {
		holders, reasons := brokenLoseRules(player1Bot, player2Bot, []int{1, 2}, func(rule DrawbackRule, holder int) (bool, string) {
			return drawbackLossAtGameEnd(rule, turns, holder)
		})
		if len(holders) == 1 {
			endReason, lossPlayer, lossReason = "drawbackLoss", holders[0], reasons[0]
		} else if len(holders) == 2 {
			lossReason = strings.Join(reasons, "; ")
		}
	}

	// Final score adjustment - same two end-game rules as
	// sandboxGameFunctions.js's computeFinalScores: the rack-empty ending
	// gives the player who went out 2x the opponent's remaining rack value;
	// the six-scoreless-turns ending deducts each player's own remaining
	// rack value from their own score.
	if endReason == "emptied" {
		if len(rack1) == 0 {
			score1 += rackPointValue(rack2) * 2
		} else {
			score2 += rackPointValue(rack1) * 2
		}
	} else if endReason == "sixPasses" {
		score1 -= rackPointValue(rack1)
		score2 -= rackPointValue(rack2)
	} else if endReason == "drawbackLoss" {
		// Loser scored 0, winner keeps their score - so the winner always
		// has the higher score, whatever the score was when it ended.
		if lossPlayer == 1 {
			score1 = 0
		} else {
			score2 = 0
		}
	}

	// Chromophobia, Blast Door: points off once the game is over.
	if endReason != "drawbackLoss" {
		for i, bot := range []BotConfig{player1Bot, player2Bot} {
			if bot.DrawbackID == nil {
				continue
			}
			if def, ok := drawbackByID[*bot.DrawbackID]; ok {
				if pen := endPenalty(def.Rule, bd, markedSquares[i+1]); pen > 0 {
					if i == 0 {
						score1 -= pen
					} else {
						score2 -= pen
					}
				}
			}
		}
	}

	winner := 0
	if endReason == "drawbackLoss" {
		winner = 3 - lossPlayer
	} else if score1 > score2 {
		winner = 1
	} else if score2 > score1 {
		winner = 2
	}

	return SimGameResult{
		Turns:            turns,
		Player1Score:     score1,
		Player2Score:     score2,
		Winner:           winner,
		EndReason:        endReason,
		Player1FinalRack: rack1,
		Player2FinalRack: rack2,
		FinalPool:        pool,
		LossPlayer:       lossPlayer,
		LossReason:       lossReason,
		ClaustroZones:    claustroZones,
	}
}

// brokenLoseRules runs check for each of holders (via loseRuleBroken) and
// returns the ones whose lose rule was broken, with their reasons.
func brokenLoseRules(player1Bot, player2Bot BotConfig, holders []int, check func(DrawbackRule, int) (bool, string)) ([]int, []string) {
	var broken []int
	var reasons []string
	for _, holder := range holders {
		h := holder
		if lost, reason := loseRuleBroken(player1Bot, player2Bot, h, func(rule DrawbackRule) (bool, string) {
			return check(rule, h)
		}); lost {
			broken = append(broken, h)
			reasons = append(reasons, reason)
		}
	}
	return broken, reasons
}

// loseRuleBroken runs check against `holder`'s drawback if it's a lose
// rule, returning whether it was broken and the full reason to report.
func loseRuleBroken(player1Bot, player2Bot BotConfig, holder int, check func(DrawbackRule) (bool, string)) (bool, string) {
	bot := player1Bot
	if holder == 2 {
		bot = player2Bot
	}
	if bot.DrawbackID == nil {
		return false, ""
	}
	def, ok := drawbackByID[*bot.DrawbackID]
	if !ok || !isLoseRule(def.Rule) {
		return false, ""
	}
	if lost, reason := check(def.Rule); lost {
		return true, def.Name + ": " + reason
	}
	return false, ""
}

func simulateSeriesHandler(w http.ResponseWriter, r *http.Request) {
	setCORSHeaders(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req SimulateSeriesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	gd, lexiconName, err := resolveLexicon(req.Lexicon)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	games := req.Games
	if games <= 0 {
		games = 1
	}
	if games > 500 {
		// Sane cap so one request can't run unbounded - matches the app's
		// static-bot UI cap.
		games = 500
	}

	// Resolve each player into a full BotConfig - an explicit player*Bot
	// object (rank + optional leave rules) takes precedence; otherwise fall
	// back to the legacy rank-only field for backward compatibility with
	// existing callers that only ever sent player1Rank/player2Rank.
	player1Bot := BotConfig{Rank: 1}
	if req.Player1Bot != nil {
		player1Bot = *req.Player1Bot
	} else if req.Player1Rank >= 1 {
		player1Bot.Rank = req.Player1Rank
	}
	if player1Bot.Rank < 1 {
		player1Bot.Rank = 1 // default/fallback: Theo
	}

	player2Bot := BotConfig{Rank: 1}
	if req.Player2Bot != nil {
		player2Bot = *req.Player2Bot
	} else if req.Player2Rank >= 1 {
		player2Bot.Rank = req.Player2Rank
	}
	if player2Bot.Rank < 1 {
		player2Bot.Rank = 1
	}

	// Every game is fully independent (simulateOneGame touches no shared
	// mutable state - alph/ld/leaveValues/bingoProbabilityRank are
	// write-once-at-startup, read-only from here on; gd is resolved once
	// just above, right before this loop, then only ever read by every
	// goroutine below - never reassigned once the loop starts), so games
	// run concurrently across a bounded
	// worker pool instead of one at a time. Each worker owns a distinct
	// index into results (handed out via the jobs channel, never shared
	// between workers), so no two goroutines ever touch the same slot -
	// safe without a mutex on the results slice itself. Bounded rather
	// than one-goroutine-per-game so a 500-game series doesn't spin up 500
	// concurrent goroutines all competing for the same handful of CPU
	// cores - more workers than cores just adds scheduling overhead here,
	// it doesn't run more of them at once than the hardware actually has.
	results := make([]SimGameResult, games)
	numWorkers := runtime.GOMAXPROCS(0)
	if numWorkers > games {
		numWorkers = games
	}

	jobs := make(chan int, games)
	for i := 0; i < games; i++ {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for gameIndex := range jobs {
				results[gameIndex] = simulateOneGame(gd, player1Bot, player2Bot)
			}
		}()
	}
	wg.Wait()

	resp := SimulateSeriesResponse{Games: results, Lexicon: lexiconName}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}
