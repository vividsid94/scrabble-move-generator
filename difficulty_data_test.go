package main

// Puzzle difficulty, step 2b (whiffers/PUZZLE_DIFFICULTY_PLAN.md): ranks every
// turn from whiffers-api's scripts/difficulty/turns.mjs with this package's
// own rankMovesForRequest - called directly, on your computer. No HTTP, no
// Railway.
//
//   $env:DIFFICULTY_IN = "../whiffers-api/.local/difficulty/turns.jsonl"
//   go test -run TestBuildDifficultyData -timeout 0 -v .
//
// Optional:
//   DIFFICULTY_OUT    output file (default: positions.jsonl next to the input)
//   DIFFICULTY_LIMIT  only the first N turns (for a timing run)
//
// Keeps only turns where Puzzle Mode would have paused (any of its four
// pause modes, judged on the top 10 moves exactly as /generate-moves does
// for a puzzle), and writes one line per kept turn: whether the player found
// the best move, and details about that best move (the puzzle's answer).
// Skipped without DIFFICULTY_IN, so plain `go test` never runs it.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type difficultyTurn struct {
	G    int      `json:"g"`
	P    *int     `json:"p"`
	R    *float64 `json:"r"`
	Lex  string   `json:"lex"`
	B    string   `json:"b"`
	Rack string   `json:"rack"`
	Pool int      `json:"pool"`
	T    string   `json:"t"`
	S    string   `json:"s"`
	E    bool     `json:"e"`
}

type difficultyPosition struct {
	G   int      `json:"g"`
	P   *int     `json:"p,omitempty"`
	R   *float64 `json:"r,omitempty"`
	Lex string   `json:"lex"`
	// Pause: which puzzle pause modes would have fired here.
	Pause []string `json:"pause"`
	// What the player did: equity lost against the best move (0 = found
	// it, or tied) and its rank (1 = best).
	Loss float64 `json:"loss"`
	Rank int     `json:"rank"`
	// The answer (the best move) and the position around it.
	Answer      string  `json:"answer"`
	Score       int     `json:"score"`
	TopScorer   bool    `json:"topScorer"`   // the answer also scores the most
	ScoreRank   int     `json:"scoreRank"`   // 1 = highest score among plays
	Bingo       bool    `json:"bingo"`
	Exchange    bool    `json:"exchange"`
	NewTiles    int     `json:"newTiles"`
	WordLen     int     `json:"wordLen"`
	ProbRank    int     `json:"probRank,omitempty"` // 7/8 likelihood rank (NWL lists), 0 = none
	CloseRivals int     `json:"closeRivals"`        // other moves within 3 equity
	Gap2        float64 `json:"gap2"`               // equity gap to the second-best move
	Moves       int     `json:"moves"`              // candidates considered
	Pool        int     `json:"pool"`
}

var puzzlePauseModes = []string{"bingo", "only-bingo", "significant-best", "non-bingo-significant"}

func decodeDifficultyBoard(s string) [][]string {
	b := make([][]string, 15)
	for r := 0; r < 15; r++ {
		b[r] = make([]string, 15)
		for c := 0; c < 15; c++ {
			if ch := s[r*15+c]; ch != '.' {
				b[r][c] = string(ch)
			}
		}
	}
	return b
}

func placedSignature(tiles []MoveTile, transpose bool) string {
	parts := make([]string, 0, len(tiles))
	for _, t := range tiles {
		if !t.IsNew {
			continue
		}
		r, c := t.Row, t.Col
		if transpose {
			r, c = c, r
		}
		parts = append(parts, fmt.Sprintf("%d,%d,%s", r, c, strings.ToUpper(t.Letter)))
	}
	sort.Strings(parts)
	return strings.Join(parts, "|")
}

func sortedLetters(s string) string {
	r := []rune(strings.ToUpper(strings.TrimSpace(s)))
	sort.Slice(r, func(i, j int) bool { return r[i] < r[j] })
	return string(r)
}

