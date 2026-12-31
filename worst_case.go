package main

// /worst-case: every bingo the unseen tiles can make after your move, worst
// first, with the chance the opponent holds each right now. Analysis's
// "Worst case" tool. Worked out exactly - no random racks:
//
//  1. Walk the word graph along every row and column with the whole unseen
//     pool as the "rack", keeping the words that place exactly 7 tiles.
//  2. Letters the pool runs out of must be blanks; a blank goes on the
//     square where it costs the fewest points, so each bingo is listed once,
//     at its highest score.
//  3. The chance of holding it counts every 7-tile rack that spells it
//     (blanks standing in anywhere), over every rack there is.
//
// The list for a position is kept for a few minutes, so asking again for one
// spot, or in the other order, only filters it.

import (
	"crypto/sha256"
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/domino14/macondo/board"
	"github.com/domino14/word-golib/kwg"
	"github.com/domino14/word-golib/tilemapping"
)

// bingoRacks is every rack that spells one set of 7 letters.
type bingoRacks struct {
	ids  []int32 // into worstCaseList.ways
	ways float64 // sum over ids
}

type worstBingo struct {
	row, col int
	down     bool
	word     string // full word; blanks in lower case
	score    int
	squares  [7]uint8 // row*15+col of each new tile
	letters  [7]byte
	need     [7]byte // the letters, sorted, 1-26
	racks    *bingoRacks
}

// line is the row (or, playing down, the column) the bingo runs along.
func (b *worstBingo) line() int {
	if b.down {
		return b.col
	}
	return b.row
}

type worstCaseList struct {
	bingos []worstBingo // best score first
	ways   []float64    // per rack id: how many ways to draw it
	total  float64      // every possible 7-tile draw
}

func drawWays(n, k int) float64 {
	if k < 0 || k > n {
		return 0
	}
	r := 1.0
	for i := 0; i < k; i++ {
		r = r * float64(n-i) / float64(i+1)
	}
	return r
}

