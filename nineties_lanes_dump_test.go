package main

// TestNinetiesLaneDump lists every 7- and 8-letter lane 90s Wally's board
// openness counts on hand-typed boards (PROBE_BOARDS, same format as
// TestDynamicLeavesBoards), as JSON for a viewer page (LANES_OUT). The lane
// rules mirror sevenLetterLaneWords / eightLetterLaneWords exactly, and the
// test fails if the totals don't match theirs.
//
//   PROBE_BOARDS=C:/path/boards.txt LANES_OUT=C:/path/lanes.json go test -run TestNinetiesLaneDump -v

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
)

type dumpLane struct {
	Kind    int      `json:"kind"` // 7 or 8
	Down    bool     `json:"down"`
	Squares [][2]int `json:"squares"` // row, col of every square in the play
	Key     [2]int   `json:"key"`     // the anchor (7s) or the floater tile (8s)
	Words   int      `json:"words"`   // NWL23 words that fit (the lane's weight)
}

type dumpBoard struct {
	Name     string     `json:"name"`
	Rows     []string   `json:"rows"`
	Lanes    []dumpLane `json:"lanes"`
	Seven    float64    `json:"seven"`
	Eight    float64    `json:"eight"`
	Openness float64    `json:"openness"`
	Words7   int        `json:"words7"`
	Words8   int        `json:"words8"`
}

func dumpSevenLanes(bd *board.GameBoard, down bool) (lanes []dumpLane) {
	at := func(line, i int) (int, int) {
		if down {
			return i, line
		}
		return line, i
	}
	besideOccupied := func(line, i int) bool {
		for _, d := range []int{-1, 1} {
			if l := line + d; l >= 0 && l < boardSize {
				r, c := at(l, i)
				if occupied(bd, r, c) {
					return true
				}
			}
		}
		return false
	}
	crossDir := board.VerticalDirection
	if down {
		crossDir = board.HorizontalDirection
	}
	for line := 0; line < boardSize; line++ {
		for anchor := 0; anchor < boardSize; anchor++ {
			r, c := at(line, anchor)
			if occupied(bd, r, c) || !besideOccupied(line, anchor) {
				continue
			}
			cs := bd.GetCrossSet(r, c, crossDir)
			if cs == 0 {
				continue
			}
			for start := anchor - 6; start <= anchor; start++ {
				end := start + 6
				if start < 0 || end >= boardSize {
					continue
				}
				if start > 0 {
					if br, bc := at(line, start-1); occupied(bd, br, bc) {
						continue
					}
				}
				if end < boardSize-1 {
					if ar, ac := at(line, end+1); occupied(bd, ar, ac) {
						continue
					}
				}
				free := true
				for i := start; i <= end && free; i++ {
					sr, sc := at(line, i)
					if occupied(bd, sr, sc) || (i != anchor && besideOccupied(line, i)) {
						free = false
					}
				}
				if !free {
					continue
				}
				l := dumpLane{Kind: 7, Down: down, Key: [2]int{r, c}, Words: anchorWords(cs, anchor-start)}
				for i := start; i <= end; i++ {
					sr, sc := at(line, i)
					l.Squares = append(l.Squares, [2]int{sr, sc})
				}
				lanes = append(lanes, l)
			}
		}
	}
	return lanes
}

func dumpEightLanes(bd *board.GameBoard, down bool) (lanes []dumpLane) {
	at := func(line, i int) (int, int) {
		if down {
			return i, line
		}
		return line, i
	}
	besideOccupied := func(line, i int) bool {
		for _, d := range []int{-1, 1} {
			if l := line + d; l >= 0 && l < boardSize {
				r, c := at(l, i)
				if occupied(bd, r, c) {
					return true
				}
			}
		}
		return false
	}
	for line := 0; line < boardSize; line++ {
		for start := 0; start < boardSize; start++ {
			if start > 0 {
				r, c := at(line, start-1)
				if occupied(bd, r, c) {
					continue
				}
			}
			newSquares, tilesInside, besideCount := 0, 0, 0
			floaterAt := -1
			end := start
			for ; end < boardSize && newSquares < 7; end++ {
				r, c := at(line, end)
				if occupied(bd, r, c) {
					tilesInside++
					floaterAt = end
					continue
				}
				newSquares++
				if besideOccupied(line, end) {
					besideCount++
				}
			}
			if newSquares < 7 {
				break
			}
			for end < boardSize {
				r, c := at(line, end)
				if !occupied(bd, r, c) {
					break
				}
				tilesInside++
				floaterAt = end
				end++
			}
			if besideCount > 0 || tilesInside != 1 {
				continue
			}
			r, c := at(line, floaterAt)
			letter := letterIndex(bd, r, c)
			if letter < 0 {
				continue
			}
			l := dumpLane{Kind: 8, Down: down, Key: [2]int{r, c}, Words: nwl23EightLetterCounts[letter][floaterAt-start]}
			for i := start; i < end; i++ {
				sr, sc := at(line, i)
				l.Squares = append(l.Squares, [2]int{sr, sc})
			}
			lanes = append(lanes, l)
		}
	}
	return lanes
}

