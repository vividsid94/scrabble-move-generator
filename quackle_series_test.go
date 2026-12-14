package main

// Sid's Quackle series (whiffers WINNY_TUNING.md): Sid plays Winny's seat in
// desktop Quackle against Speedy Player and saves GCGs. This replays every
// one of Sid's moves: it rebuilds the position, sims the candidate table
// (same sims as Winny), and compares Sid's move with Wally's #1, W0.6 and
// sid10.
//
//	QS_DIR=C:/Users/Sid/Desktop/speedy QS_OUT=out.md [QS_ONLY=g13] [QS_JSON=out.jsonl] \
//	go test -count=1 -run TestQuackleSeries -timeout 0

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
)

const qsMe = "Sid"

type qsMove struct {
	who, rack, pos, word string
	exch                 string // tiles exchanged ("" = not an exchange)
	pass, end            bool
	total                int
}

func qsParse(file string) ([]qsMove, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []qsMove
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if !strings.HasPrefix(line, ">") {
			continue
		}
		parts := strings.Fields(line)
		mv := qsMove{who: strings.TrimSuffix(parts[0][1:], ":")}
		mv.total, _ = strconv.Atoi(parts[len(parts)-1])
		switch {
		case strings.HasPrefix(parts[1], "("):
			mv.end = true
		case len(parts) >= 4 && parts[2] == "-":
			mv.rack, mv.pass = parts[1], true
		case len(parts) >= 4 && strings.HasPrefix(parts[2], "-"):
			mv.rack, mv.exch = parts[1], sortLeaveString(parts[2][1:])
		case len(parts) >= 5:
			mv.rack, mv.pos, mv.word = parts[1], parts[2], parts[3]
		default:
			return nil, fmt.Errorf("%s: can't read %q", file, line)
		}
		out = append(out, mv)
	}
	return out, sc.Err()
}

// qsBoard places moves[:n] on a fresh board; unseen = everything not on the
// board and not in rack.
func qsBoard(moves []qsMove, n int, rack string) (*board.GameBoard, []rune, error) {
	var grid [15][15]rune
	for _, mv := range moves[:n] {
		if mv.pos == "" {
			continue
		}
		pos := mv.pos
		var row, col int
		down := pos[0] >= 'A' && pos[0] <= 'O'
		if down {
			col = int(pos[0] - 'A')
			row, _ = strconv.Atoi(pos[1:])
		} else {
			col = int(pos[len(pos)-1] - 'A')
			row, _ = strconv.Atoi(pos[:len(pos)-1])
		}
		row--
		for k, ch := range mv.word {
			r, c := row, col+k
			if down {
				r, c = row+k, col
			}
			if ch != '.' {
				grid[r][c] = ch
			}
		}
	}
	bd := board.MakeBoard(board.CrosswordGameBoard)
	pool := map[rune]int{}
	for _, r := range standardTilePool {
		pool[r]++
	}
	played := 0
	for r := 0; r < 15; r++ {
		for c := 0; c < 15; c++ {
			ch := grid[r][c]
			if ch == 0 {
				continue
			}
			ml, err := alph.Val(string(ch))
			if err != nil {
				return nil, nil, fmt.Errorf("letter %q: %v", ch, err)
			}
			bd.SetLetter(r, c, ml)
			played++
			if ch >= 'a' && ch <= 'z' {
				pool['?']--
			} else {
				pool[ch]--
			}
		}
	}
	for _, r := range rack {
		pool[r]--
	}
	var unseen []rune
	for r, k := range pool {
		if k < 0 {
			return nil, nil, fmt.Errorf("tile %c count %d", r, k)
		}
		for i := 0; i < k; i++ {
			unseen = append(unseen, r)
		}
	}
	sort.Slice(unseen, func(i, j int) bool { return unseen[i] < unseen[j] })
	bd.TestSetTilesPlayed(played)
	cross_set.GenAllCrossSets(bd, lexica[defaultLexicon], ld)
	bd.UpdateAllAnchors()
	return bd, unseen, nil
}

func qsDesc(c champChoice) string {
	switch c.kind {
	case champExchange:
		return "exch " + c.exch
	case champPass:
		return "pass"
	}
	return strings.TrimSpace(c.m.ShortDescription())
}

func qsSame(c champChoice, mv qsMove) bool {
	if mv.exch != "" {
		return c.kind == champExchange && sortLeaveString(c.exch) == mv.exch
	}
	if c.kind != champPlay {
		return false
	}
	return qsDesc(c) == mv.pos+" "+mv.word
}

type qsCand struct {
	Move     string  `json:"move"`
	Rank     int     `json:"rank"` // Wally's equity rank, 1 = Wally's move
	Score    int     `json:"score"`
	Equity   float64 `json:"equity"`
	OppAvg   float64 `json:"oppAvg"`
	BingoPct float64 `json:"bingoPct"`
}

type qsRow struct {
	Game      string   `json:"game"`
	Turn      int      `json:"turn"`
	Rack      string   `json:"rack"`
	Me        int      `json:"me"`
	Opp       int      `json:"opp"`
	Bag       int      `json:"bag"`
	Sid       string   `json:"sid"`
	SidRank   int      `json:"sidRank"` // 0 = not found among our moves
	Wally     string   `json:"wally"`
	W06       string   `json:"w06"`
	Sid10     string   `json:"sid10"`
	Sid10Rule string   `json:"sid10Rule"`
	Table     []qsCand `json:"table"`
}

