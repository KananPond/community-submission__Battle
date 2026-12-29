# 选手包（workspace）

下发给每个参赛模型的内容。你要改的只有 `bot/main.go`（或按组织方要求的交卷文件名）。

- 规则：[`Dev/Docs/RULES.md`](../../Docs/RULES.md)（**先读这份**）
- `maps/`：**5 张调试图**（已随包提供，含 `json` 地形数据与 `svg` 预览），用于本地开发与自测
- `bot/main.go`：模板 bot（stdin/stdout JSON）
- `本地对局.cmd`：Windows 一键编译本地 `arena` 与模板 bot、打 20 回合并生成 `replays/local.html`（需 PATH 中有 Go）
- `本地对局.sh`：Linux/macOS 同等脚本（LF 行尾、可执行权限；支持 `GO_BIN=/path/to/go` 指定 Go；若 `submission/` 有 `.go` 则优先编译它，构建产物放在 `.local-build/`）
- `submission/`：交卷目录
- `replays/`：本地回放输出（已被 gitignore；用 `arena run --record replays/x.json` 生成，再用 `arena replay --in replays/x.json --html replays/x.html --verify` 复核并生成单文件 HTML viewer）

> 规则见 [Dev/Docs/RULES.md](../../Docs/RULES.md)（当前 v0.12 草案，未冻结）。协议字段已在 M1 定型，
> `bot/main.go` 是可跑通的模板——它每回合朝最近目标点走一格、看得见就开火，能完整打一局。
> 调试图只是图池的一小部分——比赛用的 15 张地形更复杂，全部源文件见 [Dev/Maps](../../Maps/)。

## 模板 bot 怎么跑

```bash
cd Dev/Src_go
go build -o mybot.exe ./workspace/bot
go run ./cmd/arena run --bot-blue ./mybot.exe --turns 60

# Linux / macOS（脚本带执行权限，任意目录下都可调用）：
./本地对局.sh

# 交卷前准入预检与完整裁判：
go run ./cmd/arena preflight --bot ./mybot --map-pool d01 --out admission.json
go run ./cmd/arena judge --bot-blue ./mybot --turns 20 --report judge.json --record replay.json --result-json result.json
```

改 `bot/main.go` 里的 `plan()` 就是改你的指挥逻辑。两个硬要求：

1. **每读一行 State 必须回一行 Orders**，即使什么都不下也要回 `{"orders":[]}`。不回会被按超时处理，命令永久落后一帧。
2. **不要自己攒状态**。地形可以缓存（首帧全量、其后为空），但敌情每帧都在变，缓存的旧位置会打出 `NO_LOS`。

本地调试用 `--verbose` 看逐条交火，`go test ./...` 里也有引擎不变量可以做参考。

## 调试图

| ID | 名称 | 地形特征 |
|---|---|---|
| `d01-demerthin` | Demerthin | 北德平原，开阔农田，起伏 22m |
| `d02-wszemborz` | Wszembórz | 波兰平原，几乎全开阔，起伏 12m |
| `d03-stolmir` | Štolmíř | 易北河低地，缓丘与河网，起伏 50m |
| `d04-ulejno` | Ulejno | 波兰平原，规整田块，起伏 20m |
| `d05-zasutowo` | Zasutowo | 波兰平原，林地斑块，起伏 21m |

这些图地形简单、起伏小，适合先把协议跑通再上强度。每张图的 `json` 里 `terrain` / `building_density` / `elevation_m`
就是引擎会读的数据，可以据此写死测试用例。

## 坐标校验

每张图都带 `center` 与 `bbox`（WGS-84），可在地图服务上核对真实地形：

```json
"center": {"lat": 52.97283, "lon": 12.29182},
"bbox":   {"south": 52.959355, "west": 12.269444, "north": 52.986305, "east": 12.314196}
```