func TestNinetiesLaneDump(t *testing.T) {
	path, out := os.Getenv("PROBE_BOARDS"), os.Getenv("LANES_OUT")
	if path == "" || out == "" {
		t.Skip("set PROBE_BOARDS and LANES_OUT")
	}
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd, _, err := resolveLexicon("")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var boards []dumpBoard
	for _, block := range strings.Split(strings.ReplaceAll(strings.TrimSpace(string(raw)), "\r\n", "\n"), "\n\n") {
		lines := strings.Split(strings.TrimSpace(block), "\n")
		name, rows := lines[0], lines[1:]
		bd := board.MakeBoard(board.CrosswordGameBoard)
		played := 0
		for r, row := range rows {
			for c, ch := range row {
				if ch == '.' {
					continue
				}
				ml, err := alph.Val(string(ch))
				if err != nil {
					t.Fatalf("%s: bad tile %q", name, ch)
				}
				bd.SetLetter(r, c, ml)
				played++
			}
		}
		bd.TestSetTilesPlayed(played)
		cross_set.GenAllCrossSets(bd, gd, ld)
		bd.UpdateAllAnchors()

		db := dumpBoard{Name: name, Rows: rows}
		for _, down := range []bool{false, true} {
			db.Lanes = append(db.Lanes, dumpSevenLanes(bd, down)...)
		}
		for _, down := range []bool{false, true} {
			db.Lanes = append(db.Lanes, dumpEightLanes(bd, down)...)
		}
		for _, l := range db.Lanes {
			if l.Kind == 7 {
				db.Words7 += l.Words
			} else {
				db.Words8 += l.Words
			}
		}
		// Every lane summed = the old counting; best lane per spot = 90s Wally now.
		opennessEveryWindow = true
		want7 := sevenLetterLaneWords(bd, false) + sevenLetterLaneWords(bd, true)
		want8 := eightLetterLaneWords(bd, false) + eightLetterLaneWords(bd, true)
		opennessEveryWindow = false
		if db.Words7 != want7 || db.Words8 != want8 {
			t.Fatalf("%s: dump %d/%d words, 90s Wally (every lane) %d/%d", name, db.Words7, db.Words8, want7, want8)
		}
		if once, now := opennessOncePerSpot(bd), boardOpenness(bd); math.Abs(once-now) > 1e-9 {
			t.Fatalf("%s: best lane per spot %.4f, 90s Wally %.4f", name, once, now)
		}
		db.Seven, db.Eight, db.Openness = sevenLetterOpenness(bd), eightLetterOpenness(bd), boardOpenness(bd)
		n7, n8 := 0, 0
		for _, l := range db.Lanes {
			if l.Kind == 7 {
				n7++
			} else {
				n8++
			}
		}
		t.Logf("%s: %d seven-letter lanes, %d eight-letter lanes; openness %.3f (7s %.3f + 8s %.3f)", name, n7, n8, db.Openness, db.Seven, db.Eight)
		boards = append(boards, db)
	}
	j, _ := json.Marshal(boards)
	if err := os.WriteFile(out, j, 0o644); err != nil {
		t.Fatal(err)
	}
}

// opennessOncePerSpot: board openness with each hook spot (7s) and each
// floater (8s) counted once, by its best window, instead of once per window.
func opennessOncePerSpot(bd *board.GameBoard) float64 {
	best := map[string]int{}
	var lanes []dumpLane
	for _, down := range []bool{false, true} {
		lanes = append(lanes, dumpSevenLanes(bd, down)...)
		lanes = append(lanes, dumpEightLanes(bd, down)...)
	}
	for _, l := range lanes {
		k := fmt.Sprint(l.Kind, l.Key, l.Down)
		if l.Words > best[k] {
			best[k] = l.Words
		}
	}
	w7, w8 := 0, 0
	for k, w := range best {
		if k[0] == '7' {
			w7 += w
		} else {
			w8 += w
		}
	}
	return float64(w7)/25473 + float64(w8)/31736
}
