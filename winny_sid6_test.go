package main

import (
	"bufio"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/cross_set"
)

// gcgPosition (Winny tuning tests) rebuilds the position before the Winny move whose rack is
// rack (first match) in a test GCG: board, rack, unseen, scores.
func gcgPosition(t *testing.T, file, rack string) (*board.GameBoard, []rune, int, int) {
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var grid [15][15]rune
	scores := map[string]int{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, ">") {
			continue
		}
		parts := strings.Fields(line)
		who := strings.TrimSuffix(parts[0][1:], ":")
		if who == "Winny" && parts[1] == rack {
			break
		}
		if len(parts) >= 5 && !strings.HasPrefix(parts[2], "-") && !strings.HasPrefix(parts[2], "(") {
			pos, word := parts[2], parts[3]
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
			for k, ch := range word {
				r, c := row, col+k
				if down {
					r, c = row+k, col
				}
				if ch != '.' {
					grid[r][c] = ch
				}
			}
		}
		total, _ := strconv.Atoi(parts[len(parts)-1])
		scores[who] = total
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
				t.Fatalf("letter %q: %v", ch, err)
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
	for r, n := range pool {
		for i := 0; i < n; i++ {
			unseen = append(unseen, r)
		}
	}
	sort.Slice(unseen, func(i, j int) bool { return unseen[i] < unseen[j] })
	bd.TestSetTilesPlayed(played)
	cross_set.GenAllCrossSets(bd, lexica[defaultLexicon], ld)
	bd.UpdateAllAnchors()
	return bd, unseen, scores["Winny"], scores["Wally"]
}

// Sid's game 19 positions (sid5, 2026-12-12): sid6 plays the points move.
func TestSid6ClosedBoard(t *testing.T) {
	sid9Game21(t)
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	gd := lexica[defaultLexicon]
	for _, c := range []struct{ rack, want string }{
		{"ADEILRV", "M9 VERDI."},
		{"ADELRSA", "B11 S.RA"},
		{"DERETAD", "B11 T.RD"},
		{"ERRTOLS", "I5 T..R"}, // TAHR 24, not BIRO 14
	} {
		bd, unseen, me, opp := gcgPosition(t, "testdata/winny-game19.gcg", c.rack)
		turn := winnyPick(gd, bd, c.rack, unseen, me, opp, len(unseen)-7, 0, WinnyConfig{Sims: 1000, Algo: "sid9"}, rand.New(rand.NewSource(5)))
		got := strings.TrimSpace(turn.choice.m.ShortDescription())
		if got != c.want {
			t.Errorf("%s: played %s (%s), want %s", c.rack, got, turn.rule, c.want)
		} else {
			t.Logf("%s: %s (%s)", c.rack, got, turn.rule)
		}
	}
}

// Game 21 (sid8): RE, not DERE (sid9's opponent-average check).
func sid9Game21(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	bd, unseen, me, opp := gcgPosition(t, "testdata/winny-game21.gcg", "DERTREA")
	turn := winnyPick(lexica[defaultLexicon], bd, "DERTREA", unseen, me, opp, len(unseen)-7, 0, WinnyConfig{Sims: 1000, Algo: "sid9"}, rand.New(rand.NewSource(5)))
	got := strings.TrimSpace(turn.choice.m.ShortDescription())
	if got == "M11 DERE" || turn.rule == "closed board points" {
		t.Errorf("DERTREA: played %s (%s), want no closed-board pick", got, turn.rule)
	} else {
		t.Logf("DERTREA: %s (%s)", got, turn.rule)
	}
}

// Game 22 (sid8): 80 down with 3 in the bag - not SOLO (0% to win).
func TestSid10FarBehind(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	bd, unseen, me, opp := gcgPosition(t, "testdata/winny-game22.gcg", "?LORSCO")
	turn := winnyPick(lexica[defaultLexicon], bd, "?LORSCO", unseen, me, opp, len(unseen)-7, 0, WinnyConfig{Sims: 1000, Algo: "sid10"}, rand.New(rand.NewSource(5)))
	got := strings.TrimSpace(turn.choice.m.ShortDescription())
	if turn.rule != "late: win chance" {
		t.Errorf("?LORSCO (bag 3): rule %q, want late: win chance", turn.rule)
	}
	ok := map[string]bool{"13N LO": true, "13M OR": true, "N12 .CO": true, "5I LO..": true, "H7 ...O": true}
	if !ok[got] {
		t.Errorf("?LORSCO: played %s (%s), want LO/OR/ECO", got, turn.rule)
	} else {
		t.Logf("?LORSCO: %s (%s)", got, turn.rule)
	}
}
