package rating

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"firefight/internal/replay"
)

// LoadStateFile 读取上一轮 ratings.json，也兼容直接的 {id: Player} map 或 Player 数组。
func LoadStateFile(path string) (map[string]Player, Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, Config{}, err
	}
	var state StateFile
	if err := json.Unmarshal(raw, &state); err == nil && state.Players != nil {
		cfg := state.Config
		if cfg.DefaultRD == 0 {
			cfg = DefaultConfig()
		}
		cfg, err = normalizeConfig(cfg)
		if err != nil {
			return nil, Config{}, err
		}
		for k, p := range state.Players {
			if p.ID == "" {
				p.ID = k
			}
			if err := validatePlayer(p); err != nil {
				return nil, Config{}, err
			}
			state.Players[k] = p
		}
		return state.Players, cfg, nil
	}

	// 兼容简单 map[string]{rating,rd,volatility}
	var rawMap map[string]map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawMap); err == nil && rawMap != nil {
		out := map[string]Player{}
		for id, fields := range rawMap {
			p, err := playerFromFields(id, fields)
			if err != nil {
				return nil, Config{}, err
			}
			out[id] = p
		}
		return out, DefaultConfig(), nil
	}

	var arr []Player
	if err := json.Unmarshal(raw, &arr); err == nil && arr != nil {
		out := map[string]Player{}
		for _, p := range arr {
			if err := validatePlayer(p); err != nil {
				return nil, Config{}, err
			}
			out[p.ID] = p
		}
		return out, DefaultConfig(), nil
	}
	return nil, Config{}, fmt.Errorf("无法识别 state 文件格式：%s（期望 ratings.json 的 {players:...} 或玩家 map）", path)
}

func playerFromFields(id string, fields map[string]json.RawMessage) (Player, error) {
	p := Player{ID: id}
	if raw, ok := fields["rating"]; ok {
		_ = json.Unmarshal(raw, &p.Rating)
	}
	if raw, ok := fields["rd"]; ok {
		_ = json.Unmarshal(raw, &p.RD)
	} else {
		p.RD = DefaultConfig().DefaultRD
	}
	if raw, ok := fields["volatility"]; ok {
		_ = json.Unmarshal(raw, &p.Volatility)
	} else if raw, ok := fields["sigma"]; ok {
		_ = json.Unmarshal(raw, &p.Volatility)
	} else {
		p.Volatility = DefaultConfig().DefaultVolatility
	}
	return p, validatePlayer(p)
}

// LoadMatchRecords 从一个或多个路径（文件或目录）读取单局结果。
// 支持：单个 MatchRecord JSON、数组 JSON、{"matches":[...]}/{"results":[...]}、JSONL、
// 以及 replay 回放 JSON（取其中的 Outcome 与 Scenario 参赛标签）。
func LoadMatchRecords(paths []string) ([]MatchRecord, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("至少需要一个 --in 结果文件/目录（或位置参数）")
	}
	var out []MatchRecord
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			entries, err := os.ReadDir(path) // 按文件名排序
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				name := e.Name()
				ext := strings.ToLower(filepath.Ext(name))
				if ext != ".json" && ext != ".jsonl" {
					continue
				}
				// 跳过 rate 自身的输出文件，避免把用户重复指向输出目录时报错
				if name == "ratings.json" || name == "ladder.json" || strings.HasSuffix(name, ".judge.json") {
					continue
				}
				recs, err := loadRecordFile(filepath.Join(path, name))
				if err != nil {
					if errors.Is(err, errNotMatchRecord) {
						continue
					}
					return nil, err
				}
				out = append(out, recs...)
			}
			continue
		}
		recs, err := loadRecordFile(path)
		if err != nil {
			return nil, err
		}
		out = append(out, recs...)
	}
	return out, nil
}

