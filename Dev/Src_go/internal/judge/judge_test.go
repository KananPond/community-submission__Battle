package judge

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"firefight/internal/bots"
	"firefight/internal/protocol"
	"firefight/internal/replay"
	"firefight/internal/sim"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv("JUDGE_HELPER_MODE"); mode != "" {
		runHelper(mode)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// ---------------------------------------------------------------------------
// 测试用子进程 bot（同一测试二进制自举，TestMain 拦截）
// ---------------------------------------------------------------------------

func runHelper(mode string) {
	lr := protocol.NewLineReader(os.Stdin)
	out := bufio.NewWriter(os.Stdout)
	frames := 0
	runIndex := 1
	if mode == "nondet" || mode == "nondet_both" {
		runIndex = bumpCounter()
	}
	for {
		line, ok := lr.Next()
		if !ok {
			return
		}
		state, err := protocol.DecodeState(line)
		if err != nil {
			fmt.Fprintf(os.Stderr, "helper 解析 State 失败：%v\n", err)
			os.Exit(2)
		}
		frames++

		switch mode {
		case "echo":
			fmt.Fprintf(os.Stderr, "helper stderr turn %d\n", state.Turn)
			writeOrders(out, emptyOrders())
		case "mixed":
			fmt.Fprintln(os.Stderr, "mixed helper")
			if frames == 1 {
				writeOrders(out, mixedOrders(state))
			} else {
				writeOrders(out, emptyOrders())
			}
		case "badjson":
			for i := 0; i < 20; i++ {
				_, _ = out.WriteString("this is not json\n")
			}
			_ = out.Flush()
		case "badjson_once":
			if frames == 1 {
				_, _ = out.WriteString("oops not json\n")
				_ = out.Flush()
				continue
			}
			writeOrders(out, emptyOrders())
		case "bigline":
			if frames == 1 {
				_, _ = out.WriteString(strings.Repeat("x", 300) + "\n")
				_ = out.Flush()
				continue
			}
			writeOrders(out, emptyOrders())
		case "invalidframe":
			if frames == 1 {
				_, _ = out.WriteString("{\"version\":\"bad\"}\n")
				_ = out.Flush()
				continue
			}
			writeOrders(out, emptyOrders())
		case "nullorders":
			if frames == 1 {
				_, _ = out.WriteString("{\"version\":2,\"orders\":null}\n")
				_ = out.Flush()
				continue
			}
			writeOrders(out, emptyOrders())
		case "mixedtyped":
			if frames == 1 {
				u := state.Units[0]
				payload := map[string]any{"version": protocol.ProtocolVersion, "orders": []any{
					firstUnitMove(state),
					map[string]any{"unit": 123, "type": "posture"},
					map[string]any{"unit": u.ID, "type": "posture", "value": protocol.PostureCombat},
				}}
				b, _ := json.Marshal(payload)
				_, _ = out.Write(b)
				_ = out.WriteByte('\n')
				_ = out.Flush()
			} else {
				writeOrders(out, emptyOrders())
			}
		case "crash":
			fmt.Fprintln(os.Stderr, "boom from helper")
			os.Exit(3)
		case "passthenexit0":
			writeOrders(out, emptyOrders())
			os.Exit(0)
		case "passthenexit3":
			writeOrders(out, emptyOrders())
			os.Exit(3)
		case "timeout":
			time.Sleep(10 * time.Second)
		case "extra":
			if frames == 1 {
				lineBytes, encErr := protocol.EncodeLine(emptyOrders())
				if encErr != nil {
					os.Exit(2)
				}
				// 两行一次写出，模拟 bot 多打了一行
				_, _ = out.WriteString(string(lineBytes) + "\n" + string(lineBytes) + "\n")
				_ = out.Flush()
			} else {
				writeOrders(out, emptyOrders())
			}
		case "nondet", "nondet_both":
			if frames == 1 && runIndex%2 == 0 {
				writeOrders(out, &protocol.Orders{Orders: []protocol.Order{firstUnitMove(state)}})
			} else {
				writeOrders(out, emptyOrders())
			}
		default:
			fmt.Fprintf(os.Stderr, "未知 helper mode %s\n", mode)
			os.Exit(2)
		}
	}
}

func writeOrders(out *bufio.Writer, o *protocol.Orders) {
	line, err := protocol.EncodeLine(o)
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper 编码 Orders 失败：%v\n", err)
		os.Exit(2)
	}
	_, _ = out.Write(line)
	_ = out.WriteByte('\n')
	_ = out.Flush()
}

func bumpCounter() int {
	path := os.Getenv("JUDGE_COUNTER_FILE")
	if path == "" {
		return 1
	}
	raw, _ := os.ReadFile(path)
	n, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	n++
	_ = os.WriteFile(path, []byte(strconv.Itoa(n)), 0o644)
	return n
}

