package main

import (
	"bytes"
	"encoding/json"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// go test -run TestMini -v

const miniTiles = "AAAAABCDDDEEEEEEEFGGHIIIIJKLLMNNNNOOOOPRRRSSSTTTTUUVWXYZ?"

// The mockup's bonus squares: one corner's worth, mirrored to all four.
func miniPremiums() []PremiumSquare {
	seen := map[[2]int]bool{}
	var out []PremiumSquare
	for _, s := range []struct {
		r, c int
		t    string
	}{{0, 0, "TWS"}, {2, 2, "DWS"}, {0, 5, "DWS"}, {5, 5, "DWS"}, {1, 3, "TLS"}, {4, 4, "TLS"}, {3, 3, "DLS"}, {2, 5, "DLS"}} {
		for _, p := range [][2]int{{s.r, s.c}, {s.c, s.r}} {
			for _, q := range [][2]int{p, {10 - p[0], p[1]}, {p[0], 10 - p[1]}, {10 - p[0], 10 - p[1]}} {
				if !seen[q] {
					seen[q] = true
					out = append(out, PremiumSquare{Row: q[0], Col: q[1], Type: s.t})
				}
			}
		}
	}
	return out
}

func emptyCells(n int) [][]string {
	b := make([][]string, n)
	for i := range b {
		b[i] = make([]string, n)
	}
	return b
}

func post(t *testing.T, h http.HandlerFunc, body any) (int, []byte) {
	t.Helper()
	b, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b)))
	return rec.Code, rec.Body.Bytes()
}

// checkPlay works out a play's words and score from scratch, without the
// move generator, so a mistake there can't hide.
func checkPlay(t *testing.T, cells [][]string, prem map[[2]int]string, m Move) []string {
	t.Helper()
	n := len(cells)
	value := map[string]int{}
	for v, ls := range map[int]string{1: "AEIOULNSTR", 2: "DG", 3: "BCMP", 4: "FHVWY", 5: "K", 8: "JX", 10: "QZ"} {
		for _, l := range ls {
			value[string(l)] = v
		}
	}
	laid := map[[2]int]MoveTile{}
	for _, x := range m.Tiles {
		if x.Row < 0 || x.Col < 0 || x.Row >= n || x.Col >= n {
			t.Fatalf("%s %s is off the board", m.Position, m.Word)
		}
		if x.IsNew {
			if cells[x.Row][x.Col] != "" {
				t.Fatalf("%s %s covers a tile", m.Position, m.Word)
			}
			laid[[2]int{x.Row, x.Col}] = x
		}
	}
	at := func(r, c int) (string, int) {
		if r < 0 || c < 0 || r >= n || c >= n {
			return "", 0
		}
		if x, ok := laid[[2]int{r, c}]; ok {
			if x.IsBlank {
				return x.Letter, 0
			}
			return x.Letter, value[x.Letter]
		}
		l := cells[r][c]
		return strings.ToUpper(l), value[l] // a lowercase blank is worth 0
	}
	total := 0
	var words []string
	run := func(r, c, dr, dc int) {
		for l, _ := at(r-dr, c-dc); l != ""; l, _ = at(r-dr, c-dc) {
			r, c = r-dr, c-dc
		}
		w, sum, mult := "", 0, 1
		for l, v := at(r, c); l != ""; l, v = at(r, c) {
			if _, isNew := laid[[2]int{r, c}]; isNew {
				switch prem[[2]int{r, c}] {
				case "DLS":
					v *= 2
				case "TLS":
					v *= 3
				case "DWS":
					mult *= 2
				case "TWS":
					mult *= 3
				}
			}
			w, sum = w+l, sum+v
			r, c = r+dr, c+dc
		}
		if len(w) > 1 {
			words, total = append(words, w), total+sum*mult
		}
	}
	dr, dc := 0, 1
	if m.Direction == "down" {
		dr, dc = 1, 0
	}
	run(m.Tiles[0].Row, m.Tiles[0].Col, dr, dc)
	for p := range laid {
		run(p[0], p[1], dc, dr)
	}
	if len(laid) == 7 {
		total += 50
	}
	if total != m.Score {
		t.Fatalf("%s %s: engine says %d, by hand %d", m.Position, m.Word, m.Score, total)
	}
	for _, w := range words {
		if v, _ := resolveAndCheck(w); !v {
			t.Fatalf("%s %s makes %s", m.Position, m.Word, w)
		}
	}
	return words
}

