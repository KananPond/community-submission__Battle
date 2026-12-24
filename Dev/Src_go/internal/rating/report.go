package rating

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
)

// SaveEvaluation 在 outDir 写出四个标准产物：ratings.json、ladder.json、ladder.svg、index.html。
func SaveEvaluation(outDir string, ev *Evaluation) error {
	if ev == nil || strings.TrimSpace(outDir) == "" {
		return fmt.Errorf("outDir 与 Evaluation 不能为空")
	}
	if err := writeJSONAtomic(filepath.Join(outDir, "ratings.json"), ev.State); err != nil {
		return err
	}
	if err := writeJSONAtomic(filepath.Join(outDir, "ladder.json"), ev.Report); err != nil {
		return err
	}
	if err := writeBytesAtomic(filepath.Join(outDir, "ladder.svg"), []byte(RenderSVG(ev.Report))); err != nil {
		return err
	}
	html, err := RenderHTML(ev.Report)
	if err != nil {
		return err
	}
	return writeBytesAtomic(filepath.Join(outDir, "index.html"), html)
}

func xmlEsc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func f1(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }
func f2(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

func tierColor(tier string) string {
	switch tier {
	case "S":
		return "#f0b429"
	case "A":
		return "#58a6ff"
	case "B":
		return "#45c486"
	case "C":
		return "#9aa7b8"
	default:
		return "#58a6ff"
	}
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 1 {
		return "…"
	}
	return string(r[:n-1]) + "…"
}

// RenderSVG 生成纯静态、可直接用于文档/网页的矢量天梯图（无外部依赖）。
// 横轴为 Glicko 分，圆点为评分点估计，横线与端帽为 rating ± 1.96*RD 的 95% 置信区间。
func RenderSVG(r LadderReport) string {
	const width = 1320
	rowH := 52
	top := 148
	height := top + len(r.Players)*rowH + 88
	if len(r.Players) == 0 {
		height = 290
	}
	plotLeft, plotW := 312.0, 730.0

	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" font-family="Segoe UI, Microsoft YaHei, system-ui, sans-serif">`+"\n", width, height, width, height)
	b.WriteString(`<rect width="100%" height="100%" fill="#0e141d"/>` + "\n")
	b.WriteString(`<text x="28" y="40" fill="#eef4fc" font-size="24" font-weight="700">火力战 · Glicko-2 天梯图</text>` + "\n")
	fmt.Fprintf(&b, `<text x="28" y="67" fill="#95a4b8" font-size="13">规则 R-7.7 / R-1.5 · 计分单位 %s · 更新周期 %s · 初始分 %.0f · τ=%.2f · %d 名选手 / %d 局原始对局</text>`+"\n",
		xmlEsc(r.Unit), xmlEsc(r.Period), r.Config.DefaultRating, r.Config.Tau, len(r.Players), r.Legs)
	// 图例
	b.WriteString(`<circle cx="38" cy="98" r="6" fill="#58a6ff"/><text x="52" y="103" fill="#cbd6e4" font-size="12">评分点估计</text>` + "\n")
	b.WriteString(`<line x1="160" y1="98" x2="198" y2="98" stroke="#8ec5ff" stroke-width="3"/><line x1="160" y1="91" x2="160" y2="105" stroke="#8ec5ff" stroke-width="2"/><line x1="198" y1="91" x2="198" y2="105" stroke="#8ec5ff" stroke-width="2"/><text x="208" y="103" fill="#cbd6e4" font-size="12">95% 置信区间（±1.96·RD）</text>` + "\n")
	if r.TiersEnabled {
		x := 465.0
		for _, t := range []string{"S", "A", "B", "C"} {
			c := tierColor(t)
			fmt.Fprintf(&b, `<rect x="%.0f" y="89" width="20" height="18" rx="4" fill="%s"/><text x="%.0f" y="103" text-anchor="middle" fill="#0e141d" font-size="12" font-weight="700">%s</text>`+"\n", x, c, x+10, t)
			x += 32
		}
	}
	if len(r.Players) == 0 {
		b.WriteString(`<text x="660" y="210" text-anchor="middle" fill="#95a4b8" font-size="18">暂无上榜玩家</text></svg>` + "\n")
		return b.String()
	}

	lo, hi := math.Inf(1), math.Inf(-1)
	for _, row := range r.Players {
		lo = math.Min(lo, math.Min(row.CILow, row.Rating))
		hi = math.Max(hi, math.Max(row.CIHigh, row.Rating))
	}
	lo = math.Min(lo, 1500)
	hi = math.Max(hi, 1500)
	span := hi - lo
	if span < 40 {
		span = 40
	}
	lo -= span * 0.06
	hi += span * 0.06
	xPos := func(v float64) float64 { return plotLeft + (v-lo)/(hi-lo)*plotW }

	bottom := float64(top + len(r.Players)*rowH)
	for i := 0; i <= 6; i++ {
		v := lo + (hi-lo)*float64(i)/6
		x := xPos(v)
		stroke := "#202b38"
		dash := ""
		if i == 3 {
			stroke = "#6c7c91"
			dash = ` stroke-dasharray="5 5"`
		}
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%d" x2="%.1f" y2="%.0f" stroke="%s" stroke-width="1"%s/>`+"\n", x, top-22, x, bottom, stroke, dash)
		fmt.Fprintf(&b, `<text x="%.1f" y="%d" text-anchor="middle" fill="#8f9eb0" font-size="11">%.0f</text>`+"\n", x, top-28, v)
	}
	refX := xPos(1500)
	fmt.Fprintf(&b, `<line x1="%.1f" y1="%d" x2="%.1f" y2="%.0f" stroke="#f0b429" stroke-opacity=".6" stroke-width="1.5" stroke-dasharray="6 6"/><text x="%.1f" y="%.0f" text-anchor="middle" fill="#f0b429" font-size="10">基准 1500</text>`+"\n",
		refX, top-18, refX, bottom, refX, bottom+18)

	b.WriteString(`<text x="312" y="` + strconv.Itoa(top-8) + `" fill="#95a4b8" font-size="11">Glicko 分刻度</text>` + "\n")
	b.WriteString(`<text x="1110" y="` + strconv.Itoa(top-8) + `" fill="#95a4b8" font-size="11">评分 / 变动</text>` + "\n")

	for i, row := range r.Players {
		y := float64(top + i*rowH)
		cy := y + 25
		bg := "#131b26"
		if i%2 == 1 {
			bg = "#17212d"
		}
		fmt.Fprintf(&b, `<g><title>%s · rating %.2f · RD %.2f · CI [%.2f, %.2f] · W/D/L %d/%d/%d</title>`,
			xmlEsc(row.Player), row.Rating, row.RD, row.CILow, row.CIHigh, row.Wins, row.Draws, row.Losses)
		fmt.Fprintf(&b, `<rect x="20" y="%.1f" width="1280" height="46" rx="7" fill="%s"/>`+"\n", y+1, bg)
		fmt.Fprintf(&b, `<text x="34" y="%.1f" fill="#95a4b8" font-size="14" font-weight="600">#%d</text>`+"\n", cy+5, row.Rank)
		fmt.Fprintf(&b, `<text x="76" y="%.1f" fill="#eef4fc" font-size="14" font-weight="600">%s</text>`+"\n", cy+5, xmlEsc(truncateRunes(row.Player, 25)))
		if r.TiersEnabled {
			c := tierColor(row.Tier)
			fmt.Fprintf(&b, `<rect x="252" y="%.1f" width="24" height="21" rx="5" fill="%s"/><text x="264" y="%.1f" text-anchor="middle" fill="#0e141d" font-size="12" font-weight="800">%s</text>`+"\n",
				cy-10, c, cy+5, xmlEsc(row.Tier))
		}

		// 区间误差棒 + 点估计
		xl, xr, xp := xPos(row.CILow), xPos(row.CIHigh), xPos(row.Rating)
		col := tierColor(row.Tier)
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#273445" stroke-width="4"/>`+"\n", plotLeft, cy, plotLeft+plotW, cy)
		fmt.Fprintf(&b, `<line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="3"/><line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="2"/><line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="2"/>`+"\n",
			xl, cy, xr, cy, col, xl, cy-7, xl, cy+7, col, xr, cy-7, xr, cy+7, col)
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="6.5" fill="%s" stroke="#0e141d" stroke-width="2"/>`+"\n", xp, cy, col)

		deltaSign := ""
		if row.RatingDelta > 0 {
			deltaSign = "+"
		}
		fmt.Fprintf(&b, `<text x="1110" y="%.1f" fill="#eef4fc" font-size="14" font-weight="700">%.1f <tspan fill="#9fb0c4" font-size="11">(%s%.1f)</tspan></text>`+"\n",
			cy-1, row.Rating, deltaSign, row.RatingDelta)
		fmt.Fprintf(&b, `<text x="1110" y="%.1f" fill="#95a4b8" font-size="10.5">RD %.1f · W/D/L %d/%d/%d</text>`+"\n", cy+14, row.RD, row.Wins, row.Draws, row.Losses)
		b.WriteString(`</g>` + "\n")
	}
	b.WriteString(`</svg>` + "\n")
	return b.String()
}

// RenderHTML 生成内嵌天梯 SVG、可筛选排行榜和小系列明细的单文件 HTML 报告。
func RenderHTML(r LadderReport) ([]byte, error) {
	svg := RenderSVG(r)
	payload := struct {
		Report LadderReport `json:"report"`
		SVG    string       `json:"svg"`
	}{Report: r, SVG: svg}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	page := strings.Replace(ladderHTML, "__LADDER_DATA__", string(data), 1)
	return []byte(page), nil
}

const ladderHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>火力战 Glicko-2 天梯图</title>
<style>
:root{color-scheme:dark;--bg:#0d131b;--panel:#151d28;--line:#2a3645;--text:#ecf2fa;--muted:#98a6b8;--blue:#58a6ff;--amber:#f0b429}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--text);font:13px/1.45 "Segoe UI","Microsoft YaHei",system-ui,sans-serif}
header{padding:20px 26px 14px;background:linear-gradient(180deg,#182331,#111821);border-bottom:1px solid var(--line)}h1{margin:0 0 8px;font-size:24px}.sub{color:var(--muted)}
.chips{display:flex;gap:7px;flex-wrap:wrap;margin-top:10px}.chip{padding:3px 10px;border:1px solid var(--line);border-radius:999px;background:#1c2836;color:#d4dfeb;font-size:12px}
main{max-width:1380px;margin:0 auto;padding:18px 22px 40px}.cards{display:grid;grid-template-columns:repeat(4,minmax(120px,1fr));gap:12px;margin-bottom:14px}.card{background:var(--panel);border:1px solid var(--line);border-radius:10px;padding:12px 15px}.card b{display:block;font-size:24px}.card span{color:var(--muted);font-size:12px}
.toolbar{display:flex;gap:9px;align-items:center;flex-wrap:wrap;margin:12px 0}.toolbar input,.toolbar select{background:#111923;color:var(--text);border:1px solid var(--line);border-radius:6px;padding:7px 10px;font:inherit}.toolbar input{width:260px}button{background:#223349;color:var(--text);border:1px solid #38506e;border-radius:6px;padding:7px 12px;cursor:pointer;font:inherit}button:hover{border-color:var(--blue)}
.panel{background:var(--panel);border:1px solid var(--line);border-radius:11px;margin-bottom:16px;overflow:auto;box-shadow:0 8px 24px rgba(0,0,0,.22)}#chart{padding:6px}#chart svg{width:100%;height:auto;display:block;min-width:920px}
table{width:100%;border-collapse:collapse;font-size:13px}th,td{padding:9px 11px;border-bottom:1px solid #242f3c;text-align:right;white-space:nowrap}th:first-child,td:first-child,th.left,td.left{text-align:left}th{background:#1a2533;color:#b9c7d8;position:sticky;top:0}tbody tr:hover{background:#1d2a3a}
.tier{display:inline-block;min-width:24px;text-align:center;border-radius:5px;padding:2px 6px;font-weight:800;color:#10161f}.tier.S{background:#f0b429}.tier.A{background:#58a6ff}.tier.B{background:#45c486}.tier.C{background:#9aa7b8}.muted{color:var(--muted)}.pos{color:#58c995}.neg{color:#ff7b86}.warn{color:#f0b429}body.hide-tier .tier-col{display:none}
details summary{cursor:pointer;padding:12px 15px;font-weight:600;background:#182330;border-bottom:1px solid var(--line)}.series-box{padding:0 12px 12px}.series-legs{color:var(--muted);font-size:12px;white-space:normal}.foot{color:var(--muted);font-size:12px;padding:4px 2px}
</style>
</head>
<body>
<header><h1>火力战 · Glicko-2 天梯榜</h1><div class="sub">评分含不确定性 RD 与 95% 置信区间；胜负分（单局/小系列胜负）与 Glicko 天梯分是两套口径。</div><div class="chips" id="chips"></div></header>
<main>
  <div class="cards">
    <div class="card"><b id="c-players">0</b><span>上榜 bot / 提交</span></div>
    <div class="card"><b id="c-legs">0</b><span>原始单局场数</span></div>
    <div class="card"><b id="c-items">0</b><span>计入 Glicko 的条目</span></div>
    <div class="card"><b id="c-top">—</b><span>榜首评分 ± RD</span></div>
  </div>
  <div class="toolbar">
    <input id="search" type="search" placeholder="搜索参赛名称…">
    <select id="tier-filter"><option value="all">全部档位</option><option>S</option><option>A</option><option>B</option><option>C</option></select>
    <label style="display:flex;align-items:center;gap:5px"><input id="show-tier" type="checkbox">显示 S/A/B/C 分档</label>
    <span class="muted" id="row-count"></span>
    <span style="flex:1"></span>
    <button id="dl-json">下载 ladder.json</button>
    <button id="dl-svg">下载 ladder.svg</button>
  </div>
  <div class="panel" id="chart"></div>
  <div class="panel"><table>
    <thead><tr><th>#</th><th class="left tier-col">档</th><th class="left">参赛 ID</th><th>Glicko 分</th><th>Δ分</th><th>RD</th><th>95% 置信区间</th><th class="left">σ</th><th>胜/平/负（条目）</th><th>单局数</th></tr></thead>
    <tbody id="rows"></tbody>
  </table></div>
  <div id="warnings"></div>
  <div class="panel"><details open><summary id="series-title">R-1.5 小系列明细</summary><div class="series-box" id="series-box"></div></details></div>
  <div class="foot">公式：Mark E. Glickman Glicko-2（尺度常数 173.7178）。CI = rating ± 1.96×RD。batch 模式为同一 rating period 统一更新，sequential 模式按顺序只更新当局两方。小系列内部：胜 1 / 平 0.5 / 负 0，平分比累计剩余战力，再平则系列平。分位切档采用累计 ceil(cut×N)。</div>
</main>
<script id="ladder-data" type="application/json">__LADDER_DATA__</script>
<script>
(function(){
'use strict';
var data=JSON.parse(document.getElementById('ladder-data').textContent),r=data.report;
var $=function(id){return document.getElementById(id);};
var esc=function(v){return String(v===undefined||v===null?'':v).replace(/[&<>"']/g,function(c){return {'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c];});};
var f1=function(v){return (Number(v)||0).toFixed(1);};
$('chips').innerHTML='<span class="chip">单位 <b>'+esc(r.unit)+'</b></span><span class="chip">周期 <b>'+esc(r.period)+'</b></span><span class="chip">τ = '+f1(r.config.tau)+' · 初始 RD '+f1(r.config.default_rd)+'</span>';
$('c-players').textContent=r.players.length;$('c-legs').textContent=r.legs;$('c-items').textContent=r.items;
$('c-top').textContent=r.players.length?f1(r.players[0].rating)+' ± '+f1(r.players[0].rd):'—';
$('chart').innerHTML=data.svg;
$('show-tier').checked=!!r.tiers_enabled;document.body.classList.toggle('hide-tier',!r.tiers_enabled);
$('show-tier').onchange=function(){document.body.classList.toggle('hide-tier',!this.checked);};
function renderRows(){
  var q=$('search').value.trim().toLowerCase(),tf=$('tier-filter').value;
  var rows=r.players.filter(function(p){return (tf==='all'||p.tier===tf)&&(!q||p.player.toLowerCase().indexOf(q)>=0);});
  $('row-count').textContent='显示 '+rows.length+' / '+r.players.length+' 行';
  $('rows').innerHTML=rows.map(function(p){
    var d=p.rating_delta,ds=(d>0?'+':'')+f1(d),dc=d>0.05?'pos':d<-0.05?'neg':'muted';
    var badge=p.tier?'<span class="tier '+esc(p.tier)+'">'+esc(p.tier)+'</span>':'—';
    return '<tr><td>'+p.rank+'</td><td class="left tier-col">'+badge+'</td><td class="left"><b>'+esc(p.player)+'</b></td><td><b>'+f1(p.rating)+'</b></td><td class="'+dc+'">'+ds+'</td><td>'+f1(p.rd)+'</td><td class="muted">'+f1(p.ci_low)+' ~ '+f1(p.ci_high)+'</td><td class="left muted">'+Number(p.volatility).toFixed(5)+'</td><td>'+p.wins+' / '+p.draws+' / '+p.losses+'</td><td>'+p.legs+'</td></tr>';
  }).join('')||'<tr><td colspan="10" class="left muted">没有匹配的玩家</td></tr>';
}
$('search').oninput=renderRows;$('tier-filter').onchange=renderRows;renderRows();

$('series-title').textContent='R-1.5 小系列明细（'+r.series.length+' 组）';
$('series-box').innerHTML=r.series.map(function(s){
  var method={points:'胜利分判定',remaining:'总剩余战力破平',draw:'平局'}[s.method]||s.method;
  var detail=s.details.map(function(l,i){return '#'+(i+1)+' 蓝 '+l.blue+' vs 红 '+l.red+' → '+esc(l.winner)+'（A方视角剩余 '+f1(l.remaining_a)+':'+f1(l.remaining_b)+'，seed '+l.seed+'）';}).join('<br>');
  return '<div class="panel" style="margin-top:10px;box-shadow:none"><div style="padding:10px 12px"><b>'+esc(s.map_id)+'</b> · <b>'+esc(s.a)+'</b> vs <b>'+esc(s.b)+'</b> → <span class="'+(s.winner==='draw'?'muted':'warn')+'">'+esc(s.winner==='draw'?'平局':s.winner)+'</span>（Glicko 输入得分 A='+s.score_a+'）<div class="muted" style="font-size:12px">'+s.legs+' 局'+(s.complete?'':' · 非标准两局')+' · 胜利分 '+s.points_a.toFixed(1)+' : '+s.points_b.toFixed(1)+' · 总剩余 '+f1(s.remaining_a)+' : '+f1(s.remaining_b)+' · '+esc(method)+'</div><details><summary style="background:transparent;border:0;padding:5px 0;font-size:12px;font-weight:400">展开各局</summary><div class="series-legs">'+detail+'</div></details></div></div>';
}).join('')||'<div class="muted" style="padding:12px">无小系列记录</div>';

if(r.warnings&&r.warnings.length){$('warnings').innerHTML='<div class="panel warn" style="padding:10px 14px">'+r.warnings.map(function(w){return '⚠ '+esc(w);}).join('<br>')+'</div>';}

function download(name,type,content){var blob=new Blob([content],{type:type}),url=URL.createObjectURL(blob),a=document.createElement('a');a.href=url;a.download=name;document.body.appendChild(a);a.click();a.remove();setTimeout(function(){URL.revokeObjectURL(url);},1000);}
$('dl-json').onclick=function(){download('ladder.json','application/json',JSON.stringify(r,null,2));};
$('dl-svg').onclick=function(){download('ladder.svg','image/svg+xml;charset=utf-8',data.svg);};
})();
</script>
</body>
</html>`
