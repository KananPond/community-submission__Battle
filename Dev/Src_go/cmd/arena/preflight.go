package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"firefight/internal/bots"
	"firefight/internal/judge"
	"firefight/internal/orbat"
	"firefight/internal/protocol"
	"firefight/internal/sim"
)

// Preflight 退出码约定：0 准入、3 选手不合格、2 参数或引擎基础设施故障。
const (
	preflightExitOK     = 0
	preflightExitInfra  = 2
	preflightExitReject = 3
)

type preflightPolicy struct {
	TurnTimeoutMS  int64  `json:"turn_timeout_ms"`
	MaxViolations  int    `json:"max_violations"`
	ProbeTurns     int    `json:"probe_turns"`
	OpponentLevel  string `json:"opponent_level"`
	Rerun          bool   `json:"rerun"`
	StrictProtocol bool   `json:"strict_protocol"`
}

type preflightCheck struct {
	Kind             string   `json:"kind"` // config / blue / red
	MapID            string   `json:"map_id,omitempty"`
	Side             string   `json:"side,omitempty"`
	OK               bool     `json:"ok"`
	Timeouts         int      `json:"timeouts,omitempty"`
	Violations       int      `json:"violations,omitempty"`
	ForfeitCode      string   `json:"forfeit_code,omitempty"`
	Nondeterministic bool     `json:"nondeterministic,omitempty"`
	Reasons          []string `json:"reasons"`
}

type preflightReport struct {
	Version          int              `json:"version"`
	OK               bool             `json:"ok"`
	Verdict          string           `json:"verdict"` // ADMIT / REJECT
	Bot              string           `json:"bot"`
	BotSHA256        string           `json:"bot_sha256,omitempty"`
	OrbatSHA256      string           `json:"orbat_sha256,omitempty"`
	DeploymentSHA256 string           `json:"deployment_sha256,omitempty"`
	ProtocolVersion  int              `json:"protocol_version"`
	MapPool          []string         `json:"map_pool"`
	Policy           preflightPolicy  `json:"policy"`
	Checks           []preflightCheck `json:"checks"`
	Failures         []string         `json:"failures"`
}

func cmdPreflight(args []string) {
	code, err := runPreflight(args, os.Stdout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "preflight：%v\n", err)
	}
	if code != preflightExitOK {
		os.Exit(code)
	}
}