// findBingos works out the whole list for a board and the tiles unseen.
func findBingos(gd *kwg.KWG, bd *board.GameBoard, unseen string) *worstCaseList {
	var pool [27]int // 0 = blank, 1-26 = A-Z
	n := 0
	for _, r := range unseen {
		switch {
		case r == '?':
			pool[0]++
			n++
		case r >= 'A' && r <= 'Z':
			pool[r-'A'+1]++
			n++
		}
	}
	out := &worstCaseList{total: drawWays(n, 7)}
	if n < 7 {
		return out
	}
	rackIDs := map[[7]byte]int32{}
	racksOf := map[[7]byte]*bingoRacks{}

	dawg := gd.ArcIndex(0)
	anyTiles := false
	var cells [15][15]tilemapping.MachineLetter
	for r := 0; r < 15; r++ {
		for c := 0; c < 15; c++ {
			cells[r][c] = bd.GetLetter(r, c)
			if cells[r][c] != 0 {
				anyTiles = true
			}
		}
	}

	for _, down := range []bool{false, true} {
		if down && !anyTiles {
			break // the first play of a game is the same either way; list it once
		}
		// at: the letter at place j of line i (0 = empty or off the board).
		at := func(i, j int) tilemapping.MachineLetter {
			if i < 0 || j < 0 || i > 14 || j > 14 {
				return 0
			}
			if down {
				return cells[j][i]
			}
			return cells[i][j]
		}
		sq := func(i, j int) int {
			if down {
				return j*15 + i
			}
			return i*15 + j
		}
		oneLine := func(i int) (found []worstBingo) {
			// What may go on each empty square given the word crossing it.
			var hasCross [15]bool
			var allowed [15]uint32
			var crossSum [15]int
			for j := 0; j < 15; j++ {
				if at(i, j) != 0 || (at(i-1, j) == 0 && at(i+1, j) == 0) {
					continue
				}
				hasCross[j] = true
				first := i
				for at(first-1, j) != 0 {
					first--
				}
				node := dawg
				for k := first; k < i && node != 0; k++ {
					node = gd.NextNodeIdx(node, at(k, j).Unblank())
				}
				for k := first; k < i; k++ {
					crossSum[j] += ld.Score(at(k, j))
				}
				for k := i + 1; at(k, j) != 0; k++ {
					crossSum[j] += ld.Score(at(k, j))
				}
				if node == 0 {
					continue
				}
				for idx := node; ; idx++ {
					ok, next := gd.Accepts(idx), gd.ArcIndex(idx)
					for k := i + 1; at(k, j) != 0; k++ {
						l := at(k, j).Unblank()
						if next == 0 {
							ok = false
							break
						}
						ok = gd.InLetterSet(l, next)
						next = gd.NextNodeIdx(next, l)
					}
					if ok {
						allowed[j] |= 1 << gd.Tile(idx)
					}
					if gd.IsEnd(idx) {
						break
					}
				}
			}

			var word [15]byte // letter 1-26 at each place
			var used [27]int
			var walk func(start, j int, node uint32, complete bool, placed, short int, touched bool)

			record := func(start, end int) {
				b := worstBingo{down: down}
				if down {
					b.row, b.col = start, i
				} else {
					b.row, b.col = i, start
				}
				wordMult := 1
				for j := start; j < end; j++ {
					if at(i, j) == 0 {
						wordMult *= bd.GetWordMultiplier(sq(i, j))
					}
				}
				mainScore, side, k := 0, 0, 0
				var worth [7]int
				var place [7]int
				var need [7]byte
				for j := start; j < end; j++ {
					if l := at(i, j); l != 0 {
						mainScore += ld.Score(l)
						continue
					}
					v := ld.Score(tilemapping.MachineLetter(word[j])) * bd.GetLetterMultiplier(sq(i, j))
					mainScore += v
					worth[k] = v * wordMult
					if hasCross[j] {
						m := bd.GetWordMultiplier(sq(i, j))
						side += (crossSum[j] + v) * m
						worth[k] += v * m
					}
					b.squares[k] = uint8(sq(i, j))
					b.letters[k] = 'A' + word[j] - 1
					need[k] = word[j]
					place[k] = j
					k++
				}
				b.score = mainScore*wordMult + side + 50
				// Blanks where the pool runs short, wherever they cost least.
				var blankAt [15]bool
				for l := 1; l <= 26; l++ {
					for d := used[l] - pool[l]; d > 0; d-- {
						best := -1
						for x := 0; x < 7; x++ {
							if int(need[x]) == l && !blankAt[place[x]] && (best < 0 || worth[x] < worth[best]) {
								best = x
							}
						}
						b.score -= worth[best]
						blankAt[place[best]] = true
						b.letters[best] += 'a' - 'A'
					}
				}
				var w strings.Builder
				for j := start; j < end; j++ {
					if l := at(i, j); l != 0 {
						w.WriteString(l.UserVisible(alph, false))
					} else if blankAt[j] {
						w.WriteByte('a' + word[j] - 1)
					} else {
						w.WriteByte('A' + word[j] - 1)
					}
				}
				b.word = w.String()

				sort.Slice(need[:], func(x, y int) bool { return need[x] < need[y] })
				b.need = need
				found = append(found, b)
			}

			walk = func(start, j int, node uint32, complete bool, placed, short int, touched bool) {
				if j == 15 || at(i, j) == 0 {
					if placed == 7 {
						if complete && touched {
							record(start, j)
						}
						return
					}
				}
				if j == 15 || node == 0 {
					return
				}
				if l := at(i, j); l != 0 {
					l = l.Unblank()
					word[j] = byte(l)
					walk(start, j+1, gd.NextNodeIdx(node, l), gd.InLetterSet(l, node), placed, short, true)
					return
				}
				touch := touched || hasCross[j] || (!anyTiles && i == 7 && j == 7)
				for idx := node; ; idx++ {
					l := gd.Tile(idx)
					if !hasCross[j] || allowed[j]&(1<<l) != 0 {
						extra := 0
						if used[l] >= pool[l] {
							extra = 1
						}
						if short+extra <= pool[0] {
							used[l]++
							word[j] = l
							walk(start, j+1, gd.ArcIndex(idx), gd.Accepts(idx), placed+1, short+extra, touch)
							used[l]--
						}
					}
					if gd.IsEnd(idx) {
						break
					}
				}
			}
			for start := 0; start < 15; start++ {
				if at(i, start-1) == 0 {
					walk(start, start, dawg, false, 0, 0, false)
				}
			}
			return found
		}
		// The lines don't depend on each other: work on a few at once.
		var lines [15][]worstBingo
		var next atomic.Int64
		var wg sync.WaitGroup
		for k := 0; k < min(6, champWorkerCount()); k++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := int(next.Add(1)) - 1; i < 15; i = int(next.Add(1)) - 1 {
					lines[i] = oneLine(i)
				}
			}()
		}
		wg.Wait()
		for _, found := range lines {
			for _, b := range found {
				b.racks = racksOf[b.need]
				if b.racks == nil {
					b.racks = racksThatSpell(b.need, &pool, rackIDs, out)
					racksOf[b.need] = b.racks
				}
				if b.racks.ways > 0 {
					out.bingos = append(out.bingos, b)
				}
			}
		}
	}
	sort.SliceStable(out.bingos, func(x, y int) bool {
		a, b := &out.bingos[x], &out.bingos[y]
		if a.score != b.score {
			return a.score > b.score
		}
		return a.racks.ways > b.racks.ways
	})
	return out
}