func firstUnitMove(state *protocol.State) protocol.Order {
	if state == nil || len(state.Units) == 0 {
		return protocol.Order{}
	}
	u := state.Units[0]
	cols, rows := protocol.GridCols, protocol.GridRows
	if state.Terrain.Grid[0] > 0 && state.Terrain.Grid[1] > 0 {
		cols, rows = state.Terrain.Grid[0], state.Terrain.Grid[1]
	}
	for _, n := range protocol.Neighbors(u.Pos) {
		if n[0] >= 0 && n[0] < cols && n[1] >= 0 && n[1] < rows {
			return protocol.Order{Unit: u.ID, Type: protocol.OrderMove, Path: []protocol.Pos{u.Pos, n}}
		}
	}
	return protocol.Order{Unit: u.ID, Type: protocol.OrderPosture, Value: protocol.PostureCombat}
}

func mixedOrders(state *protocol.State) *protocol.Orders {
	valid := firstUnitMove(state)
	secondMove := valid
	version := protocol.ProtocolVersion
	return &protocol.Orders{
		Version: &version,
		Orders: []protocol.Order{
			valid,
			{Unit: "ghost-unit-xyz", Type: protocol.OrderFire, Target: "ghost-target"},
			secondMove,
		},
	}
}

// ---------------------------------------------------------------------------
// 测试辅助
// ---------------------------------------------------------------------------

func helperFactory(t *testing.T, mode, name string, policy Policy, env ...string) func() (sim.Commander, error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("取测试二进制路径失败：%v", err)
	}
	fullEnv := append([]string{"JUDGE_HELPER_MODE=" + mode}, env...)
	return func() (sim.Commander, error) {
		return StartProcess(ProcessOptions{
			Name: name, Command: exe, Args: []string{"-test.run=^$"},
			Env: fullEnv, Policy: policy,
		})
	}
}

func testScenario() sim.ScenarioConfig {
	return sim.ScenarioConfig{MapID: "c01-burghaun", Seed: 7}
}