func runPreflight(args []string, out io.Writer) (int, error) {
	fs := flag.NewFlagSet("preflight", flag.ContinueOnError)
	fs.SetOutput(out)
	botPath := fs.String("bot", "", "选手 bot 可执行文件（必填）")
	orbatPath := fs.String("orbat", "", "orbat.json 路径")
	deploymentPath := fs.String("deployment", "", "deployment.json 路径（支持 maps/blue/red 多图格式）")
	mapPool := fs.String("map-pool", "d01-demerthin,d02-wszemborz,d03-stolmir,d04-ulejno,d05-zasutowo", "探测地图池（逗号分隔 id 或唯一前缀）")
	mapDir := fs.String("map-dir", "", "地图目录（缺省用内置 Maps）")
	blueCountry := fs.String("blue", "CN", "蓝方来源国（未传 ORBAT 的对手编成）")
	redCountry := fs.String("red", "RU", "红方来源国（未传 ORBAT 的对手编成）")
	seed := fs.Uint("seed", 20261204, "基础随机种子")
	probeTurns := fs.Int("probe-turns", 4, "每轮探测最多回合数（1~60）")
	turnTimeout := fs.Duration("turn-timeout", 2*time.Second, "子进程 bot 单回合限时")
	maxViolations := fs.Int("max-violations", judge.DefaultMaxViolations, "裁判硬违规上限（预检自身对任何违规均判不准入）")
	level := fs.String("opponent-level", "medium", "探测对手基准档位 medium|strong")
	outPath := fs.String("out", "", "准入报告 JSON 输出路径")
	if err := fs.Parse(args); err != nil {
		return preflightExitInfra, err
	}
	if strings.TrimSpace(*botPath) == "" {
		return preflightExitInfra, fmt.Errorf("必须指定 --bot <可执行文件>")
	}
	if *probeTurns < 1 || *probeTurns > 60 {
		return preflightExitInfra, fmt.Errorf("--probe-turns 必须在 1~60 之间")
	}
	if *turnTimeout <= 0 || *maxViolations <= 0 {
		return preflightExitInfra, fmt.Errorf("--turn-timeout 与 --max-violations 必须大于 0")
	}
	if *level != "medium" && *level != "strong" {
		return preflightExitInfra, fmt.Errorf("--opponent-level 只能是 medium 或 strong")
	}

	policy := judge.DefaultPolicy()
	policy.TurnTimeout = *turnTimeout
	policy.MaxViolations = *maxViolations
	policy.Rerun = true
	rep := preflightReport{
		Version: 1, Verdict: "REJECT", Bot: *botPath,
		ProtocolVersion: protocol.ProtocolVersion,
		Policy: preflightPolicy{
			TurnTimeoutMS: turnTimeout.Milliseconds(), MaxViolations: *maxViolations,
			ProbeTurns: *probeTurns, OpponentLevel: *level, Rerun: true, StrictProtocol: true,
		},
		Checks: []preflightCheck{}, Failures: []string{},
	}

	saveRep := func() error {
		if *outPath == "" {
			return nil
		}
		return writePreflightJSON(*outPath, rep)
	}
	finish := func(infra bool) (int, error) {
		rep.OK = len(rep.Failures) == 0
		for _, c := range rep.Checks {
			if !c.OK {
				rep.OK = false
			}
		}
		if rep.OK {
			rep.Verdict = "ADMIT"
		} else {
			rep.Verdict = "REJECT"
		}
		if err := saveRep(); err != nil {
			return preflightExitInfra, err
		}
		if rep.OK {
			fmt.Fprintf(out, "preflight 通过（ADMIT）：%s · %d 项检查 · 报告哈希对应 bot %s\n", *botPath, len(rep.Checks), shortHash(rep.BotSHA256))
			return preflightExitOK, nil
		}
		fmt.Fprintf(out, "preflight 未通过（REJECT）：%d 项失败\n", len(rep.Failures))
		for _, f := range rep.Failures {
			fmt.Fprintf(out, "  - %s\n", f)
		}
		if infra {
			return preflightExitInfra, fmt.Errorf("存在引擎/回放基础设施异常，详见报告")
		}
		return preflightExitReject, nil
	}

	absBot, err := filepath.Abs(*botPath)
	if err != nil {
		return preflightExitInfra, err
	}
	if info, err := os.Stat(absBot); err != nil || !info.Mode().IsRegular() {
		rep.Checks = append(rep.Checks, preflightCheck{Kind: "config", OK: false, Reasons: []string{"bot 可执行文件不存在或不是普通文件"}})
		rep.Failures = append(rep.Failures, "bot 可执行文件不存在或不是普通文件："+absBot)
		return finish(false)
	}
	rep.BotSHA256 = sha256HexFile(absBot)

	var orbatDoc any
	if *orbatPath != "" {
		raw, err := os.ReadFile(*orbatPath)
		if err != nil {
			return preflightExitInfra, fmt.Errorf("读取 orbat.json 失败：%w", err)
		}
		rep.OrbatSHA256 = sha256Hex(raw)
		doc, err := loadOrbatFlag(*orbatPath)
		if err != nil {
			rep.Checks = append(rep.Checks, preflightCheck{Kind: "config", OK: false, Reasons: []string{err.Error()}})
			rep.Failures = append(rep.Failures, "orbat.json 解析失败："+err.Error())
			return finish(false)
		}
		orbatDoc = doc
		if vr := orbat.Validate(doc); !vr.OK {
			msgs := make([]string, 0, len(vr.Errors))
			for _, e := range vr.Errors {
				msgs = append(msgs, e.Path+"："+e.Message)
			}
			rep.Checks = append(rep.Checks, preflightCheck{Kind: "config", OK: false, Reasons: msgs})
			rep.Failures = append(rep.Failures, "ORBAT 校验未通过（"+strings.Join(msgs, "；")+"）")
			return finish(false)
		}
	}

	var depRaw []byte
	if *deploymentPath != "" {
		raw, err := os.ReadFile(*deploymentPath)
		if err != nil {
			return preflightExitInfra, fmt.Errorf("读取 deployment.json 失败：%w", err)
		}
		rep.DeploymentSHA256 = sha256Hex(raw)
		var probe map[string]any
		if err := json.Unmarshal(raw, &probe); err != nil {
			rep.Checks = append(rep.Checks, preflightCheck{Kind: "config", OK: false, Reasons: []string{"deployment.json 不是合法 JSON"}})
			rep.Failures = append(rep.Failures, "deployment.json 不是合法 JSON："+err.Error())
			return finish(false)
		}
		depRaw = raw
	}

	seenMaps := map[string]bool{}
	for _, token := range strings.Split(*mapPool, ",") {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		m, err := sim.LoadMap(orDefault(*mapDir, sim.DefaultMapsDir()), token)
		if err != nil {
			return preflightExitInfra, fmt.Errorf("地图池中的地图 %q 无效：%w", token, err)
		}
		if !seenMaps[m.ID] {
			seenMaps[m.ID] = true
			rep.MapPool = append(rep.MapPool, m.ID)
		}
	}
	if len(rep.MapPool) == 0 {
		return preflightExitInfra, fmt.Errorf("--map-pool 不能为空")
	}

	infraIssue := false
	for _, mapID := range rep.MapPool {
		for _, side := range []string{protocol.SideBlue, protocol.SideRed} {
			dep, err := deploymentForMap(depRaw, mapID, side)
			ch := preflightCheck{Kind: side, MapID: mapID, Side: side, OK: false, Reasons: []string{}}
			if err != nil {
				ch.Reasons = append(ch.Reasons, "deployment.json 无效："+err.Error())
				rep.Checks = append(rep.Checks, ch)
				rep.Failures = append(rep.Failures, fmt.Sprintf("%s 部署无效：%s", mapID, err))
				continue
			}
			cfg := sim.ScenarioConfig{
				MapID: mapID, MapDir: *mapDir, BlueCountry: up(*blueCountry), RedCountry: up(*redCountry), Seed: uint32(*seed),
			}
			if side == protocol.SideBlue {
				cfg.BlueOrbat = orbatDoc
				cfg.BlueDeployment = dep
			} else {
				cfg.RedOrbat = orbatDoc
				cfg.RedDeployment = dep
			}
			sc, err := sim.CreateScenario(cfg)
			if err != nil {
				ch.Reasons = append(ch.Reasons, "场景/部署装配失败："+err.Error())
				rep.Checks = append(rep.Checks, ch)
				rep.Failures = append(rep.Failures, fmt.Sprintf("%s %s 侧场景装配失败：%s", mapID, side, err))
				continue
			}
			cfgForRun := sc.Config
			candidateFactory := func() (sim.Commander, error) {
				return judge.StartProcess(judge.ProcessOptions{
					Name: "preflight-candidate-" + side, Command: absBot, Policy: policy,
				})
			}
			opponentFactory := func() (sim.Commander, error) {
				return bots.NewBenchmark(otherSideOf(side), *level)
			}
			jr, _, err := judge.Run(judge.Config{
				Scenario: cfgForRun,
				NewScenario: func() (*sim.Scenario, error) {
					return sim.CreateScenario(cfgForRun)
				},
				Blue: func() (sim.Commander, error) {
					if side == protocol.SideBlue {
						return candidateFactory()
					}
					return opponentFactory()
				},
				Red: func() (sim.Commander, error) {
					if side == protocol.SideRed {
						return candidateFactory()
					}
					return opponentFactory()
				},
				BlueName: map[bool]string{true: "candidate", false: "benchmark"}[side == protocol.SideBlue],
				RedName:  map[bool]string{true: "candidate", false: "benchmark"}[side == protocol.SideRed],
				MaxTurns: *probeTurns, Policy: policy,
			})
			if err != nil {
				ch.Reasons = append(ch.Reasons, "裁判基础设施异常："+err.Error())
				infraIssue = true
			} else {
				st := jr.Blue
				if side == protocol.SideRed {
					st = jr.Red
				}
				ch.Timeouts = st.Timeouts
				ch.Violations = st.Violations
				ch.ForfeitCode = st.ForfeitCode
				if st.Forfeited {
					ch.ForfeitCode = st.ForfeitCode
					ch.Reasons = append(ch.Reasons, "判负 "+st.ForfeitCode+"："+st.ForfeitDetail)
				}
				if st.Timeouts > 0 {
					ch.Reasons = append(ch.Reasons, fmt.Sprintf("探测出现 %d 次回合超时（回合 %v）", st.Timeouts, st.TimeoutTurns))
				}
				if st.Violations > 0 {
					ch.Reasons = append(ch.Reasons, fmt.Sprintf("探测出现 %d 次协议违规（非法命令 %d）", st.Violations, st.InvalidOrders))
				}
				if jr.ReplayVerify != nil && !jr.ReplayVerify.OK {
					ch.Reasons = append(ch.Reasons, "第一跑回放复核未通过："+jr.ReplayVerify.Reason)
					infraIssue = true
				}
				if jr.Rerun != nil && jr.Rerun.Checked {
					if jr.Rerun.EngineIssue {
						ch.Reasons = append(ch.Reasons, "复核重跑引擎异常："+jr.Rerun.Reason)
						infraIssue = true
					} else if !jr.Rerun.Identical {
						ch.Nondeterministic = true
						ch.Reasons = append(ch.Reasons, "两次运行结果不一致："+jr.Rerun.Reason)
					}
				}
			}
			ch.OK = len(ch.Reasons) == 0
			if !ch.OK {
				rep.Failures = append(rep.Failures, fmt.Sprintf("%s %s：%s", mapID, side, strings.Join(ch.Reasons, "；")))
			}
			rep.Checks = append(rep.Checks, ch)
		}
	}
	return finish(infraIssue)
}

