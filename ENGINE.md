# The engine: status (2026-12-13)

The full plan and reasoning are in the whiffers repo: `ENGINE_PLAN.md`.
Winny's tuning history and how to run series: `whiffers/WINNY_TUNING.md`.

## The goal

Build our own engine, different from Quackle and Macondo:

- **Explainable:** every move comes back broken into named parts, and the
  pick is a weighted total of those parts, so the parts are the explanation.
- **Human-aware:** knows which words each side is likely to know ("the best
  move you'd find"; defend against what this opponent will actually see).
- **Tunable:** a style is a set of weights on the parts. Bots are styles,
  not separate code.
- **Its own leaves:** dynamic leave values trained from self-play (an S on a
  closed board is not worth 8).

Only the basics come from Macondo (board, cross_set, movegen, move, config,
GPL-3). Everything that chooses moves is ours.

## Layers

```
Whiffers pages -> whiffers-api -> Go endpoints (thin wrappers)
                                    -> Analyse(position, style)   <- the engine
                                         -> Macondo basics (board, move generator)
```

## What exists

| File | What it is |
|---|---|
| `engine.go` | `Analyse(pos EnginePosition, style EngineStyle, rng)` -> `EngineResult`: moves best first, each with `action`, `move` (site format), `keep`, `parts` (score, leave, equity, avgReply, bingoPct, defense, sims), `total`, `equityRank`. Styles in `EngineStyles`: `wally` (pure equity), `winny` (W0.6). `exploreStyle(sims)` + `EquityOrder()` for the Film Room table. `EngineVersion` = "0.1". |
| `engine_test.go` | `TestEngineMatchesBots`: Winny vs Wally games; every turn the engine must pick exactly what `winnyPick` / Wally pick, every candidate value included, Film Room table too. Last run: 4 games, 90 turns, 0 mismatches. `TestEngineShow`: prints one position's full breakdown. |
| `winny.go` | `/winny-move` now calls `Analyse` (same response shape, numbers rounded to 2 places). `winnyPick` is kept only as the reference for tests and the tuning harness. |

Run (from this folder; never `go test ./...`):

```
go test -run TestEngineMatchesBots -v -timeout 30m      # ENGINE_GAMES (4), ENGINE_SEED (11)
go test -run TestEngineShow -v                          # ENGINE_TURN (6), ENGINE_STYLE (winny)
```

Checked: a local game vs Winny on the site through whiffers-api, 7 moves,
no errors. Committed (3aa8522); whether it's deployed hasn't been checked.

## Who calls the engine

Keep this table current: add a row whenever another part of the app is
switched over, and say what still runs on its own code.

**On the engine** (through Go's `/winny-move`, which calls `Analyse` since
2026-12-13, Go commit 3aa8522):

| Part of the app | Caller | Style |
|---|---|---|
| Winny as an opponent (Play, Classic vs Winny) | whiffers-api `games/bot.js` | `winny` |
| Film Room: Winny playing a side | whiffers-api `film/run.js` | `winny` |
| Film Room: "You (as Winny)" table (list, then sims in batches) | whiffers-api `film/run.js` (explore, listOnly, sims) | `exploreStyle(sims)`, equity order |

**Not on the engine yet** (own code paths in Go):

- Wally as an opponent, and the static bots/personas (Rookie, Pro,
  All-Star, Diana...): the bot-turn code and `persona.go`.
- Ask Wally / the analysis move list (`/generate-moves`).
- Analysis: the sim (`analyze.go`, on `champ_sim.go`'s playouts) and Worst case (`worst_case.go`).
- Coach's move grades (`coach_grade.go`, `/coach-grade`; asked for by whiffers-api `games/coach.js`).
- The mini daily's weak bot (`mini_board.go`, `/mini-bot-turn`; called by whiffers-api `mini/bot.js`, which also asks `/generate-moves` for the top common word of each turn).
- Endgame solver, puzzle hunts (`/puzzle-run`, `/endgame-run`), Inch,
  Drawbacks bots.
- Tests/tuning: `winny_matchup_test.go`, the sid rule sets and
  `bot_ratings_test.go` still call `winnyPick` / the old bot code.

## Decisions

- **Styles are on hold** (Sid, 2026-12-13) until the core algorithm is
  refined, the way Winny was tuned: Sid's Film Room / Quackle picks -> rule
  sets -> 200-game series vs Wally (seed 11). Rules that pay off get folded
  into the fast formula, not a slow rule stack.
- Every change gets a rating vs Wally (2050). Bulk compute on local Go only,
  never Railway.
- Players should never notice an engine switch: prove "same moves" first,
  then switch, then delete the old path.

## Next, when this is picked up again

1. Point the tuning harness (`winny_matchup_test.go`, the sid tests) at
   `Analyse` instead of `winnyPick`, then retire `winnyPick`.
2. Refine the core algorithm. Known leaks (WINNY_TUNING.md "Still open"):
   no cap on defence sacrifices when ahead (ZOEA over ZOEAE, VIMEN over MINX,
   EU over HUE); bingo vs bingo when far behind; leave quality by board;
   Q rules; late game (sid10's Wilma sims at bag 1-7, later an exact
   pre-endgame using our endgame solver). Target: high 60s vs Wally
   (about 2270-2300; W0.6 is ~2187).
3. New parts as algorithm changes: risk (spread of replies, nearly free from
   the defense sims) and lanes (port the site's lane logic).
4. Later phases: word knowledge (phase 2), dynamic leaves from self-play
   (phase 3), then styles, the GCG command-line tool, and maybe rack
   inference (macondo/rangefinder/inference.md).
