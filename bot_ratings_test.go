package main

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"sync"
	"testing"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
	"github.com/domino14/word-golib/kwg"
)

// Bot ratings (2026-12-12): the site's static bot levels (whiffers
// src/functions/play/opponents.js) against Wally, rated with NASPA's
// expected-win curve and Wally fixed at 2050.
//
//	BOT_GAMES=300 BOT_PARALLEL=4 go test -count=1 -run TestStaticBotRatings -timeout 0
//
// Each level plays the move at its rank in Wally's best-first list (fewer
// candidates than the rank: the weakest one there). All-Star plays one of
// the top three at random but never passes up a bingo.

type staticBot struct {
	id, name string
	rank     int
	allStar  bool
	persona  string // a persona.go personaRegistry id (Diana): its rules pick
}

var wallyBot = staticBot{"wally", "Wally", 1, false, ""}

var staticBots = []staticBot{
	{"beginner", "Rookie", 15, false, ""},
	{"intermediate", "Pro", 5, false, ""},
	{"allstar", "All-Star", 3, true, ""},
	{"diana", "Diana", 0, false, "diana"},
}

func staticBotPick(cands []champChoice, b staticBot, rng *rand.Rand, myScore, oppScore int) champChoice {
	if len(cands) == 0 {
		return champChoice{kind: champPass}
	}
	at := func(rank int) champChoice { return cands[min(rank, len(cands))-1] }
	if b.persona != "" {
		// Same rules as persona.go decidePersonaMove, with this test's rng.
		rule := personaRegistry[b.persona].ruleFor(myScore, oppScore)
		if rule.neverMissBingo {
			for _, c := range cands {
				if c.kind == champPlay && c.m.TilesPlayed() == 7 {
					return c
				}
			}
		}
		rank := rule.rankMin
		if len(rule.ranks) > 0 {
			rank = rule.ranks[rng.Intn(len(rule.ranks))]
		} else if rule.rankMax > rule.rankMin {
			rank = rule.rankMin + rng.Intn(rule.rankMax-rule.rankMin+1)
		}
		return at(max(rank, 1))
	}
	if !b.allStar {
		return at(b.rank)
	}
	bingo := func(c champChoice) bool { return c.kind == champPlay && c.m.TilesPlayed() == 7 }
	pick := at(1 + rng.Intn(3))
	if bingo(pick) {
		return pick
	}
	for _, c := range cands {
		if bingo(c) {
			return c
		}
	}
	return pick
}

// One game, the bot as player 0 and Wally as player 1. Returns both scores.
func playStaticBotGame(gd *kwg.KWG, b, opp staticBot, botFirst bool, rng *rand.Rand) (int, int) {
	bd := board.MakeBoard(board.CrosswordGameBoard)
	cross_set.GenAllCrossSets(bd, gd, ld)
	bd.UpdateAllAnchors()

	bag := []rune(standardTilePool)
	rng.Shuffle(len(bag), func(i, j int) { bag[i], bag[j] = bag[j], bag[i] })
	draw := func(n int) string {
		n = min(n, len(bag))
		if n <= 0 {
			return ""
		}
		s := string(bag[len(bag)-n:])
		bag = bag[:len(bag)-n]
		return s
	}
	racks := [2]string{draw(7), draw(7)}
	scores := [2]int{}
	scoreless := 0
	p := 1
	if botFirst {
		p = 0
	}
	for turn := 0; turn < 200; turn++ {
		cands := champCandidates(gd, bd, racks[p], len(bag))
		var c champChoice
		if p == 0 {
			c = staticBotPick(cands, b, rng, scores[p], scores[1-p])
		} else {
			c = staticBotPick(cands, opp, rng, scores[p], scores[1-p])
		}
		switch c.kind {
		case champPlay:
			bd.PlayMove(c.m)
			cross_set.UpdateCrossSetsForMove(bd, c.m, gd, ld)
			scores[p] += c.score
			scoreless = 0
			racks[p] = c.leave + draw(7-len([]rune(c.leave)))
		case champExchange:
			drawn := draw(7 - len([]rune(c.leave)))
			bag = append(bag, []rune(c.exch)...)
			rng.Shuffle(len(bag), func(i, j int) { bag[i], bag[j] = bag[j], bag[i] })
			racks[p] = c.leave + drawn
			scoreless++
		default:
			scoreless++
		}
		if len(racks[p]) == 0 && len(bag) == 0 {
			scores[p] += 2 * rackPointValue(racks[1-p])
			break
		}
		if scoreless >= 6 {
			scores[0] -= rackPointValue(racks[0])
			scores[1] -= rackPointValue(racks[1])
			break
		}
		p = 1 - p
	}
	return scores[0], scores[1]
}

// NASPA expected wins: p = 1/(1+e^(-0.0031879·d)), solved for d.
func ratingFromWinShare(anchor, p float64) float64 {
	return anchor + math.Log(p/(1-p))/0.0031879
}

func TestStaticBotRatings(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd := lexica[defaultLexicon]
	games := envInt("BOT_GAMES", 300)
	parallel := envInt("BOT_PARALLEL", 4)
	seed := int64(envInt("BOT_SEED", 7))
	only := os.Getenv("BOT_ONLY")
	// BOT_VS: play against another level instead of Wally, with that level's
	// rating (BOT_VS_RATING) as the anchor - for levels too weak to beat Wally.
	opp, anchor := wallyBot, 2050.0
	for _, o := range staticBots {
		if o.id == os.Getenv("BOT_VS") {
			opp, anchor = o, float64(envInt("BOT_VS_RATING", 2050))
		}
	}

	for _, b := range staticBots {
		if (only != "" && only != b.id) || b.id == opp.id {
			continue
		}
		var mu sync.Mutex
		wins, draws, spread := 0.0, 0, 0
		jobs := make(chan int)
		var wg sync.WaitGroup
		for w := 0; w < parallel; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for g := range jobs {
					rng := rand.New(rand.NewSource(seed + int64(g)*104729))
					me, wally := playStaticBotGame(gd, b, opp, g%2 == 0, rng)
					mu.Lock()
					switch {
					case me > wally:
						wins++
					case me == wally:
						wins += 0.5
						draws++
					}
					spread += me - wally
					mu.Unlock()
				}
			}()
		}
		for g := 0; g < games; g++ {
			jobs <- g
		}
		close(jobs)
		wg.Wait()

		share := wins / float64(games)
		se := math.Sqrt(share*(1-share)/float64(games)) * 1.96
		clamp := func(x float64) float64 { return math.Min(math.Max(x, 0.5/float64(games)), 1-0.5/float64(games)) }
		line := fmt.Sprintf("BOT %-9s vs %-8s %6.1f/%d won (%4.1f%%, %d draws), avg spread %+6.1f  rating %4.0f  (95%%: %4.0f-%4.0f)",
			b.name, opp.name, wins, games, 100*share, draws, float64(spread)/float64(games),
			ratingFromWinShare(anchor, clamp(share)), ratingFromWinShare(anchor, clamp(share-se)), ratingFromWinShare(anchor, clamp(share+se)))
		t.Log(line)
		fmt.Println(line)
	}
}