// racksThatSpell lists the racks that spell these 7 letters: with the real
// tiles, or a blank or two in place of any of them.
func racksThatSpell(need [7]byte, pool *[27]int, ids map[[7]byte]int32, list *worstCaseList) *bingoRacks {
	r := &bingoRacks{}
	seen := map[[7]byte]bool{}
	add := func(rack [7]byte) {
		sort.Slice(rack[:], func(x, y int) bool { return rack[x] < rack[y] })
		if seen[rack] {
			return
		}
		seen[rack] = true
		id, ok := ids[rack]
		if !ok {
			ways := 1.0
			for x := 0; x < 7; {
				y := x
				for y < 7 && rack[y] == rack[x] {
					y++
				}
				ways *= drawWays(pool[rack[x]], y-x)
				x = y
			}
			id = int32(len(list.ways))
			list.ways = append(list.ways, ways)
			ids[rack] = id
		}
		if list.ways[id] > 0 {
			r.ids = append(r.ids, id)
			r.ways += list.ways[id]
		}
	}
	add(need)
	if pool[0] >= 1 {
		for x := 0; x < 7; x++ {
			one := need
			one[x] = 0
			add(one)
			if pool[0] >= 2 {
				for y := x + 1; y < 7; y++ {
					two := one
					two[y] = 0
					add(two)
				}
			}
		}
	}
	return r
}

// --- The endpoint ---------------------------------------------------------------

// WorstCaseSpot narrows the list: bingos running along a row or column, or
// bingos covering all of some squares.
type WorstCaseSpot struct {
	Mode  string   `json:"mode"` // "row", "column" or "cells"
	Index int      `json:"index"`
	Cells [][2]int `json:"cells"`
}

func (s *WorstCaseSpot) matches(b *worstBingo) bool {
	switch s.Mode {
	case "row":
		return !b.down && b.line() == s.Index
	case "column":
		return b.down && b.line() == s.Index
	case "cells":
		for _, c := range s.Cells {
			found := false
			for _, q := range b.squares {
				found = found || int(q) == c[0]*15+c[1]
			}
			if !found {
				return false
			}
		}
	}
	return true
}

type WorstCaseRequest struct {
	Board   [][]string     `json:"board"`  // after your move
	Unseen  string         `json:"unseen"` // the bag plus the opponent's rack
	Lexicon string         `json:"lexicon,omitempty"`
	Spot    *WorstCaseSpot `json:"spot,omitempty"`
	Sort    string         `json:"sort,omitempty"` // "points" (default) or "chance"
}

type WorstCaseTile struct {
	Row     int    `json:"row"`
	Col     int    `json:"col"`
	Letter  string `json:"letter"`
	IsBlank bool   `json:"isBlank,omitempty"`
}

