package main

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Makes Daily Starter's boards (whiffers/MINI_DAILY_PLAN.md, step 1). Local
// only, never on Railway:
//
//	MINI_OUT=boards.json MINI_FROM=2027-01-01 MINI_DAYS=90 go test -run TestMakeMiniBoards -v -timeout 3h
//
// Two bots play the first half of a game with common words (the CEL list as
// it is). The day's lead sets the scores. Then the rest is played out
// miniParGames times with the exact racks and draw order everyone will get:
// Wally Jr. exactly as he'll play on the site (same share, same seeds), and a
// stand-in for a casual player in your seat. Par is the middle margin. A board
// is only kept if the stand-in wins about as often as that day should allow.

const (
	// The stand-in player aims for this share of the best common-word score:
	// a guess at a casual player, not measured. Change it and par moves.
	miniPlayerShare = 0.72
	miniParGames    = 240
	miniCheckGames  = 40 // a quick look first, to skip hopeless boards
)

type miniLevel struct {
	Lead   int
	Share  float64 // Wally Jr.'s share of the best score
	Win    float64 // how often the stand-in should win, give or take miniWinSlack
	Gentle bool    // no J, V, W, X or Z on your first rack
}

const miniWinSlack = 0.05

var miniLevels = map[time.Weekday]miniLevel{
	time.Monday:    {30, 0.45, 0.90, true},
	time.Tuesday:   {26, 0.50, 0.85, true},
	time.Wednesday: {22, 0.55, 0.80, true},
	time.Thursday:  {18, 0.60, 0.75, false},
	time.Friday:    {14, 0.63, 0.70, false},
	time.Saturday:  {10, 0.67, 0.65, false},
	time.Sunday:    {5, 0.70, 0.55, false},
}

type miniBoard struct {
	Date    string   `json:"date"`
	Board   []string `json:"board"` // 11 rows, "." = empty
	Rack    string   `json:"rack"`
	BotRack string   `json:"botRack"`
	Bag     string   `json:"bag"` // in draw order
	You     int      `json:"you"`
	Bot     int      `json:"bot"`
	Share   float64  `json:"share"`
	Par     int      `json:"par"`
	WinRate float64  `json:"winRate"` // the stand-in's
	Turns   float64  `json:"turns"`   // yours, on average
	words   []string
}

type miniBoardFile struct {
	Size     int             `json:"size"`
	Tiles    string          `json:"tiles"`
	Premiums []PremiumSquare `json:"premiums"`
	Days     []*miniBoard    `json:"days"`
}

// miniBotSeed is the seed the server must send for Wally Jr.'s nth turn
// (from 0) of a day, so he plays the game par was worked out against.
func miniBotSeed(date string, turn int) string { return fmt.Sprintf("starter:%s:%d", date, turn) }

func miniMoves(cells [][]string, prems []PremiumSquare, rack string) []Move {
	if rack == "" {
		return nil
	}
	moves, _, _, err := rankMovesForRequest(GenerateMovesRequest{Rack: rack, Board: cells, PremiumSquares: prems, CommonWordsOnly: true, TopN: 1 << 30, TileSet: miniTiles})
	if err != nil {
		panic(err)
	}
	return moves
}

func layMove(cells [][]string, m *Move) [][]string {
	next := make([][]string, len(cells))
	for r := range cells {
		next[r] = append([]string(nil), cells[r]...)
	}
	for _, x := range m.Tiles {
		if x.IsNew {
			next[x.Row][x.Col] = x.Letter
			if x.IsBlank {
				next[x.Row][x.Col] = strings.ToLower(x.Letter)
			}
		}
	}
	return next
}

// playOutMini finishes one game and returns your margin and your turns.
func playOutMini(b *miniBoard, cells [][]string, prems []PremiumSquare, playerSeed string) (int, int) {
	racks := [2]string{b.Rack, b.BotRack}
	scores := [2]int{b.You, b.Bot}
	bag := b.Bag
	turns := [2]int{}
	for p, idle := 0, 0; idle < 4; p = 1 - p {
		moves := miniMoves(cells, prems, racks[p])
		var m *Move
		if p == 0 {
			m = pickWeakMove(moves, miniPlayerShare, fmt.Sprintf("%s:%d", playerSeed, turns[0]))
		} else {
			m = pickWeakMove(moves, b.Share, miniBotSeed(b.Date, turns[1]))
		}
		turns[p]++
		if m == nil {
			idle++
			continue
		}
		idle = 0
		cells = layMove(cells, m)
		scores[p] += m.Score
		racks[p] = m.Leave
		n := min(7-len(racks[p]), len(bag))
		racks[p], bag = racks[p]+bag[:n], bag[n:]
		if racks[p] == "" {
			scores[p] += 2 * rackPointValue(racks[1-p])
			return scores[0] - scores[1], turns[0]
		}
	}
	return scores[0] - rackPointValue(racks[0]) - scores[1] + rackPointValue(racks[1]), turns[0]
}

func (b *miniBoard) tryGames(cells [][]string, prems []PremiumSquare, games int) {
	margins := make([]int, games)
	wins, turns := 0, 0
	for g := range margins {
		m, t := playOutMini(b, cells, prems, fmt.Sprintf("player%d", g))
		margins[g] = m
		turns += t
		if m > 0 {
			wins++
		}
	}
	sort.Ints(margins)
	b.Par = margins[games/2]
	b.WinRate = float64(wins) / float64(games)
	b.Turns = float64(turns) / float64(games)
}