func resolveAndCheck(w string) (bool, error) {
	rec := httptest.NewRecorder()
	b, _ := json.Marshal(ValidateWordRequest{Word: w})
	validateWordHandler(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b)))
	var r ValidateWordResponse
	err := json.Unmarshal(rec.Body.Bytes(), &r)
	return r.IsValid, err
}

func miniSetup(t *testing.T) {
	t.Helper()
	if lexica == nil {
		if err := initService(); err != nil {
			t.Fatal(err)
		}
	}
	logMoveCounts = false
	t.Cleanup(func() { logMoveCounts = true })
}

// Whole games on the 11x11 board through the two endpoints. Every move on
// offer is checked (score, words, on the board), and every bot play.
func TestMiniGames(t *testing.T) {
	miniSetup(t)
	prems := miniPremiums()
	prem := map[[2]int]string{}
	for _, p := range prems {
		prem[[2]int{p.Row, p.Col}] = p.Type
	}
	moves, uncommon, plays, outs := 0, 0, 0, 0
	for g := 0; g < 6; g++ {
		rng := rand.New(rand.NewSource(int64(g)))
		bag := strings.Split(miniTiles, "")
		rng.Shuffle(len(bag), func(i, j int) { bag[i], bag[j] = bag[j], bag[i] })
		racks := []string{strings.Join(bag[:7], ""), strings.Join(bag[7:14], "")}
		bag = bag[14:]
		cells := emptyCells(11)
		for turn, passes := 0, 0; passes < 2; turn++ {
			p := turn % 2
			base := GenerateMovesRequest{Rack: racks[p], Board: cells, PremiumSquares: prems, TopN: 100000, TileSet: miniTiles, PoolSize: len(bag)}
			code, body := post(t, generateMovesHandler, base)
			if code != 200 {
				t.Fatalf("%d %s", code, body)
			}
			var all GenerateMovesResponse
			json.Unmarshal(body, &all)
			everyWord := map[string]bool{}
			for _, m := range all.Moves {
				if m.IsExchange {
					continue
				}
				moves++
				ok := true
				for _, w := range checkPlay(t, cells, prem, m) {
					ok = ok && commonWords[w]
				}
				if ok {
					everyWord[playKey(m)] = true
				} else {
					uncommon++
				}
				// With the bag empty, going out is worth twice their tiles.
				if len(bag) == 0 && m.Leave == "" {
					outs++
					if want := float64(m.Score + 2*rackPointValue(racks[1-p])); m.TotalValue != want {
						t.Fatalf("going out with %s: %v, want %v", m.Word, m.TotalValue, want)
					}
				}
			}
			base.CommonWordsOnly, base.PoolSize = true, 0
			_, body = post(t, generateMovesHandler, base)
			var common GenerateMovesResponse
			json.Unmarshal(body, &common)
			if len(common.Moves) != len(everyWord) {
				t.Fatalf("common words: %d moves, want %d", len(common.Moves), len(everyWord))
			}
			ask := MiniBotTurnRequest{Board: cells, PremiumSquares: prems, Rack: racks[p], Share: 0.6, Seed: "day" + string(rune('a'+turn))}
			_, one := post(t, miniBotTurnHandler, ask)
			_, two := post(t, miniBotTurnHandler, ask)
			if !bytes.Equal(one, two) {
				t.Fatal("same seed, different play")
			}
			var bot MiniBotTurnResponse
			json.Unmarshal(one, &bot)
			if bot.Move == nil {
				if len(common.Moves) > 0 {
					t.Fatal("the bot passed with plays to make")
				}
				passes++
				continue
			}
			if !everyWord[playKey(*bot.Move)] {
				t.Fatalf("the bot played %s", bot.Move.Word)
			}
			passes = 0
			plays++
			next := emptyCells(11)
			for r := range cells {
				copy(next[r], cells[r])
			}
			for _, x := range bot.Move.Tiles {
				if x.IsNew {
					next[x.Row][x.Col] = x.Letter
					if x.IsBlank {
						next[x.Row][x.Col] = strings.ToLower(x.Letter)
					}
				}
			}
			cells = next
			racks[p] = bot.Move.Leave
			for len(racks[p]) < 7 && len(bag) > 0 {
				racks[p], bag = racks[p]+bag[0], bag[1:]
			}
			if racks[p] == "" {
				break
			}
		}
	}
	t.Logf("%d moves checked (%d with an uncommon word), %d bot plays, %d going-out plays", moves, uncommon, plays, outs)
	if uncommon == 0 || outs == 0 {
		t.Fatal("the games never tested uncommon words or going out")
	}
}