type WorstCaseMove struct {
	Position string          `json:"position"`
	Word     string          `json:"word"`
	Score    int             `json:"score"`
	Chance   float64         `json:"chance"` // 0-1
	Tiles    []WorstCaseTile `json:"tiles"`  // the new ones
}

type WorstCaseResponse struct {
	Moves    []WorstCaseMove `json:"moves"` // the first worstCaseShown
	Possible int             `json:"possible"`
	// Chance the opponent holds at least one of them, 0-1.
	Chance float64 `json:"chance"`
}

const (
	worstCaseShown    = 100
	worstCaseCacheTTL = 10 * time.Minute
	worstCaseCacheMax = 8 // the early-game lists run to 200,000 bingos
)

type worstCaseEntry struct {
	once sync.Once
	list *worstCaseList
	at   time.Time
}

var (
	worstCaseMu    sync.Mutex
	worstCaseCache = map[[32]byte]*worstCaseEntry{}
	worstCaseSlots = make(chan struct{}, 2)
)

// worstCaseFor returns the position's list, working it out once.
func worstCaseFor(key [32]byte, build func() *worstCaseList) *worstCaseList {
	worstCaseMu.Lock()
	now := time.Now()
	e := worstCaseCache[key]
	if e == nil {
		var oldest [32]byte
		var oldestAt time.Time
		for k, v := range worstCaseCache {
			if now.Sub(v.at) > worstCaseCacheTTL {
				delete(worstCaseCache, k)
			} else if oldestAt.IsZero() || v.at.Before(oldestAt) {
				oldest, oldestAt = k, v.at
			}
		}
		if len(worstCaseCache) >= worstCaseCacheMax {
			delete(worstCaseCache, oldest)
		}
		e = &worstCaseEntry{}
		worstCaseCache[key] = e
	}
	e.at = now
	worstCaseMu.Unlock()
	e.once.Do(func() {
		worstCaseSlots <- struct{}{}
		defer func() { <-worstCaseSlots }()
		e.list = build()
	})
	return e.list
}

func worstCaseHandler(w http.ResponseWriter, r *http.Request) {
	setCORSHeaders(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req WorstCaseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	req.Unseen = strings.ToUpper(req.Unseen)
	if len(req.Unseen) > 100 {
		http.Error(w, "Too many unseen tiles", http.StatusBadRequest)
		return
	}
	gd, lexiconName, err := resolveLexicon(req.Lexicon)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	bd, _, err := boardFromRequest(gd, req.Board)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	keyBytes, _ := json.Marshal([]any{req.Board, req.Unseen, lexiconName})
	list := worstCaseFor(sha256.Sum256(keyBytes), func() *worstCaseList { return findBingos(gd, bd, req.Unseen) })
	if list == nil {
		http.Error(w, "Could not work that out", http.StatusInternalServerError)
		return
	}

	resp := WorstCaseResponse{Moves: []WorstCaseMove{}}
	held := make([]bool, len(list.ways))
	ways := 0.0
	var picked []*worstBingo
	for i := range list.bingos {
		b := &list.bingos[i]
		if req.Spot != nil && !req.Spot.matches(b) {
			continue
		}
		picked = append(picked, b)
		for _, id := range b.racks.ids {
			if !held[id] {
				held[id] = true
				ways += list.ways[id]
			}
		}
	}
	resp.Possible = len(picked)
	if list.total > 0 {
		resp.Chance = math.Min(1, ways/list.total)
	}
	if req.Sort == "chance" {
		sort.SliceStable(picked, func(x, y int) bool { return picked[x].racks.ways > picked[y].racks.ways })
	}
	for _, b := range picked[:min(len(picked), worstCaseShown)] {
		m := WorstCaseMove{
			Position: positionLabel(b.row, b.col, b.down), Word: b.word, Score: b.score, Chance: b.racks.ways / list.total,
		}
		for x, q := range b.squares {
			l := b.letters[x]
			m.Tiles = append(m.Tiles, WorstCaseTile{Row: int(q / 15), Col: int(q % 15), Letter: strings.ToUpper(string(l)), IsBlank: l >= 'a'})
		}
		resp.Moves = append(resp.Moves, m)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}