func TestQuackleSeries(t *testing.T) {
	dir := os.Getenv("QS_DIR")
	if dir == "" {
		t.Skip("set QS_DIR")
	}
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd := lexica[defaultLexicon]
	files, _ := filepath.Glob(filepath.Join(dir, "*.gcg"))
	sort.Slice(files, func(i, j int) bool {
		a, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(filepath.Base(files[i]), "g"), ".gcg"))
		b, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(filepath.Base(files[j]), "g"), ".gcg"))
		return a < b
	})
	only := os.Getenv("QS_ONLY")
	var rows []qsRow
	var jsonOut *os.File
	if p := os.Getenv("QS_JSON"); p != "" {
		jsonOut, _ = os.Create(p)
		defer jsonOut.Close()
	}
	for _, file := range files {
		game := strings.TrimSuffix(filepath.Base(file), ".gcg")
		if only != "" && game != only {
			continue
		}
		moves, err := qsParse(file)
		if err != nil {
			t.Fatal(err)
		}
		scores := map[string]int{}
		turn := 0
		for i, mv := range moves {
			if mv.end {
				break
			}
			if mv.who != qsMe {
				scores[mv.who] = mv.total
				continue
			}
			turn++
			me := scores[qsMe]
			opp := 0
			for who, s := range scores {
				if who != qsMe {
					opp = s
				}
			}
			scores[qsMe] = mv.total
			bd, unseen, err := qsBoard(moves, i, mv.rack)
			if err != nil {
				t.Fatalf("%s turn %d: %v", game, turn, err)
			}
			bag := len(unseen) - 7
			if bag < 0 {
				bag = 0
			}
			row := qsRow{Game: game, Turn: turn, Rack: mv.rack, Me: me, Opp: opp, Bag: bag}
			switch {
			case mv.pass:
				row.Sid = "pass"
			case mv.exch != "":
				row.Sid = "exch " + mv.exch
			default:
				row.Sid = mv.pos + " " + mv.word
			}
			start := time.Now()
			if bag == 0 {
				cands := champCandidates(gd, bd, mv.rack, 0)
				if len(cands) > 0 {
					row.Wally = qsDesc(cands[0])
				}
				for k, c := range cands {
					if qsSame(c, mv) {
						row.SidRank = k + 1
						break
					}
				}
				rows = append(rows, row)
				continue
			}
			cands := champCandidates(gd, bd, mv.rack, bag)
			if len(cands) == 0 {
				continue
			}
			row.Wally = qsDesc(cands[0])
			sidIdx := -1
			for k, c := range cands {
				if qsSame(c, mv) {
					sidIdx = k
					break
				}
			}
			row.SidRank = sidIdx + 1
			// Table: Wally's top 10 within 25 equity, plus Sid's move.
			var pool []champChoice
			var ranks []int
			for k, c := range cands {
				if c.total < cands[0].total-25 || len(pool) >= 10 {
					break
				}
				pool = append(pool, c)
				ranks = append(ranks, k+1)
			}
			if sidIdx >= len(pool) {
				pool = append(pool, cands[sidIdx])
				ranks = append(ranks, sidIdx+1)
			}
			rng := rand.New(rand.NewSource(int64(len(rows) + 1)))
			stats := winnyDefense(gd, bd, pool, unseen, bag, 1000, rng)
			for k, s := range stats {
				row.Table = append(row.Table, qsCand{
					Move: qsDesc(s.choice), Rank: ranks[k], Score: s.choice.score,
					Equity: round2(s.choice.total), OppAvg: round2(s.AvgReply), BingoPct: round2(s.BingoPct),
				})
			}
			// W0.6 from the same sims (winnyPick's rule).
			weight, maxBehind := winnyTilt(winnyDefault, me-opp, bag)
			row.W06 = row.Wally
			if weight > 0 {
				best := -1e9
				for k, s := range stats {
					if ranks[k] > winnyDefault.Candidates || s.choice.total < cands[0].total-maxBehind {
						continue
					}
					v := s.choice.total - weight*(s.AvgReply+winnyDefault.BingoWeight*s.BingoPct)
					if v > best {
						best, row.W06 = v, qsDesc(s.choice)
					}
				}
			}
			cfg := winnyDefault
			cfg.Algo, cfg.FirstTurn = "sid10", turn == 1
			st := winnyPick(gd, bd, mv.rack, unseen, me, opp, bag, 0, cfg, rand.New(rand.NewSource(int64(len(rows)+7))))
			row.Sid10, row.Sid10Rule = qsDesc(st.choice), st.rule
			t.Logf("%s t%d %s: Sid %s (rank %d) | Wally %s | W0.6 %s | sid10 %s [%s] %.1fs",
				game, turn, mv.rack, row.Sid, row.SidRank, row.Wally, row.W06, row.Sid10, row.Sid10Rule, time.Since(start).Seconds())
			rows = append(rows, row)
			if jsonOut != nil {
				b, _ := json.Marshal(row)
				jsonOut.Write(append(b, '\n'))
			}
		}
	}
	if p := os.Getenv("QS_OUT"); p != "" {
		b, _ := json.MarshalIndent(rows, "", " ")
		os.WriteFile(p, b, 0o644)
	}
}