func TestRunInProcBenchmark(t *testing.T) {
	policy := DefaultPolicy()
	policy.TurnTimeout = 3 * time.Second
	rep, rec, err := Run(Config{
		Scenario: testScenario(),
		Blue: func() (sim.Commander, error) {
			return bots.NewBenchmark(protocol.SideBlue, "medium")
		},
		Red: func() (sim.Commander, error) {
			return bots.NewBenchmark(protocol.SideRed, "medium")
		},
		MaxTurns: 2,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if rec == nil {
		t.Fatal("应返回第一跑回放")
	}
	if rep.Final.Source != "engine" || rep.Final.Winner != rep.Engine.Winner || rep.Final.Verdict != rep.Engine.Verdict {
		t.Fatalf("无判罚时应沿用引擎判定：%+v / engine=%+v", rep.Final, rep.Engine)
	}
	if rep.Rerun == nil || !rep.Rerun.Checked || !rep.Rerun.Identical {
		t.Fatalf("确定性复核应通过：%+v", rep.Rerun)
	}
	if rep.ReplayVerify == nil || !rep.ReplayVerify.OK {
		t.Fatalf("第一跑回放复核失败：%+v", rep.ReplayVerify)
	}
	if rep.Rerun.Verify == nil || !rep.Rerun.Verify.OK {
		t.Fatalf("第二跑回放复核失败：%+v", rep.Rerun.Verify)
	}
	if len(rep.Penalties) != 0 {
		t.Fatalf("不应有判罚：%+v", rep.Penalties)
	}
	for side, st := range map[string]SideStats{"blue": rep.Blue, "red": rep.Red} {
		if st.Turns == 0 || st.Turns != len(st.PlanTimesMS) {
			t.Fatalf("%s 回合/计时统计异常：%+v", side, st)
		}
		if st.Timeouts != 0 || st.Crashed || st.Forfeited || st.Violations != 0 {
			t.Fatalf("%s 不应有异常：%+v", side, st)
		}
		if st.TotalMS <= 0 || st.AvgMS <= 0 || st.MaxMS <= 0 {
			t.Fatalf("%s 用时统计异常：%+v", side, st)
		}
	}
	if len(rec.Turns) != rep.Engine.Turns {
		t.Fatalf("回放回合数 %d 与结果 %d 不一致", len(rec.Turns), rep.Engine.Turns)
	}
}

func TestRunProcessEcho(t *testing.T) {
	policy := DefaultPolicy()
	policy.TurnTimeout = 2 * time.Second
	rep, rec, err := Run(Config{
		Scenario: testScenario(),
		Blue:     helperFactory(t, "echo", "echo-blue", policy),
		Red:      helperFactory(t, "echo", "echo-red", policy),
		MaxTurns: 2,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if rep.Final.Source != "engine" {
		t.Fatalf("应无判罚：%+v penalties=%+v", rep.Final, rep.Penalties)
	}
	if rep.Rerun == nil || !rep.Rerun.Identical {
		t.Fatalf("复核应一致：%+v", rep.Rerun)
	}
	if rep.Blue.Turns != 2 || rep.Blue.Responses != 2 || rep.Red.Turns != 2 {
		t.Fatalf("进程 bot 回合/响应统计异常：blue=%+v red=%+v", rep.Blue, rep.Red)
	}
	if len(rep.Blue.PlanTimesMS) != 2 || rep.Blue.MaxMS <= 0 || rep.Blue.AvgMS <= 0 {
		t.Fatalf("用时统计异常：%+v", rep.Blue)
	}
	if !strings.Contains(rep.Blue.StderrTail, "helper stderr") {
		t.Fatalf("stderr 诊断尾部应被收集：%q", rep.Blue.StderrTail)
	}
	if rep.Blue.Violations != 0 || rep.Blue.Timeouts != 0 || rep.Blue.Crashed {
		t.Fatalf("echo helper 不应有违规：%+v", rep.Blue)
	}
	if len(rec.Turns) != 2 {
		t.Fatalf("应记录 2 回合，得到 %d", len(rec.Turns))
	}
}

func TestMixedOrdersDropInvalidKeepValid(t *testing.T) {
	policy := DefaultPolicy()
	policy.TurnTimeout = 2 * time.Second
	rep, rec, err := Run(Config{
		Scenario: testScenario(),
		Blue:     helperFactory(t, "mixed", "mixed-blue", policy),
		Red:      helperFactory(t, "echo", "echo-red", policy),
		MaxTurns: 1,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if rep.Blue.InvalidOrders != 2 || rep.Blue.Violations != 2 {
		t.Fatalf("应逐条丢弃 2 条非法命令并记 2 次违规：%+v", rep.Blue)
	}
	if rep.Blue.Responses != 1 {
		t.Fatalf("合法帧应计为 1 次响应：%+v", rep.Blue)
	}
	kinds := 0
	for _, v := range rep.Blue.ViolationLog {
		if v.Kind == ViolationInvalidOrder {
			kinds++
		}
	}
	if kinds != 2 {
		t.Fatalf("违规类型应为 2 条 invalid_order：%+v", rep.Blue.ViolationLog)
	}
	if len(rep.Penalties) != 0 || rep.Final.Source != "engine" {
		t.Fatalf("未超违规上限不应判罚：penalties=%+v final=%+v", rep.Penalties, rep.Final)
	}
	if len(rec.Turns) != 1 || rec.Turns[0].BlueOrders == nil || len(rec.Turns[0].BlueOrders.Orders) != 1 {
		t.Fatalf("回放应保留唯一合法命令：%+v", rec.Turns[0].BlueOrders)
	}
	if got := rec.Turns[0].BlueOrders.Orders[0]; got.Unit == "" || got.Type != protocol.OrderMove {
		t.Fatalf("保留的命令应为首个单位 move，得到 %+v", got)
	}
	if len(rec.Turns[0].BlueSubmit.Errors) != 0 {
		t.Fatalf("筛过的命令不应触发整帧结构错误：%+v", rec.Turns[0].BlueSubmit.Errors)
	}
}

func TestInvalidJSONAdvancesNextTurnWithoutTimeout(t *testing.T) {
	policy := DefaultPolicy()
	policy.TurnTimeout = 2 * time.Second
	policy.Rerun = false
	rep, _, err := Run(Config{
		Scenario: testScenario(),
		Blue:     helperFactory(t, "badjson_once", "badjson-blue", policy),
		Red:      helperFactory(t, "echo", "echo-red", policy),
		MaxTurns: 2,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if rep.Blue.Violations != 1 || len(rep.Blue.ViolationLog) != 1 ||
		rep.Blue.ViolationLog[0].Kind != ViolationInvalidJSON {
		t.Fatalf("应记录 1 次 invalid_json：%+v", rep.Blue)
	}
	if rep.Blue.Turns != 2 || rep.Blue.Responses != 1 || rep.Blue.Timeouts != 0 || rep.Blue.MaxMS >= 2000 {
		t.Fatalf("坏行应只作废本回合并在下一回合正常对齐：%+v", rep.Blue)
	}
	if rep.Rerun == nil || rep.Rerun.Checked {
		t.Fatalf("Rerun=false 应反映在报告里：%+v", rep.Rerun)
	}
	if rep.Final.Source != "engine" || len(rep.Penalties) != 0 {
		t.Fatalf("单次违规不应判负：%+v penalties=%+v", rep.Final, rep.Penalties)
	}
}

func TestViolationLimitForfeit(t *testing.T) {
	policy := DefaultPolicy()
	policy.TurnTimeout = 2 * time.Second
	policy.MaxViolations = 3
	policy.Rerun = false
	rep, rec, err := Run(Config{
		Scenario: testScenario(),
		Blue:     helperFactory(t, "badjson", "badjson-blue", policy),
		Red:      helperFactory(t, "echo", "echo-red", policy),
		MaxTurns: 2,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if !rep.Blue.Forfeited || rep.Blue.ForfeitCode != CodeViolations {
		t.Fatalf("超限应判负：%+v", rep.Blue)
	}
	if rep.Blue.Violations != 4 {
		t.Fatalf("超过上限 3 应在第 4 次违规触发判负，得到 %d", rep.Blue.Violations)
	}
	if rep.Blue.InvalidOrders != 0 {
		t.Fatalf("非法 JSON 不应计入 invalid_orders：%+v", rep.Blue)
	}
	if rep.Final.Winner != protocol.SideRed || rep.Final.Verdict != VerdictForfeit || rep.Final.Source != "penalty" {
		t.Fatalf("最终裁定应为红方 J-FORFEIT：%+v", rep.Final)
	}
	if len(rep.Penalties) != 1 || rep.Penalties[0].Side != protocol.SideBlue || rep.Penalties[0].Code != CodeViolations {
		t.Fatalf("判罚记录异常：%+v", rep.Penalties)
	}
	if len(rec.Turns) != 2 {
		t.Fatalf("判负后对局应照常结算满 2 回合，得到 %d", len(rec.Turns))
	}
}

func TestTimeoutKillsProcessAndContinues(t *testing.T) {
	policy := DefaultPolicy()
	policy.TurnTimeout = 150 * time.Millisecond
	policy.Rerun = false
	rep, rec, err := Run(Config{
		Scenario: testScenario(),
		Blue:     helperFactory(t, "timeout", "slow-blue", policy),
		Red:      helperFactory(t, "echo", "echo-red", policy),
		MaxTurns: 2,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if rep.Blue.Timeouts != 1 || len(rep.Blue.TimeoutTurns) != 1 || rep.Blue.TimeoutTurns[0] != 1 {
		t.Fatalf("应记录第 1 回合超时：%+v", rep.Blue)
	}
	if rep.Blue.Crashed || rep.Blue.Forfeited || len(rep.Penalties) != 0 {
		t.Fatalf("超时不应判负（R-8.3）：stats=%+v penalties=%+v", rep.Blue, rep.Penalties)
	}
	if rep.Blue.Turns != 1 || rep.Blue.Responses != 0 {
		t.Fatalf("超时后进程应终止、后续回合不再下发：%+v", rep.Blue)
	}
	if len(rep.Blue.PlanTimesMS) != 1 || rep.Blue.PlanTimesMS[0] < 100 {
		t.Fatalf("超时回合用时应接近限时：%+v", rep.Blue.PlanTimesMS)
	}
	if rep.Red.Turns != 2 || len(rec.Turns) != 2 {
		t.Fatalf("对局应照常结算 2 回合：red=%+v replay=%d", rep.Red, len(rec.Turns))
	}
	if len(rec.Turns[1].BlueOrders.Orders) != 0 {
		t.Fatalf("超时后蓝方命令应为空：%+v", rec.Turns[1].BlueOrders)
	}
	if rep.Final.Source != "engine" {
		t.Fatalf("超时对局应走引擎判定：%+v", rep.Final)
	}
}

func TestCrashForfeit(t *testing.T) {
	policy := DefaultPolicy()
	policy.TurnTimeout = 2 * time.Second
	policy.Rerun = false
	rep, rec, err := Run(Config{
		Scenario: testScenario(),
		Blue:     helperFactory(t, "crash", "crash-blue", policy),
		Red:      helperFactory(t, "echo", "echo-red", policy),
		MaxTurns: 2,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if !rep.Blue.Crashed || !rep.Blue.Forfeited || rep.Blue.ForfeitCode != CodeCrash {
		t.Fatalf("崩溃应判负：%+v", rep.Blue)
	}
	if rep.Blue.ExitCode == nil || *rep.Blue.ExitCode != 3 {
		t.Fatalf("应记录退出码 3：%+v", rep.Blue.ExitCode)
	}
	if !strings.Contains(rep.Blue.ExitDetail, "退出码 3") {
		t.Fatalf("退出详情应包含退出码：%q", rep.Blue.ExitDetail)
	}
	if !strings.Contains(rep.Blue.StderrTail, "boom from helper") {
		t.Fatalf("应收集崩溃前 stderr：%q", rep.Blue.StderrTail)
	}
	if rep.Final.Winner != protocol.SideRed || rep.Final.Verdict != VerdictForfeit || rep.Final.Source != "penalty" {
		t.Fatalf("最终裁定应为红方 J-FORFEIT：%+v", rep.Final)
	}
	if len(rep.Penalties) != 1 || rep.Penalties[0].Code != CodeCrash || rep.Penalties[0].Run != 1 {
		t.Fatalf("判罚记录异常：%+v", rep.Penalties)
	}
	if len(rec.Turns) != 2 || len(rec.Turns[1].BlueOrders.Orders) != 0 {
		t.Fatalf("崩溃后对局应继续且蓝方空命令：%d 回合", len(rec.Turns))
	}
}

func TestEarlyExitZeroIsCrash(t *testing.T) {
	policy := DefaultPolicy()
	policy.TurnTimeout = 2 * time.Second
	policy.Rerun = false
	rep, _, err := Run(Config{
		Scenario: testScenario(),
		Blue:     helperFactory(t, "passthenexit0", "exit0-blue", policy),
		Red:      helperFactory(t, "echo", "echo-red", policy),
		MaxTurns: 2,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if !rep.Blue.Crashed || !rep.Blue.Forfeited || rep.Blue.ForfeitCode != CodeCrash {
		t.Fatalf("提前退出（即使退出码 0）应判负：%+v", rep.Blue)
	}
	if rep.Blue.ExitCode == nil || *rep.Blue.ExitCode != 0 {
		t.Fatalf("应记录退出码 0：%+v", rep.Blue.ExitCode)
	}
	if rep.Final.Winner != protocol.SideRed || rep.Final.Verdict != VerdictForfeit {
		t.Fatalf("最终裁定应为红方胜：%+v", rep.Final)
	}
}

func TestExitNonzeroAfterFinalResponseIsCrash(t *testing.T) {
	policy := DefaultPolicy()
	policy.TurnTimeout = 2 * time.Second
	policy.Rerun = false
	rep, _, err := Run(Config{
		Scenario: testScenario(),
		Blue:     helperFactory(t, "passthenexit3", "exit3-blue", policy),
		Red:      helperFactory(t, "echo", "echo-red", policy),
		MaxTurns: 1,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if !rep.Blue.Crashed || !rep.Blue.Forfeited || rep.Blue.ForfeitCode != CodeCrash {
		t.Fatalf("末回合应答后非零退出仍应判负：%+v", rep.Blue)
	}
	if rep.Blue.ExitCode == nil || *rep.Blue.ExitCode != 3 {
		t.Fatalf("应记录退出码 3：%+v", rep.Blue)
	}
	if rep.Final.Winner != protocol.SideRed || rep.Final.Verdict != VerdictForfeit {
		t.Fatalf("最终裁定应为红方胜：%+v", rep.Final)
	}
}

func TestExtraOutputViolation(t *testing.T) {
	policy := DefaultPolicy()
	policy.TurnTimeout = 2 * time.Second
	policy.Rerun = false
	rep, _, err := Run(Config{
		Scenario: testScenario(),
		Blue:     helperFactory(t, "extra", "extra-blue", policy),
		Red:      helperFactory(t, "echo", "echo-red", policy),
		MaxTurns: 2,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if rep.Blue.Violations != 1 || len(rep.Blue.ViolationLog) != 1 ||
		rep.Blue.ViolationLog[0].Kind != ViolationExtraOutput {
		t.Fatalf("应记录 1 次 extra_output 违规：%+v", rep.Blue)
	}
	if rep.Blue.Responses != 2 || rep.Blue.Turns != 2 {
		t.Fatalf("两回合都应有正常响应：%+v", rep.Blue)
	}
	if rep.Final.Source != "engine" || len(rep.Penalties) != 0 {
		t.Fatalf("单次额外输出不应判负：%+v", rep.Final)
	}
}

func TestLineTooLongAndInvalidFrameRecover(t *testing.T) {
	policy := DefaultPolicy()
	policy.TurnTimeout = 2 * time.Second
	policy.Rerun = false
	policy.MaxLineBytes = 128

	rep, _, err := Run(Config{
		Scenario: testScenario(),
		Blue:     helperFactory(t, "bigline", "big-blue", policy),
		Red:      helperFactory(t, "echo", "echo-red", policy),
		MaxTurns: 2,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if rep.Blue.Violations != 1 || rep.Blue.ViolationLog[0].Kind != ViolationLineTooLong {
		t.Fatalf("超长行应记 line_too_long：%+v", rep.Blue)
	}
	if rep.Blue.Responses != 1 || rep.Blue.Timeouts != 0 {
		t.Fatalf("超长行应在下一回合恢复且不超时：%+v", rep.Blue)
	}

	rep2, _, err := Run(Config{
		Scenario: testScenario(),
		Blue:     helperFactory(t, "invalidframe", "frame-blue", policy),
		Red:      helperFactory(t, "echo", "echo-red", policy),
		MaxTurns: 2,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if rep2.Blue.Violations != 1 || rep2.Blue.ViolationLog[0].Kind != ViolationInvalidFrame {
		t.Fatalf("缺 orders 数组应记 invalid_frame：%+v", rep2.Blue)
	}
	if rep2.Blue.Responses != 1 || rep2.Blue.Timeouts != 0 {
		t.Fatalf("非法帧之后应下一回合恢复且不超时：%+v", rep2.Blue)
	}
}

func TestNondeterminismAttributionBlue(t *testing.T) {
	policy := DefaultPolicy()
	policy.TurnTimeout = 2 * time.Second
	counter := filepath.Join(t.TempDir(), "blue-count")
	env := "JUDGE_COUNTER_FILE=" + counter
	rep, _, err := Run(Config{
		Scenario: testScenario(),
		Blue:     helperFactory(t, "nondet", "nondet-blue", policy, env),
		Red:      helperFactory(t, "echo", "echo-red", policy),
		MaxTurns: 1,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if rep.Rerun == nil || !rep.Rerun.Checked || rep.Rerun.Identical {
		t.Fatalf("两跑应有差异：%+v", rep.Rerun)
	}
	if rep.Rerun.EngineIssue || rep.Rerun.Attribution != protocol.SideBlue || rep.Rerun.FirstMismatchTurn != 1 {
		t.Fatalf("首差异应归责蓝方第 1 回合：%+v", rep.Rerun)
	}
	if rep.Final.Winner != protocol.SideRed || rep.Final.Verdict != VerdictNondet || rep.Final.Source != "penalty" {
		t.Fatalf("最终裁定应为红方 J-NONDET：%+v", rep.Final)
	}
	if len(rep.Penalties) != 1 || rep.Penalties[0].Side != protocol.SideBlue ||
		rep.Penalties[0].Code != CodeNondeterminism || rep.Penalties[0].Run != 2 {
		t.Fatalf("判罚记录异常：%+v", rep.Penalties)
	}
	if rep.ReplayVerify == nil || !rep.ReplayVerify.OK || rep.Rerun.Verify == nil || !rep.Rerun.Verify.OK {
		t.Fatalf("两跑回放自身复核都应通过：%+v / %+v", rep.ReplayVerify, rep.Rerun.Verify)
	}
}

func TestNondeterminismBothVoid(t *testing.T) {
	policy := DefaultPolicy()
	policy.TurnTimeout = 2 * time.Second
	dir := t.TempDir()
	blueCounter := filepath.Join(dir, "blue-count")
	redCounter := filepath.Join(dir, "red-count")
	rep, _, err := Run(Config{
		Scenario: testScenario(),
		Blue: helperFactory(t, "nondet", "nondet-blue", policy,
			"JUDGE_COUNTER_FILE="+blueCounter),
		Red: helperFactory(t, "nondet_both", "nondet-red", policy,
			"JUDGE_COUNTER_FILE="+redCounter),
		MaxTurns: 1,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if rep.Rerun == nil || rep.Rerun.Identical || rep.Rerun.Attribution != "both" || rep.Rerun.EngineIssue {
		t.Fatalf("双方都变应归责 both：%+v", rep.Rerun)
	}
	if rep.Final.Winner != SideVoid || rep.Final.Verdict != VerdictVoid || rep.Final.Source != "void" {
		t.Fatalf("双方非确定性应判 void：%+v", rep.Final)
	}
	if len(rep.Penalties) != 2 {
		t.Fatalf("应有双方两条 NONDETERMINISM 判罚：%+v", rep.Penalties)
	}
}

func TestStartupFailureForfeit(t *testing.T) {
	policy := DefaultPolicy()
	policy.Rerun = false
	policy.TurnTimeout = 2 * time.Second
	rep, rec, err := Run(Config{
		Scenario: testScenario(),
		Blue: func() (sim.Commander, error) {
			return nil, errors.New("no such executable")
		},
		Red:      helperFactory(t, "echo", "echo-red", policy),
		BlueName: "missing-blue",
		MaxTurns: 1,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if rep.Blue.Name != "missing-blue" || !rep.Blue.Forfeited || rep.Blue.ForfeitCode != CodeStartup {
		t.Fatalf("启动失败应记 STARTUP 判负：%+v", rep.Blue)
	}
	if !strings.Contains(rep.Blue.ForfeitDetail, "no such executable") {
		t.Fatalf("应保留启动失败原因：%q", rep.Blue.ForfeitDetail)
	}
	if rep.Final.Winner != protocol.SideRed || rep.Final.Verdict != VerdictForfeit {
		t.Fatalf("最终裁定应为红方胜：%+v", rep.Final)
	}
	if len(rep.Penalties) != 1 || rep.Penalties[0].Code != CodeStartup {
		t.Fatalf("判罚记录异常：%+v", rep.Penalties)
	}
	if rec == nil || len(rec.Turns) != 1 {
		t.Fatalf("启动失败仍应产出空命令回放：%+v", rec)
	}
	if rec.Scenario.BlueBot != "missing-blue" {
		t.Fatalf("回放应记录参赛身份名：%q", rec.Scenario.BlueBot)
	}
}

func TestBothStartupFailVoid(t *testing.T) {
	policy := DefaultPolicy()
	policy.Rerun = false
	fail := func() (sim.Commander, error) { return nil, errors.New("missing") }
	rep, _, err := Run(Config{
		Scenario: testScenario(),
		Blue:     fail, Red: fail,
		MaxTurns: 1, Policy: policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if rep.Final.Winner != SideVoid || rep.Final.Verdict != VerdictVoid {
		t.Fatalf("双方启动失败应判 void：%+v", rep.Final)
	}
	if len(rep.Penalties) != 2 {
		t.Fatalf("应有两条 STARTUP 判罚：%+v", rep.Penalties)
	}
}

func TestCompareReplaysAttributionAndEngineIssue(t *testing.T) {
	empty := &protocol.Orders{Orders: []protocol.Order{}}
	blueMove := &protocol.Orders{Orders: []protocol.Order{{Unit: "b-1", Type: protocol.OrderPosture, Value: protocol.PostureCombat}}}
	redMove := &protocol.Orders{Orders: []protocol.Order{{Unit: "r-1", Type: protocol.OrderPosture, Value: protocol.PostureCombat}}}
	base := func() *replay.File {
		f := &replay.File{
			Initial: replay.Frame{Turn: 0},
			Turns: []replay.Frame{{
				Turn: 1, StateTurn: 2, BlueOrders: empty, RedOrders: empty,
				Units: []replay.UnitState{{ID: "b-1", Pos: protocol.Pos{1, 1}}},
			}},
			Outcome: replay.Outcome{Turns: 1, Winner: "draw", Verdict: "C3"},
		}
		f.Initial.Digest = f.Initial.CoreDigest()
		f.Turns[0].Digest = f.Turns[0].CoreDigest()
		return f
	}

	a := base()
	b := base()
	if res := compareReplays(a, b); !res.Identical || res.EngineIssue {
		t.Fatalf("相同回放应 identical：%+v", res)
	}

	// 只有蓝方 Orders 不同 → 归责蓝
	bBlue := base()
	bBlue.Turns[0].BlueOrders = blueMove
	bBlue.Turns[0].Digest = bBlue.Turns[0].CoreDigest()
	res := compareReplays(a, bBlue)
	if res.Identical || res.EngineIssue || res.Attribution != protocol.SideBlue || res.FirstMismatchTurn != 1 {
		t.Fatalf("蓝方 Orders 不同应归责 blue：%+v", res)
	}

	// 蓝红都不同 → both
	bBoth := base()
	bBoth.Turns[0].BlueOrders = blueMove
	bBoth.Turns[0].RedOrders = redMove
	bBoth.Turns[0].Digest = bBoth.Turns[0].CoreDigest()
	res = compareReplays(a, bBoth)
	if res.Identical || res.EngineIssue || res.Attribution != "both" {
		t.Fatalf("双方 Orders 不同应归责 both：%+v", res)
	}

	// Orders 相同但快照不同 → 引擎问题
	bEngine := base()
	bEngine.Turns[0].Totals = replay.Pair{Blue: 9, Red: 1}
	bEngine.Turns[0].Digest = bEngine.Turns[0].CoreDigest()
	res = compareReplays(a, bEngine)
	if res.Identical || !res.EngineIssue || res.Attribution != "engine" {
		t.Fatalf("同 Orders 不同快照应判引擎问题：%+v", res)
	}

	// 逐帧相同但终局不同 → 引擎问题
	bOutcome := base()
	bOutcome.Outcome.Winner = "red"
	res = compareReplays(a, bOutcome)
	if res.Identical || !res.EngineIssue || res.FirstMismatchTurn != -1 {
		t.Fatalf("终局不一致应判引擎问题：%+v", res)
	}

	// 引擎问题优先 void
	rep := &Report{Engine: &a.Outcome, Penalties: []Penalty{{Side: protocol.SideBlue, Code: CodeCrash, Run: 1}}}
	fin := decideFinal(rep, true, "engine boom")
	if fin.Winner != SideVoid || fin.Verdict != VerdictVoid {
		t.Fatalf("引擎问题应判 void：%+v", fin)
	}
}

func TestSanitizeOrdersUnit(t *testing.T) {
	// 直接校验跨命令约束：第一条合法，第二条同单位第二个主行动应被丢
	st := &protocol.State{
		Version: protocol.ProtocolVersion, Turn: 1, Phase: protocol.PhasePlanning, Side: protocol.SideBlue,
		Units: []protocol.UnitView{{
			ID: "b-1", Kind: "test", Pos: protocol.Pos{5, 5},
			Cohesion: protocol.CohesionFormed,
			// 非步兵：不带 form / strength
		}},
		VisibleEnemies: []protocol.EnemyView{},
		Terrain:        protocol.TerrainView{Grid: [2]int{protocol.GridCols, protocol.GridRows}},
	}
	payload := &protocol.Orders{Orders: []protocol.Order{
		{Unit: "b-1", Type: protocol.OrderMove, Path: []protocol.Pos{{5, 5}, {6, 5}}},
		{Unit: "b-1", Type: protocol.OrderMove, Path: []protocol.Pos{{5, 5}, {5, 6}}},
	}}
	clean, frameViol, viols := sanitizeOrders(payload, st, protocol.DefaultGrid, 1)
	if frameViol != nil {
		t.Fatalf("不应是帧级错误：%+v", frameViol)
	}
	if len(clean.Orders) != 1 || len(viols) != 1 || viols[0].Kind != ViolationInvalidOrder {
		t.Fatalf("应保留 1 条、丢 1 条：clean=%d viols=%+v", len(clean.Orders), viols)
	}
	// 帧头版本错误整帧丢弃
	badVer := 99
	clean, frameViol, _ = sanitizeOrders(&protocol.Orders{Version: &badVer, Orders: []protocol.Order{}}, st, protocol.DefaultGrid, 1)
	if frameViol == nil || frameViol.Kind != ViolationInvalidFrame || len(clean.Orders) != 0 {
		t.Fatalf("版本不符应整帧丢弃：frame=%+v clean=%+v", frameViol, clean)
	}
	// 协议 R-9.2 要求 orders 必须是数组：null / 缺省整帧拒绝，但不得拖成超时
	clean, frameViol, viols = sanitizeOrders(&protocol.Orders{}, st, protocol.DefaultGrid, 1)
	if frameViol == nil || frameViol.Kind != ViolationInvalidFrame || len(clean.Orders) != 0 || len(viols) != 0 {
		t.Fatalf("nil orders 应整帧拒绝：frame=%+v viols=%+v clean=%+v", frameViol, viols, clean)
	}
	raw, _ := json.Marshal(emptyOrders())
	if !strings.Contains(string(raw), `"orders":[]`) {
		t.Fatalf("空命令序列化应为 orders:[]：%s", raw)
	}
	// 内置 SimpleBot 即使没有单位可下单也必须输出非 nil 数组
	simpleOut, err := bots.NewMediumBot(protocol.SideBlue).Plan(&protocol.State{})
	if err != nil || simpleOut.Orders == nil {
		t.Fatalf("内置 medium bot 应输出非 nil orders 数组：out=%+v err=%v", simpleOut, err)
	}
}

func TestNullOrdersFrameViolatedOnceWithoutTimeout(t *testing.T) {
	policy := DefaultPolicy()
	policy.TurnTimeout = 2 * time.Second
	policy.Rerun = false
	rep, rec, err := Run(Config{
		Scenario: testScenario(),
		Blue:     helperFactory(t, "nullorders", "null-blue", policy),
		Red:      helperFactory(t, "echo", "echo-red", policy),
		MaxTurns: 2,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if rep.Blue.Violations != 1 || rep.Blue.ViolationLog[0].Kind != ViolationInvalidFrame || rep.Blue.Timeouts != 0 {
		t.Fatalf("orders:null 应记一次违规且不超时：%+v", rep.Blue)
	}
	if rep.Blue.Responses != 1 || len(rec.Turns) != 2 {
		t.Fatalf("下一回合应正常接收：%+v", rep.Blue)
	}
}

func TestMalformedOrderKeepsTypedSiblings(t *testing.T) {
	policy := DefaultPolicy()
	policy.TurnTimeout = 2 * time.Second
	policy.Rerun = false
	rep, rec, err := Run(Config{
		Scenario: testScenario(),
		Blue:     helperFactory(t, "mixedtyped", "mixed-typed-blue", policy),
		Red:      helperFactory(t, "echo", "echo-red", policy),
		MaxTurns: 1,
		Policy:   policy,
	})
	if err != nil {
		t.Fatalf("Run 失败：%v", err)
	}
	if rep.Blue.InvalidOrders != 1 || rep.Blue.Timeouts != 0 {
		t.Fatalf("类型错误的命令应只丢一条：%+v", rep.Blue)
	}
	if len(rec.Turns[0].BlueOrders.Orders) != 2 {
		t.Fatalf("同帧两条合法命令应保留：%+v", rec.Turns[0].BlueOrders)
	}
}
