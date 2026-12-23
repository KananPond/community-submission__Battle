[简体中文](README.md) | English

# Community Submission__Battle · Firefight

A community-built engineering repo for an "AI Algorithm Battle" competition: LLMs develop a bot in Go under a time limit, bots fight bots in a deterministic battalion-level tactical wargame, and results are ranked with Glicko-2.

> Status: **M3 draft mechanics are in the engine** (rules v0.12 draft; `judge` still pending); **M4 ORBAT & benchmark bots, M5 replay + standalone HTML viewer, and M6 Glicko-2 rating/ladder charts are done** (video export intentionally out of scope for the M5 pass).
> Development happens in `Dev/`; `Battle/` is the release area and only holds frozen artifacts.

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
| [`Battle/`](Battle/) | **Release area**: frozen artifacts only | To be filled |
| `Battle/Maps/` | Map release copy (synced from `Dev/Maps/`, do not edit) | Frozen |
| `Battle/bots/` `results/` `tools/` `docs/` | Release-time directory skeleton | Empty |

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
go test ./...                             # all Go tests (incl. ORBAT JS parity & replay verify)
go run ./cmd/arena run --turns 40 --record replay.json
go run ./cmd/arena replay --in replay.json --html replay.html --verify
go run ./cmd/arena run --blue-name botA --red-name botB --turns 40 --result-json results/r1.json
go run ./cmd/arena rate --in results --out-dir ladder-out
```

The M3 draft mechanics are up: protocol v2, target indication, EW, UAVs, fighter pool with air-control checks, and multi-path victory; the same seed reproduces byte-for-byte.
`orbat`, `replay` and `rating` (`arena rate`, SVG/HTML ladder charts, `ratings.json` state carry-over) are implemented in Go; `judge` remains a stub. See [Dev/Src_go/README.md](Dev/Src_go/README.md) and [Dev/PLAN.md](Dev/PLAN.md).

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
