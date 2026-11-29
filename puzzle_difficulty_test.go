package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func tilesFor(word string, newCount int) []MoveTile {
	tiles := make([]MoveTile, len(word))
	for i, ch := range word {
		tiles[i] = MoveTile{Row: 7, Col: i, Letter: string(ch), IsNew: i < newCount}
	}
	return tiles
}

func TestPuzzleDifficultyTableLoads(t *testing.T) {
	d := puzzleDifficultyData
	if d.EasyBelow <= 0 || d.HardFrom <= d.EasyBelow || d.HardFrom >= 1 {
		t.Fatalf("cut-offs look wrong: easy < %v, hard >= %v", d.EasyBelow, d.HardFrom)
	}
	if len(d.Keys) == 0 || len(d.Cells) == 0 || d.BandRate <= 0 {
		t.Fatalf("table is empty: %d keys, %d cells", len(d.Keys), len(d.Cells))
	}
	for k := range d.Cells {
		level, details, ok := strings.Cut(k, "#")
		if !ok || len(level) != 1 || level[0] < '0' || int(level[0]-'0') >= len(d.Keys) {
			t.Fatalf("bad cell key %q", k)
		}
		if got, want := strings.Count(details, "|")+1, len(d.Keys[level[0]-'0']); got != want {
			t.Fatalf("cell %q has %d details, its level has %d", k, got, want)
		}
	}
}

// The buckets must match table.mjs's DETAILS exactly.
func TestPuzzleDetailsBuckets(t *testing.T) {
	best := Move{Word: "RETAINS", Score: 70, TotalValue: 70, Tiles: tilesFor("RETAINS", 7)}
	moves := []Move{best,
		{TotalValue: 68, Tiles: tilesFor("STAINER", 7)},
		{TotalValue: 66, Tiles: tilesFor("NASTIER", 7)},
		{TotalValue: 50, Tiles: tilesFor("RAN", 3)},
	}
	d := puzzleDetails(moves, "NWL23")
	want := map[string]string{"kind": "bingo", "len": "7", "prob": "<=2k", "rivals": "1-2", "gap": "<3"}
	for k, v := range want {
		if d[k] != v {
			t.Errorf("%s = %q, want %q", k, d[k], v)
		}
	}

	play := []Move{{Score: 30, TotalValue: 40, Tiles: tilesFor("QI", 1)}, {TotalValue: 20, Tiles: tilesFor("AB", 2)}}
	d = puzzleDetails(play, "CSW24")
	want = map[string]string{"kind": "play", "len": "<=4", "prob": "-", "rivals": "0", "gap": "10-25"}
	for k, v := range want {
		if d[k] != v {
			t.Errorf("play %s = %q, want %q", k, d[k], v)
		}
	}

	ex := []Move{{IsExchange: true, Word: "Exchange QV", TotalValue: 10}, {TotalValue: -30, Tiles: tilesFor("QAT", 3)}}
	d = puzzleDetails(ex, "NWL23")
	want = map[string]string{"kind": "exchange", "len": "-", "prob": "-", "rivals": "0", "gap": "25+"}
	for k, v := range want {
		if d[k] != v {
			t.Errorf("exchange %s = %q, want %q", k, d[k], v)
		}
	}
	if tag := decidePuzzleDifficulty(moves, "NWL23"); tag != "easy" && tag != "medium" && tag != "hard" {
		t.Errorf("tag = %q", tag)
	}
}

// A real request: an opening bingo rack pauses in "bingo" mode and comes
// back tagged; the same request without pauseMode has no tag.
func TestGenerateMovesDifficulty(t *testing.T) {
	if err := initService(); err != nil {
		t.Fatal(err)
	}
	logMoveCounts = false
	empty := make([][]string, 15)
	for i := range empty {
		empty[i] = make([]string, 15)
	}
	call := func(pauseMode string) GenerateMovesResponse {
		body, _ := json.Marshal(GenerateMovesRequest{Board: empty, Rack: "AEINRST", TopN: 10, PoolSize: 86, PauseMode: pauseMode, Lexicon: "NWL23"})
		rec := httptest.NewRecorder()
		generateMovesHandler(rec, httptest.NewRequest(http.MethodPost, "/generate-moves", bytes.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		var resp GenerateMovesResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}
	paused := call("bingo")
	if paused.PauseReason != "bingo" || paused.Difficulty == "" {
		t.Fatalf("pause %q, difficulty %q", paused.PauseReason, paused.Difficulty)
	}
	t.Logf("AEINRST opening: best %s, difficulty %s", paused.Moves[0].Word, paused.Difficulty)
	if plain := call(""); plain.Difficulty != "" {
		t.Fatalf("difficulty %q without pauseMode", plain.Difficulty)
	}
}
