package main

// Puzzle difficulty (whiffers/PUZZLE_DIFFICULTY_PLAN.md): when /generate-moves
// decides a puzzle should pause, it also tags it Easy, Medium or Hard.
//
// The tag comes from puzzle_difficulty_table.json - how often club players
// (rated 1500-1799) missed the best move in similar positions, measured over
// ~178k real positions from cross-tables annotated games. That table is
// built offline (whiffers-api scripts/difficulty/ + difficulty_data_test.go,
// all on local Go); this file only looks it up. Rebuild it there, then copy
// the new JSON here.
//
// The position details MUST bucket exactly like table.mjs's DETAILS, or the
// lookups miss - puzzle_difficulty_test.go pins them.

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:embed puzzle_difficulty_table.json
var puzzleDifficultyJSON []byte

type puzzleDifficultyTable struct {
	EasyBelow float64            `json:"easyBelow"`
	HardFrom  float64            `json:"hardFrom"`
	Keys      [][]string         `json:"keys"`
	BandRate  float64            `json:"bandRate"`
	Cells     map[string]float64 `json:"cells"`
}

var puzzleDifficultyData puzzleDifficultyTable

func init() {
	if err := json.Unmarshal(puzzleDifficultyJSON, &puzzleDifficultyData); err != nil {
		panic(fmt.Sprintf("puzzle_difficulty_table.json: %v", err))
	}
}

// puzzleDetails buckets the best move (moves[0], sorted best-first) the same
// way table.mjs does. moves only needs the top few - rivals and gap look at
// the moves just below the best.
func puzzleDetails(moves []Move, lexicon string) map[string]string {
	best := moves[0]
	d := map[string]string{}

	newTiles := 0
	for _, t := range best.Tiles {
		if t.IsNew {
			newTiles++
		}
	}
	bingo := !best.IsExchange && newTiles == 7
	wordLen := len(best.Tiles)

	switch {
	case best.IsExchange:
		d["kind"] = "exchange"
	case bingo:
		d["kind"] = "bingo"
	default:
		d["kind"] = "play"
	}

	switch {
	case best.IsExchange:
		d["len"] = "-"
	case wordLen <= 4:
		d["len"] = "<=4"
	case wordLen <= 6:
		d["len"] = "5-6"
	case wordLen == 7:
		d["len"] = "7"
	case wordLen == 8:
		d["len"] = "8"
	default:
		d["len"] = "9+"
	}

	// Likelihood rank exists only for 7s and 8s in the NWL lists.
	probRank := 0
	if (wordLen == 7 || wordLen == 8) && lexicon != "CSW24" && !best.IsExchange {
		probRank = bingoProbabilityRank[moveWord(best)]
	}
	switch {
	case !bingo:
		d["prob"] = "-"
	case probRank == 0:
		d["prob"] = "unranked"
	case probRank <= 2000:
		d["prob"] = "<=2k"
	case probRank <= 8000:
		d["prob"] = "2k-8k"
	case probRank <= 16000:
		d["prob"] = "8k-16k"
	default:
		d["prob"] = "16k+"
	}

	rivals := 0
	for _, m := range moves[1:] {
		if best.TotalValue-m.TotalValue > 3 {
			break
		}
		rivals++
	}
	switch {
	case rivals == 0:
		d["rivals"] = "0"
	case rivals <= 2:
		d["rivals"] = "1-2"
	case rivals <= 5:
		d["rivals"] = "3-5"
	default:
		d["rivals"] = "6+"
	}

	gap := 0.0
	if len(moves) > 1 {
		gap = best.TotalValue - moves[1].TotalValue
	}
	switch {
	case gap < 3:
		d["gap"] = "<3"
	case gap < 10:
		d["gap"] = "3-10"
	case gap < 25:
		d["gap"] = "10-25"
	default:
		d["gap"] = "25+"
	}
	return d
}

// moveWord spells a move's word from its tiles (new and existing).
func moveWord(m Move) string {
	var b strings.Builder
	for _, t := range m.Tiles {
		b.WriteString(strings.ToUpper(t.Letter))
	}
	return b.String()
}

// puzzleMissRate is the predicted share of club players who'd miss this
// puzzle's answer: the finest table cell that exists, else the overall rate.
func puzzleMissRate(moves []Move, lexicon string) float64 {
	d := puzzleDetails(moves, lexicon)
	for level, fields := range puzzleDifficultyData.Keys {
		parts := make([]string, len(fields))
		for i, f := range fields {
			parts[i] = d[f]
		}
		if rate, ok := puzzleDifficultyData.Cells[fmt.Sprintf("%d#%s", level, strings.Join(parts, "|"))]; ok {
			return rate
		}
	}
	return puzzleDifficultyData.BandRate
}

// decidePuzzleDifficulty returns "easy", "medium" or "hard" for a paused
// puzzle, or "" when there are no moves.
func decidePuzzleDifficulty(moves []Move, lexicon string) string {
	if len(moves) == 0 {
		return ""
	}
	rate := puzzleMissRate(moves, lexicon)
	switch {
	case rate < puzzleDifficultyData.EasyBelow:
		return "easy"
	case rate < puzzleDifficultyData.HardFrom:
		return "medium"
	default:
		return "hard"
	}
}