// makeMiniBoard is one attempt at a day's board, or nil if it isn't good.
func makeMiniBoard(date string, level miniLevel, prems []PremiumSquare, try int) *miniBoard {
	seed := fmt.Sprintf("board:%s:%d", date, try)
	rng := rand.New(rand.NewSource(int64(hashSeed(seed))))
	// The blank goes in afterwards, so it's never on the starting board.
	bag := strings.Split(strings.ReplaceAll(miniTiles, "?", ""), "")
	rng.Shuffle(len(bag), func(i, j int) { bag[i], bag[j] = bag[j], bag[i] })
	racks := [2]string{strings.Join(bag[:7], ""), strings.Join(bag[7:14], "")}
	bag = bag[14:]
	cells := emptyCells(11)
	total := 0
	var words []string
	for turn := 0; len(bag) > 9; turn++ {
		p := turn % 2
		m := pickWeakMove(miniMoves(cells, prems, racks[p]), 0.7, fmt.Sprintf("%s:%d", seed, turn))
		if m == nil || turn > 14 {
			return nil
		}
		cells = layMove(cells, m)
		total += m.Score
		racks[p] = m.Leave
		words = append(words, m.fullWord())
		n := min(7-len(racks[p]), len(bag))
		racks[p], bag = racks[p]+strings.Join(bag[:n], ""), bag[n:]
	}
	at := rng.Intn(len(bag) + 1)
	bag = append(bag[:at], append([]string{"?"}, bag[at:]...)...)
	if !spreadOut(cells) {
		return nil
	}
	// A first rack you can do something with.
	vowels, kinds := 0, map[rune]bool{}
	for _, l := range racks[0] {
		kinds[l] = true
		if strings.ContainsRune("AEIOU", l) {
			vowels++
		}
	}
	if vowels < 2 || vowels > 4 || len(kinds) < 5 || (level.Gentle && strings.ContainsAny(racks[0], "JVWXZ")) {
		return nil
	}
	top := 0
	for _, m := range miniMoves(cells, prems, racks[0]) {
		top = max(top, m.Score)
	}
	if top < 18 {
		return nil
	}
	b := &miniBoard{Date: date, Rack: racks[0], BotRack: racks[1], Bag: strings.Join(bag, ""), Bot: 60 + total/2, Share: level.Share, words: words}
	b.You = b.Bot + level.Lead
	for _, row := range cells {
		line := ""
		for _, l := range row {
			if l == "" {
				l = "."
			}
			line += l
		}
		b.Board = append(b.Board, line)
	}
	b.tryGames(cells, prems, miniCheckGames)
	if abs64(b.WinRate-level.Win) > 3*miniWinSlack {
		return nil
	}
	b.tryGames(cells, prems, miniParGames)
	if abs64(b.WinRate-level.Win) > miniWinSlack {
		return nil
	}
	return b
}

func (m *Move) fullWord() string {
	w := ""
	for _, t := range m.Tiles {
		w += t.Letter
	}
	return w
}

func abs64(x float64) float64 { return max(x, -x) }

func hashSeed(s string) uint32 {
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h = (h ^ uint32(s[i])) * 16777619
	}
	return h
}

// spreadOut: tiles near all four sides, not bunched in a corner.
func spreadOut(cells [][]string) bool {
	var top, bottom, left, right bool
	for r := range cells {
		for c, l := range cells[r] {
			if l != "" {
				top, bottom, left, right = top || r < 4, bottom || r > 6, left || c < 4, right || c > 6
			}
		}
	}
	return top && bottom && left && right
}

func TestMakeMiniBoards(t *testing.T) {
	out := os.Getenv("MINI_OUT")
	if out == "" {
		t.Skip("set MINI_OUT")
	}
	miniSetup(t)
	from, err := time.Parse("2006-01-02", os.Getenv("MINI_FROM"))
	if err != nil {
		t.Fatal(err)
	}
	days, err := strconv.Atoi(os.Getenv("MINI_DAYS"))
	if err != nil {
		t.Fatal(err)
	}
	prems := miniPremiums()
	file := miniBoardFile{Size: 11, Tiles: miniTiles, Premiums: prems}
	start := time.Now()
	workers := max(1, runtime.NumCPU()-2)
	for d := 0; d < days; d++ {
		day := from.AddDate(0, 0, d)
		date := day.Format("2006-01-02")
		// Tries run side by side; the lowest-numbered good one wins, so a
		// date always gets the same board.
		var found *miniBoard
		tries := 0
		for ; found == nil && tries < 4000; tries += workers {
			batch := make([]*miniBoard, workers)
			var wg sync.WaitGroup
			for i := range batch {
				wg.Add(1)
				go func() {
					defer wg.Done()
					batch[i] = makeMiniBoard(date, miniLevels[day.Weekday()], prems, tries+i)
				}()
			}
			wg.Wait()
			for _, b := range batch {
				if b != nil {
					found = b
					break
				}
			}
		}
		if found == nil {
			t.Fatalf("no board for %s", date)
		}
		file.Days = append(file.Days, found)
		t.Logf("%s %s: up %d, par %d, stand-in wins %.0f%%, %.1f turns, rack %s, %d tries, %s  %s", date, day.Weekday().String()[:3], found.You-found.Bot, found.Par, 100*found.WinRate, found.Turns, found.Rack, tries, time.Since(start).Round(time.Second), strings.Join(found.words, " "))
		data, _ := json.MarshalIndent(file, "", " ")
		if err := os.WriteFile(out, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