func loadRecordFile(path string) ([]MatchRecord, error) {
	if strings.EqualFold(filepath.Ext(path), ".jsonl") {
		return loadJSONL(path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	trim := bytes.TrimSpace(raw)
	if len(trim) == 0 {
		return nil, fmt.Errorf("结果文件为空：%s", path)
	}
	if trim[0] == '[' {
		var recs []MatchRecord
		if err := json.Unmarshal(trim, &recs); err != nil {
			return nil, fmt.Errorf("解析结果数组 %s 失败：%w", path, err)
		}
		if err := validateRecords(recs); err != nil {
			return nil, fmt.Errorf("%s：%w", path, err)
		}
		return recs, nil
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trim, &obj); err != nil {
		return nil, fmt.Errorf("解析 JSON %s 失败：%w", path, err)
	}
	// M5 回放 JSON
	if _, hasInitial := obj["initial"]; hasInitial {
		if _, hasTurns := obj["turns"]; hasTurns {
			f, err := replay.LoadFile(path)
			if err != nil {
				return nil, fmt.Errorf("读取回放 %s 失败：%w", path, err)
			}
			if vr := replay.Verify(f); !vr.OK {
				return nil, fmt.Errorf("回放 %s 确定性复核未通过，拒绝计入天梯：%s", path, vr.Reason)
			}
			blue, red := f.Scenario.BlueBot, f.Scenario.RedBot
			if blue == "" || red == "" || blue == red {
				return nil, fmt.Errorf("回放 %s 的参赛身份缺失或相同（blue=%q red=%q），请改用 arena run --result-json --blue-name/--red-name 输出明确身份", path, blue, red)
			}
			rec := MatchRecord{
				Version: 1, MapID: f.Scenario.MapID, MapName: f.Scenario.MapName, Seed: f.Scenario.Seed,
				Blue: blue, Red: red, Winner: f.Outcome.Winner, Verdict: f.Outcome.Verdict,
				GradeCode: f.Outcome.GradeCode, GradeLabel: f.Outcome.GradeLabel,
				Remaining: FloatPair{Blue: f.Outcome.Remaining.Blue, Red: f.Outcome.Remaining.Red},
				Totals:    FloatPair{Blue: f.Outcome.Totals.Blue, Red: f.Outcome.Totals.Red},
				Turns:     f.Outcome.Turns, Finished: f.Outcome.Finished, Replay: path,
			}
			return []MatchRecord{rec}, nil
		}
	}
	for _, key := range []string{"matches", "results"} {
		if arrRaw, ok := obj[key]; ok {
			var recs []MatchRecord
			if err := json.Unmarshal(arrRaw, &recs); err != nil {
				return nil, fmt.Errorf("解析 %s 的 %s 数组失败：%w", path, key, err)
			}
			if err := validateRecords(recs); err != nil {
				return nil, fmt.Errorf("%s：%w", path, err)
			}
			return recs, nil
		}
	}
	if _, hasBlue := obj["blue"]; hasBlue {
		var rec MatchRecord
		if err := json.Unmarshal(trim, &rec); err != nil {
			return nil, fmt.Errorf("解析单局结果 %s 失败：%w", path, err)
		}
		if err := validateRecords([]MatchRecord{rec}); err != nil {
			return nil, fmt.Errorf("%s：%w", path, err)
		}
		return []MatchRecord{rec}, nil
	}
	return nil, fmt.Errorf("%w：%s", errNotMatchRecord, path)
}

var errNotMatchRecord = errors.New("无法识别为对局结果（不是 MatchRecord、数组、matches/results 包装或回放 JSON）")

func loadJSONL(path string) ([]MatchRecord, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := []MatchRecord{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	line := 0
	for sc.Scan() {
		line++
		txt := strings.TrimSpace(sc.Text())
		if txt == "" {
			continue
		}
		var rec MatchRecord
		if err := json.Unmarshal([]byte(txt), &rec); err != nil {
			return nil, fmt.Errorf("%s 第 %d 行 JSON 解析失败：%w", path, line, err)
		}
		if err := rec.Validate(); err != nil {
			return nil, fmt.Errorf("%s 第 %d 行无效：%w", path, line, err)
		}
		out = append(out, rec)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func validateRecords(recs []MatchRecord) error {
	for i := range recs {
		if recs[i].Version == 0 {
			recs[i].Version = 1
		}
		if err := recs[i].Validate(); err != nil {
			return fmt.Errorf("第 %d 条结果无效：%w", i+1, err)
		}
	}
	return nil
}

// SaveMatchRecord 原子写入一份单局结果 JSON（供 arena rate --in 消费）。
func SaveMatchRecord(path string, rec MatchRecord) error {
	if rec.Version == 0 {
		rec.Version = 1
	}
	if err := rec.Validate(); err != nil {
		return err
	}
	return writeJSONAtomic(path, rec)
}

func writeJSONAtomic(path string, v any) error {
	buf, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeBytesAtomic(path, append(buf, '\n'))
}

func writeBytesAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".rating-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