func deploymentForMap(raw []byte, mapID, side string) (sim.Deployment, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var cur map[string]any
	if err := dec.Decode(&cur); err != nil || cur == nil {
		return nil, fmt.Errorf("deployment.json 顶层必须是对象")
	}
	for depth := 0; depth < 6; depth++ {
		if maps, ok := cur["maps"].(map[string]any); ok {
			var next map[string]any
			if v, ok := maps[mapID].(map[string]any); ok {
				next = v
			} else if v, ok := maps["*"].(map[string]any); ok {
				next = v
			} else {
				return nil, nil // 未提供本图条目：回退默认摆位
			}
			cur = next
			continue
		}
		if mid, ok := cur["map_id"].(string); ok && strings.TrimSpace(mid) != "" && mid != "*" && mid != mapID {
			return nil, nil // 绑定其他地图：本图不适用
		}
		if s, ok := cur["side"].(string); ok && s != "" && s != side {
			return nil, nil // 单方文件只适用于声明方
		}
		b, _ := json.Marshal(cur)
		return sim.ParseDeploymentJSON(b, mapID, side)
	}
	return nil, fmt.Errorf("deployment.json maps 嵌套过深")
}

func writePreflightJSON(path string, rep preflightReport) error {
	buf, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	buf = append(buf, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".preflight-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(buf); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func sha256HexFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return sha256Hex(b)
}

func shortHash(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

func orDefault(v, d string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return d
}

func otherSideOf(side string) string {
	if side == protocol.SideBlue {
		return protocol.SideRed
	}
	return protocol.SideBlue
}
