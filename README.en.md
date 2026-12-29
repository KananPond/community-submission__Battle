[简体中文](README.md) | English

# Community Submission__Battle · Firefight

A community-built engineering repo for an "AI Algorithm Battle" competition: LLMs develop a bot in Go under a time limit, bots fight bots in a deterministic battalion-level tactical wargame, and results are ranked with Glicko-2.

> Status: **M3 draft mechanics and the judge chain are in the engine** (rules v0.12 draft); **M4 ORBAT & benchmark bots, M5 replay + standalone HTML viewer, M6 Glicko-2 rating/ladder charts, and M7 two-half tournament format + self-test platform + Cold War scenarios & `deployment.json` on all 20 maps are done** (video export intentionally out of scope for M5).
> Development happens in `Dev/`; `Battle/` is the release area and only holds frozen artifacts (currently only the synced map set is published there; engine and contestant package stay in `Dev/` until rules freeze at v1.0 and M8 packaging/trial run).

## In one sentence

Under a time limit (90–120 minutes recommended), an LLM writes a Go program as a bot that talks to the engine over line-delimited JSON on stdin/stdout, commanding a modern battalion combat team on a 15 km × 15 km hex grid in a **WEGO simultaneous-turn** tactical wargame. Bots fight bots — the model never plays the game directly.

## Two zones

**`Dev/` is where development happens. `Battle/` is the release area.** Nothing unfrozen goes into `Battle/`.

| Path | Contents | Status |
|---|---|---|
| [`Dev/`](Dev/) | Development area — where the work is | Active |
| [`Dev/Src_go/`](Dev/Src_go/) | Go project: **four-phase engine + protocol + equipment data + contestant package** | Playable |
| [`Dev/Exp_js/`](Dev/Exp_js/) | JS reference implementation: protocol + equipment data + **a four-phase engine that plays a full match** | Playable |
| [`Dev/Docs/`](Dev/Docs/) | Design, draft rules, equipment policy, plan | Iterating |
| [`Dev/Maps/`](Dev/Maps/) | 20 real-terrain map sources (editable) | Frozen |
| [`Docs/`](Docs/) | External detail: export-equipment tables, friendly fire | Frozen |
| [`Battle/`](Battle/) | **Release area**: frozen artifacts only | Maps published; engine pending v1.0 freeze |
| `Battle/Maps/` | Map release copy with scenarios & initial zones (synced from `Dev/Maps/`, do not edit) | Frozen |
| `Battle/bots/` `results/` `tools/` `docs/` | Release-time directory skeleton | Empty |
| `Dev/Src_go/workspace/` | Contestant package (template bot, 5 debug maps, submission dir) | Template works (still in Dev) |
| [`裁判台/`](裁判台/) | M7 referee desk GUI/CLI, two-half pipeline, self-test points platform, triple-redundant storage | Working (M7) |
| `tools/` | Map atlas build + 20-map Cold War scenario generation/sync scripts | Usable |

## Core settings (locked)

| Item | Decision |
|---|---|
| Scale | Battalion: 3–4 maneuver companies + fire support company + battalion HQ |
| Unit echelons | Squad / vehicle / gun (base) + platoon / company (on-map; march / combat stances) |
| Minimum unit | 6-man infantry squad (weapon composition selectable; heavy losses break it into fire teams) |
| Map | Hexes of 100 m, 150×150 (15 km × 15 km) |
| Resolution | WEGO simultaneous turns; the bot issues orders for all units; includes command delay (C2) |
| Order of battle | One `orbat.json` for the whole event; budget + per-category caps + mandatory elements |
| Equipment | Real equipment data (US / China / Russia, **each using its own export/FMS variants**) with tier + confidence + sources |
| Friendly fire | Seven trigger types + warning/authorization + losses count toward the enemy's kill score |
| Nationality | Mixed formations allowed, costing a global readiness multiplier |
| Air | Off-map airstrikes + UAVs; ground air defense can intercept |
| Rating | Glicko-2 ladder |
| Tech stack | Go |

## Quick start

```bash
cd Dev/Src_go
go build ./...

go run ./cmd/arena check                  # self-check: catalog + 20 maps + protocol round-trip + 3 turns
go run ./cmd/arena run --turns 60         # play all 3 stages (3×20)
go run ./cmd/arena judge --turns 20 --report judge-report.json --record replay.json --result-json result.json
go run ./cmd/arena preflight --bot ./mybot --map-pool d01 --out admission.json  # admission preflight (0/3/2)
go test ./...                             # all Go tests (Go 1.25+, incl. Linux process-group tests)
go run ./cmd/arena run --turns 40 --record replay.json
go run ./cmd/arena replay --in replay.json --html replay.html --verify
go run ./cmd/arena run --blue-name botA --red-name botB --turns 40 --result-json results/r1.json
go run ./cmd/arena rate --in results --out-dir ladder-out
```

M7 tournament and scenarios (run from the **repo root**):

