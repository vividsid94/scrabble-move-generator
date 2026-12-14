package main

// TestNinetiesHotspotDump lists every play shape 90s Wally's hotspot load
// counts (value above the 25-point baseline) on hand-typed boards
// (PROBE_BOARDS, same format as TestNinetiesLaneDump), as JSON for a viewer
// page (HOTSPOTS_OUT). Mirrors hotspotLoadInDirection exactly and fails if
// the total doesn't match hotspotLoad.
//
//   PROBE_BOARDS=C:/path/boards.txt HOTSPOTS_OUT=C:/path/hotspots.json go test -run TestNinetiesHotspotDump -v

import (
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
)

type dumpShape struct {
	Down     bool     `json:"down"`
	Squares  [][2]int `json:"squares"`  // every square of the play, new or played through
	New      [][2]int `json:"new"`      // squares getting new tiles
	Premiums [][2]int `json:"premiums"` // premium squares among them
	Key      string   `json:"key"`      // the value key that was found
	Value    float64  `json:"value"`    // average score of plays like this
	Load     float64  `json:"load"`     // value - 25
}

type dumpHotspotBoard struct {
	Name     string      `json:"name"`
	Rows     []string    `json:"rows"`
	Shapes   []dumpShape `json:"shapes"`
	Load     float64     `json:"load"`
	Expected float64     `json:"expected"` // opponent's expected next score from the load
}

// hotspotShapeKey mirrors hotspotShapeValue, also returning the key used.
func hotspotShapeKey(bd *board.GameBoard, seq []hotspotSquare, types []string, premiumSquares [][2]int, newTiles int) (string, float64) {
	pattern := hotspotPattern(seq, newTiles)
	base := pattern
	if base == "" && len(types) == 1 {
		base = types[0]
	}
	if base != "" {
		k := base + " · " + hotspotFlags(bd, premiumSquares)
		if v, ok := hotspotFlaggedValues[k]; ok {
			return k, v
		}
	}
	if pattern != "" {
		if v, ok := hotspotPatternValues[pattern]; ok {
			return pattern, v
		}
	}
	return hotspotCombo(types), hotspotComboValue(types)
}

func dumpHotspotShapes(bd *board.GameBoard, down bool) (out []dumpShape) {
	at := func(line, i int) (int, int) {
		if down {
			return i, line
		}
		return line, i
	}
	crossDir := board.VerticalDirection
	if down {
		crossDir = board.HorizontalDirection
	}
	touches := func(line, i int) bool {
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
		for s := 0; s < boardSize; s++ {
			if s > 0 {
				if r, c := at(line, s-1); occupied(bd, r, c) {
					continue
				}
			}
			newTiles, tilesIn, connected := 0, 0, false
			var seq []hotspotSquare
			var types []string
			var premiumSquares, squares, newSq [][2]int
			for e := s; e < boardSize; e++ {
				r, c := at(line, e)
				if occupied(bd, r, c) {
					tilesIn++
					connected = true
					seq = append(seq, hotspotSquare{})
				} else {
					newTiles++
					if newTiles > hotspotMaxNewTiles {
						break
					}
					if bd.GetCrossSet(r, c, crossDir) == 0 {
						break
					}
					if touches(line, e) {
						connected = true
					}
					premium := hotspotPremium(bd, r, c)
					seq = append(seq, hotspotSquare{premium: premium, isNew: true})
					newSq = append(newSq, [2]int{r, c})
					if premium != "" {
						types = append(types, premium)
						premiumSquares = append(premiumSquares, [2]int{r, c})
					}
				}
				squares = append(squares, [2]int{r, c})
				if e+1 < boardSize {
					if nr, nc := at(line, e+1); occupied(bd, nr, nc) {
						continue
					}
				}
				if !connected || newTiles == 0 || newTiles+tilesIn < 2 {
					continue
				}
				if k, v := hotspotShapeKey(bd, seq, types, premiumSquares, newTiles); v > hotspotBaseline {
					out = append(out, dumpShape{Down: down, Squares: append([][2]int(nil), squares...), New: append([][2]int(nil), newSq...),
						Premiums: append([][2]int(nil), premiumSquares...), Key: k, Value: math.Round(v*10) / 10, Load: v - hotspotBaseline})
				}
			}
		}
	}
	return out
}

func TestNinetiesHotspotDump(t *testing.T) {
	path, out := os.Getenv("PROBE_BOARDS"), os.Getenv("HOTSPOTS_OUT")
	if path == "" || out == "" {
		t.Skip("set PROBE_BOARDS and HOTSPOTS_OUT")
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
	var boards []dumpHotspotBoard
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
		db := dumpHotspotBoard{Name: name, Rows: rows}
		for _, down := range []bool{false, true} {
			db.Shapes = append(db.Shapes, dumpHotspotShapes(bd, down)...)
		}
		for _, s := range db.Shapes {
			db.Load += s.Load
		}
		if want := hotspotLoad(bd); math.Abs(want-db.Load) > 1e-6 {
			t.Fatalf("%s: dump load %.3f, 90s Wally %.3f", name, db.Load, want)
		}
		db.Expected = opponentHotspotScore(db.Load)
		t.Logf("%s: %d shapes, load %.1f, opponent expected %.1f", name, len(db.Shapes), db.Load, db.Expected)
		boards = append(boards, db)
	}
	js, _ := json.Marshal(boards)
	if err := os.WriteFile(out, js, 0o644); err != nil {
		t.Fatal(err)
	}
}