// gradeDifficultyTurn returns the position line, or nil when a puzzle
// wouldn't have paused here. notFound reports a played move missing from
// the ranked list (shouldn't happen with every move ranked).
func gradeDifficultyTurn(t difficultyTurn) (pos *difficultyPosition, notFound bool, err error) {
	moves, total, _, err := rankMovesForRequest(GenerateMovesRequest{
		Board: decodeDifficultyBoard(t.B), Rack: t.Rack, TopN: math.MaxInt32,
		PoolSize: t.Pool, Lexicon: t.Lex,
	})
	if err != nil || len(moves) == 0 {
		return nil, false, err
	}
	top := moves
	if len(top) > 10 {
		top = top[:10]
	}
	var pause []string
	for _, mode := range puzzlePauseModes {
		if decideGeneratePauseReason(top, mode) != "" {
			pause = append(pause, mode)
		}
	}
	if len(pause) == 0 {
		return nil, false, nil
	}

	matched := -1
	for i, m := range moves {
		if t.T == "x" {
			if m.IsExchange && sortedLetters(strings.TrimPrefix(m.Word, "Exchange ")) == t.S {
				matched = i
				break
			}
			continue
		}
		if !m.IsExchange && (placedSignature(m.Tiles, false) == t.S || (t.E && placedSignature(m.Tiles, true) == t.S)) {
			matched = i
			break
		}
	}
	if matched < 0 {
		return nil, true, nil
	}

	best := moves[0]
	p := &difficultyPosition{
		G: t.G, P: t.P, R: t.R, Lex: t.Lex, Pause: pause,
		Loss: math.Max(0, best.TotalValue-moves[matched].TotalValue), Rank: matched + 1,
		Score: best.Score, Bingo: isBingoWord(best), Exchange: best.IsExchange,
		Moves: total, Pool: t.Pool,
	}
	if best.IsExchange {
		p.Answer = best.Word
	} else {
		p.Answer = moveWord(best)
		p.WordLen = len(best.Tiles)
		for _, tile := range best.Tiles {
			if tile.IsNew {
				p.NewTiles++
			}
		}
		if (p.WordLen == 7 || p.WordLen == 8) && t.Lex != "CSW24" {
			p.ProbRank = bingoProbabilityRank[p.Answer]
		}
		p.ScoreRank = 1
		for _, m := range moves[1:] {
			if !m.IsExchange && m.Score > best.Score {
				p.ScoreRank++
			}
		}
		p.TopScorer = p.ScoreRank == 1
	}
	if len(moves) > 1 {
		p.Gap2 = best.TotalValue - moves[1].TotalValue
	}
	for _, m := range moves[1:] {
		if best.TotalValue-m.TotalValue > 3 {
			break // sorted best-first
		}
		p.CloseRivals++
	}
	return p, false, nil
}

func TestBuildDifficultyData(t *testing.T) {
	in := os.Getenv("DIFFICULTY_IN")
	if in == "" {
		t.Skip("set DIFFICULTY_IN to run (see the file's header)")
	}
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	logMoveCounts = false
	outPath := os.Getenv("DIFFICULTY_OUT")
	if outPath == "" {
		outPath = filepath.Join(filepath.Dir(in), "positions.jsonl")
	}
	limit := envInt("DIFFICULTY_LIMIT", 0)

	inFile, err := os.Open(in)
	if err != nil {
		t.Fatal(err)
	}
	defer inFile.Close()
	outFile, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer outFile.Close()
	w := bufio.NewWriterSize(outFile, 1<<20)
	defer w.Flush()

	turns := make(chan difficultyTurn, 256)
	results := make(chan *difficultyPosition, 256)
	var read, done, kept, notFound, failed atomic.Int64

	go func() {
		defer close(turns)
		sc := bufio.NewScanner(inFile)
		sc.Buffer(make([]byte, 1<<16), 1<<20)
		for sc.Scan() {
			if limit > 0 && int(read.Load()) >= limit {
				return
			}
			var turn difficultyTurn
			if json.Unmarshal(sc.Bytes(), &turn) != nil || len(turn.B) != 225 {
				failed.Add(1)
				continue
			}
			read.Add(1)
			turns <- turn
		}
	}()

	workers := runtime.NumCPU()
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for turn := range turns {
				pos, missing, err := gradeDifficultyTurn(turn)
				switch {
				case err != nil:
					failed.Add(1)
				case missing:
					notFound.Add(1)
				case pos != nil:
					results <- pos
				}
				done.Add(1)
			}
		}()
	}
	go func() { wg.Wait(); close(results) }()

	start := time.Now()
	last := start
	enc := json.NewEncoder(w)
	for pos := range results {
		if err := enc.Encode(pos); err != nil {
			t.Fatal(err)
		}
		kept.Add(1)
		if time.Since(last) > 10*time.Second {
			last = time.Now()
			n := done.Load()
			fmt.Fprintf(os.Stderr, "%d turns graded, %d kept, %.0f/s\n", n, kept.Load(), float64(n)/time.Since(start).Seconds())
		}
	}
	elapsed := time.Since(start)
	t.Logf("%d turns in %s (%.0f/s, %d workers): %d would pause and were kept, %d played moves not found, %d failed -> %s",
		done.Load(), elapsed.Round(time.Second), float64(done.Load())/elapsed.Seconds(), workers,
		kept.Load(), notFound.Load(), failed.Load(), outPath)
}