func TestMiniBoardSizes(t *testing.T) {
	miniSetup(t)
	for n, want := range map[int]int{7: 400, 9: 200, 10: 400, 11: 200, 13: 200, 15: 200, 17: 400} {
		if code, body := post(t, generateMovesHandler, GenerateMovesRequest{Rack: "TRAINED", Board: emptyCells(n)}); code != want {
			t.Errorf("size %d: %d %s", n, code, body)
		}
	}
	lopsided := emptyCells(11)
	lopsided[3] = lopsided[3][:10]
	if code, _ := post(t, generateMovesHandler, GenerateMovesRequest{Rack: "TRAINED", Board: lopsided}); code != 400 {
		t.Error("took a board that isn't square")
	}
	// Everything else stays 15x15 only.
	if code, _ := post(t, botTurnHandler, map[string]any{"rack": "TRAINED", "board": emptyCells(11)}); code != 400 {
		t.Error("/bot-turn took a small board")
	}
}

// Prints /generate-moves answers for fixed 15x15 positions, to compare
// before and after a change: MINI_DUMP=file go test -run TestMiniFullBoardDump
func TestMiniFullBoardDump(t *testing.T) {
	path := os.Getenv("MINI_DUMP")
	if path == "" {
		t.Skip("set MINI_DUMP")
	}
	miniSetup(t)
	var out bytes.Buffer
	for g := 0; g < 4; g++ {
		rng := rand.New(rand.NewSource(int64(100 + g)))
		bag := strings.Split(standardTilePool, "")
		rng.Shuffle(len(bag), func(i, j int) { bag[i], bag[j] = bag[j], bag[i] })
		rack := strings.Join(bag[:7], "")
		bag = bag[7:]
		cells := emptyCells(15)
		for turn := 0; turn < 26 && rack != ""; turn++ {
			req := GenerateMovesRequest{Rack: rack, Board: cells, TopN: 400, PoolSize: max(0, len(bag)-7)}
			if g == 3 {
				req.PremiumSquares = []PremiumSquare{{Row: 7, Col: 3, Type: "TWS"}, {Row: 0, Col: 0, Type: "REGULAR"}}
			}
			_, body := post(t, generateMovesHandler, req)
			out.Write(body)
			var res GenerateMovesResponse
			json.Unmarshal(body, &res)
			if len(res.Moves) == 0 || res.Moves[0].IsExchange {
				break
			}
			m := res.Moves[0]
			for _, x := range m.Tiles {
				if x.IsNew {
					cells[x.Row][x.Col] = x.Letter
					if x.IsBlank {
						cells[x.Row][x.Col] = strings.ToLower(x.Letter)
					}
				}
			}
			rack = m.Leave
			for len(rack) < 7 && len(bag) > 0 {
				rack, bag = rack+bag[0], bag[1:]
			}
		}
	}
	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// playKey tells every play apart, including which tile is the blank.
func playKey(m Move) string {
	b, _ := json.Marshal(m.Tiles)
	return m.Position + string(b)
}
