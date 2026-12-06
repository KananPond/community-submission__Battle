# History_exp · 历史测试 Bot

这里存放**历次实验用过的 bot 快照**，只为回溯用，不参与构建。

## 为什么这个目录被 gitignore

里面的文件是实验产物，不是工程代码。放进版本库有三个坏处：

- **体积**：每调一次参数就存一份，很快堆成几十上百份；
- **噪声**：`git log` 里全是"又存了一版 bot"，真正改引擎的提交被埋掉；
- **误导**：新人 clone 下来会以为它们是当前代码，实际早就过期了。

所以规则是：**目录里的内容不入库，只有这份 README 入库**。

`.gitignore` 的写法是「忽略全部 + 放行 README」：

```gitignore
Dev/Archive/History_exp/*
!Dev/Archive/History_exp/README.md
```

> 别写成 `Dev/Archive/History_exp/`（带尾斜杠）——那会把 README 一起忽略，
> 别人 clone 下来只会看到空目录，连"这里是什么"都不知道。

## 往里放什么

调参、改 bot 决策、验证某个 bug 时留下的 bot 副本。典型触发点：

- 某次对局结果反常，需要把当时的 bot 冻下来复现；
- 换了 bot 算法，想留个对照版比对新旧差异；
- 给某张地图特化的临时 bot。

**不放的东西**：当前在用的 bot（那些属于代码，见下）、引擎/规则/装备数据（有各自的目录）、原始日志与回放（量太大，另存）。

## 命名约定

```
<日期>-<用途或结论>-<side>.<ext>
```

```
20261204-rout-threshold-4-blue.js      # 验证溃散阈值改 4 的那版
20261204-nopath-fix-red.go             # 修 INVALID_PATH 前的对照
20261205-aggressive-push-both.js       # 激进推进版，两方通用
```

日期在前是为了 `ls` 一排序就是时间线。用途写**结论**比写"v2""final"有用——
半年后你只会记得"那版是干嘛的"，不会记得是第几版。

## 和当前 bot 的关系

当前在用的 bot 不进这里，它们在代码目录里跟着版本走：

| 位置 | 用途 |
|---|---|
| [`Dev/Exp_js/src/bots/simple.js`](../../Exp_js/src/bots/simple.js) | JS 参考 bot（验证协议够用） |
| [`Dev/Src_go/internal/bots/simple.go`](../../Src_go/internal/bots/simple.go) | Go 参考 bot（同上的移植版） |
| [`Dev/Src_go/workspace/bot/main.go`](../../Src_go/workspace/bot/main.go) | 下发给选手的模板 bot |

三者的定位写在各文件的头注释里。**这里只放"曾经用过、现在不用了"的版本。**

## 怎么用一份历史 bot

### JS 的：直接跑

```bash
cd Dev/Exp_js
node scripts/match.js --bot-blue ../Archive/History_exp/20261204-xxx-blue.js --turns 36
```

JS 没有包边界，路径指到哪跑到哪，最省事。

### Go 的：必须先搬进 module 内

```bash
cd Dev/Src_go
mkdir -p tmp_hist
cp ../Archive/History_exp/20261204-xxx-red.go tmp_hist/main.go
go build -o /tmp/hist.exe ./tmp_hist
go run ./cmd/arena run --bot-red /tmp/hist.exe --turns 36
rm -rf tmp_hist
```

**不能直接 `go build ../Archive/History_exp/xxx.go`**。两个原因叠在一起：

1. `Dev/Archive/` 在 Go module（`Dev/Src_go`）**之外**，不属于 `firefight`；
2. 单独编译一个 `.go` 文件时，它的包路径是 `command-line-arguments`，而 Go 的
   `internal` 规则不允许它引用 `firefight/internal/protocol`。

所以 Go 历史 bot 在这里的形态是**源码快照**，不是能直接跑的二进制。
每次要用就搬进 module 内编一次——多两条命令，但省掉了"archive 里的 bot 悄悄腐烂、
真要复现时才发现编不过"的麻烦。

> 顺带说明：这也是为什么 `workspace/` 里的模板 bot 必须待在 `Dev/Src_go/` 里，
> 而不能像普通示例那样单独发一个文件夹出去。

跑完记得和当前版本比一比——如果结论已经写进 `tuning.js` / `tuning.go` 的注释，
这份快照就可以删了；留着的是"还没定论"或"结论依赖当时环境"的。