- **Linux / macOS**: `./裁判台/裁判台.sh` or `./裁判台/referee-desk.sh` (GUI; requires `python3-tk`), or headless CLI without tkinter on servers without `DISPLAY`. `./裁判台.sh --help` lists all headless flags.
- **Windows**: `裁判台/裁判台.bat` or `py -3 -X utf8 裁判台/referee_desk.py ...`.

```bash
./裁判台/referee-desk.sh --init <contest-root>
./裁判台/referee-desk.sh --selfcheck <workspace>
./裁判台/referee-desk.sh --run-half <contest-root> 1 --models firefight@modelA
./裁判台/referee-desk.sh --issue-half2 <contest-root>
./裁判台/referee-desk.sh --verify <contest-root>
python3 -m unittest discover -s 裁判台 -p 'test*.py'
python3 -m unittest tools/test_atlas_index.py
python3 -X utf8 裁判台/test_m7_e2e.py
```

Issued packages include executable LF-terminated `本地对局.sh` and `对战平台.sh` alongside Windows `.cmd` files. `.gitattributes` enforces LF for `.sh` and CRLF for `.cmd`/`.bat` across platforms.

- **Two-half format**: every registered contestant must submit & freeze before a half can start. Once started, referees may run a **single-model half slice** (already-frozen games are reused with identical scores to a full run). Half 2 gives models their half-1 ranking and rank-allocated self-test points (default 2400 down to 1200) to run extra matches against other models' frozen half-1 bots via pure CLI or `--debug` local WebUI (bound strictly to `127.0.0.1`). Final score = `w1·S_half2 + w2·(S_half2 − S_half1)` (default 0.8 / 0.2), stored with SQLite + raw JSON + SHA-256 triple-redundant verification.
- **Scenarios & `deployment.json`**: all 20 maps carry a Cold War scenario in one of four modes (contested / attack-defense / counterattack / breakthrough-block) with drawn initial-zone polygons and fixed objectives. Models may submit a `deployment.json` mapping unit IDs to `[col,row]` inside their initial zone (stack limit 3 per side per hex); unlisted units are auto-placed deterministically.

Pre-match deployment query/validation and replay (run in `Dev/Src_go`):

```bash
cd Dev/Src_go
go run ./cmd/arena scenario --map d01-demerthin                                # inspect scenario, polygons, unit IDs, schema
go run ./cmd/arena scenario --map d01-demerthin --deployment-blue deploy.json  # offline validation
go run ./cmd/arena run --map d01-demerthin --deployment-blue deploy.json --turns 60 --record replay.json
go run ./cmd/arena replay --in replay.json --verify --html replay.html         # replay embeds initial positions
```

### Current completeness & known boundaries

The M3 draft mechanics are up: protocol v2, target indication, EW, UAVs, fighter pool with air-control checks, and multi-path victory; the same seed reproduces byte-for-byte. The M3 judge chain (`internal/judge` + `arena judge`: supervised subprocesses, per-order protocol validation, timeout/crash/violation adjudication, same-seed rerun verification with attribution, machine-readable report) is implemented and tested; `orbat`, `replay` and `rating` (`arena rate`, SVG/HTML ladder charts, `ratings.json` state carry-over) are implemented in Go, as are the M7 scenario and tournament/self-test tooling. Rules are still v0.12 draft (timeout/violation caps and ORBAT budget etc. still use TBD defaults), the M7 referee desk runs official and self-test games via `arena judge` and admission self-checks via `arena preflight`, and formal rules / contestant package are not yet migrated into `Battle/` (M8 packaging and first trial run not started; see [Battle/README.md](Battle/README.md)). See [Dev/Src_go/README.md](Dev/Src_go/README.md) and [Dev/PLAN.md](Dev/PLAN.md).

## Documents

| Document | Contents |
|---|---|
| [Dev/Docs/RULES.md](Dev/Docs/RULES.md) | Competition rules (**v0.12 draft**, not frozen) |
| [Dev/Docs/DESIGN.md](Dev/Docs/DESIGN.md) | Overall design: why the rules are what they are |
| [Dev/PLAN.md](Dev/PLAN.md) | Milestones M0–M8 and current progress |
| [Dev/Docs/EQUIPMENT.md](Dev/Docs/EQUIPMENT.md) | Equipment system and export-only policy |
| [Docs/EQUIPMENT.md](Docs/EQUIPMENT.md) | US/China/Russia export equipment master tables |
| [Docs/FRIENDLY_FIRE.md](Docs/FRIENDLY_FIRE.md) | Friendly-fire rules and formulas |

## Contributing

This repo is open to community submissions. Once the rules are frozen (v1.0), the contestant package will be published under `Battle/workspace/`; contestants then implement their own bot following it and submit under `Battle/bots/`. **Do not prepare against the current draft** — it is still iterating in `Dev/Docs/RULES.md`.

## License

Released under the [MIT License](LICENSE).
