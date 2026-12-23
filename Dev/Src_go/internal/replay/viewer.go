package replay

import (
	"encoding/json"
	"strings"
)

// RenderHTML 生成可离线双击打开的单文件回放查看器（内嵌数据、CSS、JS，零外部依赖）。
func RenderHTML(f *File) ([]byte, error) {
	if err := f.ValidateBasic(); err != nil {
		return nil, err
	}
	data, err := json.Marshal(f) // 默认转义 < > &，不会闭合 script 标签
	if err != nil {
		return nil, err
	}
	page := strings.Replace(viewerHTML, "__REPLAY_JSON__", string(data), 1)
	return []byte(page), nil
}

// SaveHTML 生成并原子写入单文件 HTML viewer。
func SaveHTML(path string, f *File) error {
	page, err := RenderHTML(f)
	if err != nil {
		return err
	}
	return writeAtomic(path, page, ".viewer-*.tmp")
}

const viewerHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>火力战回放查看器</title>
<style>
:root{color-scheme:dark;--bg:#0d1117;--panel:#151b24;--panel2:#1d2632;--line:#2c3948;--text:#e7edf5;--muted:#96a5b8;--blue:#58a6ff;--blue2:#1f5fa8;--red:#ff6b6b;--red2:#a8323c;--amber:#f0b429;--green:#45c486;--shadow:0 8px 28px rgba(0,0,0,.35)}
*{box-sizing:border-box}html,body{height:100%;margin:0;background:var(--bg);color:var(--text);font:13px/1.45 "Segoe UI","Microsoft YaHei",system-ui,sans-serif;overflow:hidden}
button,input,select{font:inherit}button{cursor:pointer;background:var(--panel2);color:var(--text);border:1px solid var(--line);border-radius:6px;padding:6px 10px;transition:.15s}button:hover{border-color:#5b738e;background:#263344}button.active{background:#214f7c;border-color:var(--blue);color:#fff}button.primary{background:#1e5c43;border-color:#39a578}button:disabled{opacity:.45;cursor:default}
input[type="search"],input[type="number"],select{background:#0f151d;border:1px solid var(--line);color:var(--text);border-radius:6px;padding:5px 8px}input[type="checkbox"]{accent-color:var(--blue)}
.app{height:100vh;display:flex;flex-direction:column}.topbar{display:flex;align-items:center;gap:14px;padding:10px 16px;background:linear-gradient(180deg,#18212d,#121821);border-bottom:1px solid var(--line);flex-wrap:wrap}.brand{display:flex;align-items:center;gap:10px;min-width:240px}.brand-mark{width:30px;height:34px;background:linear-gradient(135deg,#2d78bd,#20486e);clip-path:polygon(25% 0,75% 0,100% 50%,75% 100%,25% 100%,0 50%);display:grid;place-items:center;font-weight:800;color:#fff}.brand h1{font-size:16px;margin:0;letter-spacing:.3px}.brand small{color:var(--muted);font-size:11px}.meta-chips{display:flex;gap:6px;flex-wrap:wrap;flex:1}.chip{background:#202b38;border:1px solid #2e3c4e;border-radius:999px;padding:3px 10px;color:#c9d5e3;font-size:12px}.chip b{color:#fff}.top-actions{display:flex;gap:7px;align-items:center}
.workspace{flex:1;min-height:0;display:grid;grid-template-columns:minmax(0,1fr) 410px}.stage{display:flex;flex-direction:column;min-width:0;min-height:0;background:#0b1016}.toolbar{padding:8px 12px;background:#151c26;border-bottom:1px solid var(--line);display:flex;gap:8px;align-items:center;flex-wrap:wrap}.toolbar .sep{width:1px;height:24px;background:var(--line);margin:0 2px}.seg{display:inline-flex}.seg button{border-radius:0;margin-left:-1px;padding:5px 9px}.seg button:first-child{border-radius:6px 0 0 6px;margin-left:0}.seg button:last-child{border-radius:0 6px 6px 0}.toolbar label.toggle{display:inline-flex;align-items:center;gap:4px;color:#cbd5e1;font-size:12px;white-space:nowrap}.scrubber{display:grid;grid-template-columns:auto auto 1fr auto;align-items:center;gap:10px;padding:7px 12px;background:#111823;border-bottom:1px solid var(--line)}#frame-slider{width:100%;accent-color:var(--blue)}#frame-label{font-weight:600;min-width:130px}.frame-num-wrap{display:flex;align-items:center;gap:5px;color:var(--muted);font-size:12px}#frame-num{width:64px}
.map-wrap{position:relative;flex:1;min-height:0;overflow:hidden;background:radial-gradient(circle at 50% 45%,#17212c,#0a0f15)}#map-svg{width:100%;height:100%;display:block;touch-action:none;cursor:grab}#map-svg.dragging{cursor:grabbing}.map-hud{position:absolute;left:12px;top:10px;display:flex;gap:6px;flex-wrap:wrap;pointer-events:none}.map-hud span{background:rgba(12,18,25,.82);border:1px solid #2b3948;border-radius:5px;padding:3px 8px;font-size:11px;color:#c5d1df}.map-legend{position:absolute;left:12px;bottom:10px;background:rgba(12,18,25,.86);border:1px solid #2b3948;border-radius:7px;padding:7px 10px;display:flex;gap:11px;font-size:11px;color:#cbd5e1;flex-wrap:wrap;max-width:calc(100% - 210px)}.legend-item{display:inline-flex;align-items:center;gap:4px}.sw{width:10px;height:10px;border-radius:3px;display:inline-block}.map-tools{position:absolute;right:12px;top:10px;display:flex;flex-direction:column;gap:5px;background:rgba(17,24,34,.9);border:1px solid #2c3948;border-radius:8px;padding:6px;box-shadow:var(--shadow)}.map-tools button{padding:4px 9px;font-size:12px}.minimap{position:absolute;right:12px;bottom:10px;background:rgba(10,15,22,.9);border:1px solid #344454;border-radius:8px;padding:5px;box-shadow:var(--shadow);cursor:crosshair}.minimap canvas{display:block;width:156px;height:156px;image-rendering:pixelated}.minimap small{display:block;text-align:center;color:var(--muted);font-size:10px;margin-top:3px}.notice{position:absolute;left:50%;top:52px;transform:translateX(-50%);background:#1d3b52;border:1px solid var(--blue);color:#fff;padding:7px 14px;border-radius:7px;box-shadow:var(--shadow);z-index:20;display:none;max-width:70%}.notice.show{display:block}.notice.err{background:#4c2028;border-color:var(--red)}
.side{background:var(--panel);border-left:1px solid var(--line);min-height:0;display:flex;flex-direction:column}.scorebox{padding:10px 12px;border-bottom:1px solid var(--line);background:#171f2a}.score-main{display:grid;grid-template-columns:1fr auto 1fr;align-items:center;gap:10px}.score-side{padding:7px 10px;border-radius:7px;background:#1c2d44;border:1px solid #2c5684}.score-side.red{text-align:right;background:#352229;border-color:#6b3642}.score-side small{display:block;color:#c4d5ea;font-size:11px}.score-num{font-size:23px;font-weight:700;color:#fff;font-variant-numeric:tabular-nums}.score-mid{text-align:center;color:var(--muted);font-size:11px}.mini-stats{display:grid;grid-template-columns:repeat(4,1fr);gap:6px;margin-top:8px}.mini-stat{background:#111822;border:1px solid #26313f;border-radius:5px;padding:4px 6px;text-align:center}.mini-stat b{display:block;font-size:13px}.mini-stat span{font-size:10px;color:var(--muted)}#score-chart{width:100%;height:58px;display:block;margin-top:7px;background:#111822;border-radius:5px;cursor:pointer}
.tabs{display:flex;border-bottom:1px solid var(--line);background:#121923}.tab{flex:1;border:0;border-radius:0;background:transparent;color:var(--muted);padding:9px 4px;border-bottom:2px solid transparent}.tab.active{color:#fff;border-bottom-color:var(--blue);background:#182230}.tab-body{flex:1;min-height:0;overflow:auto}.tab-panel{display:none;height:100%;overflow:auto}.tab-panel.active{display:block}.panel-bar{position:sticky;top:0;z-index:2;background:rgba(21,27,36,.97);padding:8px;border-bottom:1px solid var(--line);display:flex;gap:6px;flex-wrap:wrap}.panel-bar select,.panel-bar input{width:100%}.panel-bar .row{display:flex;gap:6px;width:100%}.panel-bar .row>*{flex:1}
.event{padding:7px 10px;border-bottom:1px solid #222d39;cursor:pointer}.event:hover{background:#1d2835}.event-top{display:flex;justify-content:space-between;gap:8px;font-size:11px;color:var(--muted)}.ev-type{font-weight:600;color:#d5e4f5}.ev-type.hit{color:#ff8585}.ev-type.good{color:#67d6a3}.event-desc{margin-top:2px;color:#dbe5f0;font-size:12px}.unit-row{padding:7px 10px;border-bottom:1px solid #222d39;display:flex;align-items:center;justify-content:space-between;gap:8px;cursor:pointer}.unit-row:hover{background:#1d2835}.unit-row.sel{background:#20384f}.unit-main b{display:block;color:#eef5ff}.unit-main small{color:var(--muted)}.badge{font-size:10px;padding:2px 6px;border-radius:4px;background:#293545;color:#d7e2ee}.badge.blue{background:#1b456e;color:#a9d6ff}.badge.red{background:#612b35;color:#ffc2c2}.badge.warn{background:#59451d;color:#ffd98a}.empty{padding:24px 14px;text-align:center;color:var(--muted)}
.kv{padding:10px 12px}.kv h3{margin:0 0 4px;font-size:16px}.kv .sub{color:var(--muted);margin-bottom:10px}.kv-table{width:100%;border-collapse:collapse}.kv-table td{padding:5px 6px;border-bottom:1px solid #242f3b;vertical-align:top}.kv-table td:first-child{width:36%;color:var(--muted)}.kv-actions{display:flex;gap:6px;padding:0 12px 10px}.outcome-card{margin:10px;padding:12px;background:#1a2430;border:1px solid var(--line);border-radius:8px}.outcome-card h3{margin:0 0 6px;font-size:17px}.bar-table{width:100%;border-collapse:collapse;font-size:12px}.bar-table th,.bar-table td{padding:6px;border-bottom:1px solid #2a3644;text-align:right}.bar-table th:first-child,.bar-table td:first-child{text-align:left;color:var(--muted)}
.statusbar{padding:5px 12px;background:#10161f;border-top:1px solid var(--line);color:var(--muted);font-size:11px;display:flex;justify-content:space-between;gap:10px}.fatal{position:fixed;inset:0;background:rgba(8,12,18,.95);z-index:99;display:none;place-items:center;padding:30px}.fatal.show{display:grid}.fatal-box{max-width:700px;background:#25181d;border:1px solid var(--red);border-radius:10px;padding:22px}.mono{font-family:Consolas,monospace}
@media(max-width:1100px){.workspace{grid-template-columns:minmax(0,1fr) 350px}.topbar{gap:8px}.meta-chips{display:none}}@media(max-width:820px){html,body{overflow:auto}.app{height:auto;min-height:100vh}.workspace{display:flex;flex-direction:column}.stage{height:72vh;min-height:500px}.side{height:560px;border-left:0;border-top:1px solid var(--line)}}
</style>
</head>
<body>
<div class="app">
  <header class="topbar">
    <div class="brand"><div class="brand-mark">火</div><div><h1>火力战 · 回放指挥舱</h1><small id="subtitle">离线单文件查看器</small></div></div>
    <div class="meta-chips" id="meta-chips"></div>
    <div class="top-actions">
      <button id="load-btn" title="打开本地回放 JSON">打开 JSON</button>
      <input id="file-input" type="file" accept=".json,application/json" style="display:none">
    </div>
  </header>
  <div class="workspace">
    <main class="stage">
      <div class="toolbar">
        <button id="start-btn" title="回到开局 (Home)">|◀</button>
        <button id="prev-btn" title="上一回合 (←)">◀</button>
        <button id="play-btn" class="primary" title="播放 / 暂停 (Space)">▶ 播放</button>
        <button id="next-btn" title="下一回合 (→)">▶|</button>
        <button id="end-btn" title="跳到终局 (End)">▶|</button>
        <select id="speed-select" title="播放倍速"><option value="0.5">0.5×</option><option value="1" selected>1×</option><option value="2">2×</option><option value="4">4×</option><option value="8">8×</option></select>
        <div class="sep"></div>
        <div class="seg" id="perspective-seg">
          <button data-persp="omniscient" class="active">全知导演</button><button data-persp="blue">蓝方迷雾</button><button data-persp="red">红方迷雾</button>
        </div>
        <div class="sep"></div>
        <label class="toggle"><input type="checkbox" id="layer-fx" checked>战斗图层</label>
        <label class="toggle"><input type="checkbox" id="layer-orders">命令路径</label>
        <label class="toggle"><input type="checkbox" id="layer-intel" checked>情报指示</label>
        <label class="toggle"><input type="checkbox" id="layer-wrecks">残骸</label>
      </div>
      <div class="scrubber">
        <div class="frame-num-wrap"><span>帧</span><input id="frame-num" type="number" min="0" value="0"></div>
        <span id="frame-label">开局</span>
        <input id="frame-slider" type="range" min="0" max="0" value="0">
        <span id="frame-total" style="color:var(--muted);font-size:12px">共 1 帧</span>
      </div>
      <div class="map-wrap" id="map-wrap">
        <svg id="map-svg" xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1000 1000" preserveAspectRatio="xMidYMid meet">
          <rect x="-100000" y="-100000" width="220000" height="220000" fill="#0c131b"></rect>
          <g id="terrain-layer"></g>
          <g id="smoke-layer"></g>
          <g id="order-layer"></g>
          <g id="intel-layer"></g>
          <g id="obj-layer"></g>
          <g id="fx-layer"></g>
          <g id="unit-layer"></g>
          <g id="sel-layer"></g>
        </svg>
        <div class="map-hud" id="map-hud"></div>
        <div id="objective-jumps" style="position:absolute;left:12px;top:42px;display:flex;gap:4px;flex-wrap:wrap;max-width:65%"></div>
        <div class="notice" id="notice"></div>
        <div class="map-tools">
          <button id="zoom-in" title="放大">＋</button><button id="zoom-out" title="缩小">－</button>
          <button id="fit-action" title="聚焦当前可见算子与核心区 (F)">聚焦战区</button>
          <button id="fit-map" title="显示整张 15km 地图">全图</button>
          <button id="center-sel" title="定位当前选中单位/接触">定位选中</button>
        </div>
        <div class="map-legend">
          <span class="legend-item"><i class="sw" style="background:#2d73b9"></i>蓝方</span>
          <span class="legend-item"><i class="sw" style="background:#b13e4a"></i>红方</span>
          <span class="legend-item">虚线外框=last_known</span>
          <span class="legend-item"><i class="sw" style="background:#f0b429"></i>情报/待生效</span>
          <span class="legend-item">点击算子查看详情</span>
        </div>
        <div class="minimap" title="点击小地图跳转中心"><canvas id="minimap" width="150" height="150"></canvas><small>小地图 · 点击跳转</small></div>
      </div>
      <div class="statusbar"><span id="status-left">滚轮缩放 · 拖拽平移 · 空格播放 · 左右键逐回合 · 1/2/3 切视角</span><span id="status-right"></span></div>
    </main>
    <aside class="side">
      <div class="scorebox">
        <div class="score-main">
          <div class="score-side"><small>蓝方 BLUE</small><div class="score-num" id="score-blue">0</div></div>
          <div class="score-mid" id="score-mid">当前比分</div>
          <div class="score-side red"><small>红方 RED</small><div class="score-num" id="score-red">0</div></div>
        </div>
        <div class="mini-stats">
          <div class="mini-stat"><b id="stat-units">0:0</b><span>存活单位</span></div>
          <div class="mini-stat"><b id="stat-obj">0:0</b><span>控制目标</span></div>
          <div class="mini-stat"><b id="stat-fire">0/0</b><span>命中/射击</span></div>
          <div class="mini-stat"><b id="stat-kills">0</b><span>本回合击毁</span></div>
        </div>
        <svg id="score-chart" viewBox="0 0 360 58" preserveAspectRatio="none" title="点击曲线跳到对应回合"></svg>
      </div>
      <nav class="tabs">
        <button class="tab active" data-tab="events" id="tab-btn-events">事件流</button>
        <button class="tab" data-tab="units" id="tab-btn-units">算子</button>
        <button class="tab" data-tab="detail" id="tab-btn-detail">详情</button>
        <button class="tab" data-tab="outcome" id="tab-btn-outcome">终局对账</button>
      </nav>
      <div class="tab-body">
        <section class="tab-panel active" id="panel-events">
          <div class="panel-bar"><div class="row">
            <select id="event-filter"><option value="all">全部事件类型</option><option value="shot">直射交火</option><option value="kill">击毁 / 减员</option><option value="impact">间瞄 / 空袭 / 烟幕</option><option value="objective">目标点控制</option><option value="m3">电战 / 无人机 / 制空</option><option value="reject">拒单与回执</option></select>
            <input id="event-search" type="search" placeholder="搜索单位、ID、原因…">
          </div></div>
          <div id="events-list"></div>
        </section>
        <section class="tab-panel" id="panel-units">
          <div class="panel-bar"><input id="unit-search" type="search" placeholder="搜索 ID / 型号 / 连…"></div>
          <div id="units-list"></div>
        </section>
        <section class="tab-panel" id="panel-detail"><div id="detail-box" class="empty">点击地图上的算子或算子列表中的条目查看详情。</div></section>
        <section class="tab-panel" id="panel-outcome"><div id="outcome-box"></div></section>
      </div>
    </aside>
  </div>
</div>
<div class="fatal" id="fatal"><div class="fatal-box"><h2>回放加载失败</h2><p id="fatal-msg"></p><button onclick="location.reload()">重新载入</button></div></div>
<script id="replay-data" type="application/json">__REPLAY_JSON__</script>
<script>
(function(){
'use strict';
var replay=null, frames=[], frameIndex=0, playing=false, speed=1, perspective='omniscient', selectedId=null;
var activeTab='events', view={x:0,y:0,w:1000,h:1000}, worldW=15000, worldH=15100, cols=150, rows=150;
var HEX_DY=100, HEX_R=100/Math.sqrt(3), HEX_DX=1.5*(100/Math.sqrt(3));
var terrainCanvas=null, rafLast=0, acc=0, noticeTimer=null, drag=null;
var $=function(id){return document.getElementById(id);};
var esc=function(v){return String(v===undefined||v===null?'':v).replace(/[&<>"']/g,function(ch){return {'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[ch];});};
var fmtPos=function(p){return p&&p.length===2?'['+p[0]+','+p[1]+']':'—';};
var fmtNum=function(n){return (Math.round((Number(n)||0)*100)/100).toString();};
var sideName=function(s){return s==='blue'?'蓝方':s==='red'?'红方':s==='draw'?'平局':(s||'—');};
var VERDICT_NAMES={V1:'体系瘫痪',V2:'斩首',V3:'制空碾压',V4:'城镇夺控',V5:'全歼',C1:'战术威慑胜利',C2:'消耗胜利',C3:'僵持平局',score:'计分判定',draw:'平局'};
var TERRAIN_COLORS={O:'#26362f',h:'#373f31',H:'#524b36',F:'#1d422f',U:'#4a4745',u:'#3b3d39',W:'#1b3e55'};
var MINI_COLORS={O:[53,69,61],h:[77,86,65],H:[105,95,66],F:[36,79,56],U:[102,97,92],u:[73,75,69],W:[31,75,102]};

function worldPos(p){
  var c=Number(p[0]),r=Number(p[1]);
  return {x:(c+0.5)*HEX_DX,y:worldH-(r+0.5)*HEX_DY-(c%2)*(HEX_DY/2)};
}
function hexSubpath(cx,cy,rx,ry){
  return 'M'+(cx-rx).toFixed(1)+' '+cy.toFixed(1)+'L'+(cx-rx/2).toFixed(1)+' '+(cy-ry).toFixed(1)+'L'+(cx+rx/2).toFixed(1)+' '+(cy-ry).toFixed(1)+'L'+(cx+rx).toFixed(1)+' '+cy.toFixed(1)+'L'+(cx+rx/2).toFixed(1)+' '+(cy+ry).toFixed(1)+'L'+(cx-rx/2).toFixed(1)+' '+(cy+ry).toFixed(1)+'Z';
}
function polyPoints(cx,cy,rx,ry){
  return (cx-rx)+','+cy+' '+(cx-rx/2)+','+(cy-ry)+' '+(cx+rx/2)+','+(cy-ry)+' '+(cx+rx)+','+cy+' '+(cx+rx/2)+','+(cy+ry)+' '+(cx-rx/2)+','+(cy+ry);
}
function notify(msg,isErr){
  var el=$('notice');el.textContent=msg;el.className='notice show'+(isErr?' err':'');
  clearTimeout(noticeTimer);noticeTimer=setTimeout(function(){el.className='notice';},4800);
}
function fatal(msg){$('fatal-msg').textContent=String(msg);$('fatal').className='fatal show';}

function loadData(data){
  if(!data||typeof data!=='object')throw new Error('JSON 不是回放对象');
  if(data.format_version!==1)throw new Error('不支持的回放 format_version='+data.format_version);
  if(!data.map||!Array.isArray(data.map.terrain)||!data.initial||!Array.isArray(data.turns))throw new Error('回放缺少地图或快照帧');
  replay=data;frames=[replay.initial].concat(replay.turns);frameIndex=0;selectedId=null;playing=false;
  cols=replay.map.cols||150;rows=replay.map.rows||150;worldW=cols*HEX_DX;worldH=(rows+1)*HEX_DY;
  $('frame-slider').max=String(frames.length-1);$('frame-num').max=String(frames.length-1);
  $('frame-total').textContent='共 '+frames.length+' 帧（含开局）';
  buildTerrain();buildMinimapTerrain();fitMap(false);renderHeader();renderOutcome();renderAll();
  document.title='火力战回放 · '+replay.map.name+' · '+sideName(replay.outcome.winner)+'胜';
}

function buildTerrain(){
  var groups={O:[],h:[],H:[],F:[],U:[],u:[],W:[]};
  for(var r=0;r<rows;r++){
    var line=replay.map.terrain[r]||'';
    for(var c=0;c<cols;c++){
      var code=line.charAt(c)||'O';if(!groups[code])code='O';
      var p=worldPos([c,r]);groups[code].push(hexSubpath(p.x,p.y,HEX_R*0.985,HEX_DY*0.492));
    }
  }
  var out='';
  Object.keys(groups).forEach(function(k){
    if(groups[k].length)out+='<path d="'+groups[k].join('')+'" fill="'+TERRAIN_COLORS[k]+'" stroke="#16221f" stroke-width="1.2"/>';
  });
  out+='<rect x="0" y="'+(worldH-rows*HEX_DY)+'" width="'+worldW+'" height="'+(rows*HEX_DY)+'" fill="none" stroke="#586a7c" stroke-width="4" vector-effect="non-scaling-stroke"/>';
  // 进场区提示线（南/北 6 行）
  var southY=worldH-6*HEX_DY, northY=worldH-(rows-6)*HEX_DY;
  out+='<line x1="0" x2="'+worldW+'" y1="'+southY+'" y2="'+southY+'" stroke="#4c8dd1" stroke-opacity=".45" stroke-width="3" stroke-dasharray="18 12" vector-effect="non-scaling-stroke"/><line x1="0" x2="'+worldW+'" y1="'+northY+'" y2="'+northY+'" stroke="#d95d68" stroke-opacity=".45" stroke-width="3" stroke-dasharray="18 12" vector-effect="non-scaling-stroke"/>';
  $('terrain-layer').innerHTML=out;
}

function buildMinimapTerrain(){
  terrainCanvas=document.createElement('canvas');terrainCanvas.width=cols;terrainCanvas.height=rows;
  var ctx=terrainCanvas.getContext('2d'),img=ctx.createImageData(cols,rows);
  for(var r=0;r<rows;r++){
    var line=replay.map.terrain[r]||'';
    for(var c=0;c<cols;c++){
      var col=MINI_COLORS[line.charAt(c)]||MINI_COLORS.O,idx=((rows-1-r)*cols+c)*4;
      img.data[idx]=col[0];img.data[idx+1]=col[1];img.data[idx+2]=col[2];img.data[idx+3]=255;
    }
  }
  ctx.putImageData(img,0,0);
}

function renderMinimap(){
  if(!terrainCanvas)return;
  var cv=$('minimap'),ctx=cv.getContext('2d');cv.width=cols;cv.height=rows;
  ctx.drawImage(terrainCanvas,0,0);
  var ents=visibleEntities(frames[frameIndex]);
  ents.forEach(function(it){
    var c=it.pos[0],r=it.pos[1];if(c<0||c>=cols||r<0||r>=rows)return;
    ctx.fillStyle=it.side==='blue'?'#6ec1ff':'#ff6973';ctx.fillRect(c,rows-1-r,2,2);
  });
  ctx.strokeStyle='#ffffff';ctx.lineWidth=Math.max(1,cols/120);
  ctx.strokeRect(view.x/worldW*cols,view.y/worldH*rows,view.w/worldW*cols,view.h/worldH*rows);
}

function setView(v){
  view=v;$('map-svg').setAttribute('viewBox',v.x.toFixed(1)+' '+v.y.toFixed(1)+' '+v.w.toFixed(1)+' '+v.h.toFixed(1));renderMinimap();
}
function setViewCenter(cx,cy,w){
  var rect=$('map-svg').getBoundingClientRect(),aspect=rect.height>0?rect.width/rect.height:1.3;
  w=Math.max(260,Math.min(worldW*2,w));var h=w/aspect;setView({x:cx-w/2,y:cy-h/2,w:w,h:h});
}
function fitMap(showMsg){var rect=$('map-svg').getBoundingClientRect(),aspect=rect.height>0?rect.width/rect.height:1.3,w=worldW,h=worldH;if(w/h<aspect)w=h*aspect;else h=w/aspect;setView({x:worldW/2-w/2,y:worldH/2-h/2,w:w,h:h});if(showMsg)notify('已显示全图');}
function fitAction(){
  var fr=frames[frameIndex],ents=visibleEntities(fr).filter(function(e){return !e.destroyed;});
  var minX=worldW,maxX=0,minY=worldH,maxY=0;
  ents.forEach(function(it){var p=worldPos(it.pos);if(p.x<minX)minX=p.x;if(p.x>maxX)maxX=p.x;if(p.y<minY)minY=p.y;if(p.y>maxY)maxY=p.y;});
  (fr.objectives||[]).forEach(function(o){if(o.kind==='core'){var p=worldPos(o.pos);minX=Math.min(minX,p.x);maxX=Math.max(maxX,p.x);minY=Math.min(minY,p.y);maxY=Math.max(maxY,p.y);}});
  if(!ents.length){fitMap(false);return;}
  var pad=1100;setViewCenter((minX+maxX)/2,(minY+maxY)/2,Math.max(2400,maxX-minX+pad*2));
}
function centerOnPos(pos,span){var p=worldPos(pos);setViewCenter(p.x,p.y,span||Math.min(view.w,3200));}
function zoomBy(f){var cx=view.x+view.w/2,cy=view.y+view.h/2;setViewCenter(cx,cy,view.w*f);}

function visibleEntities(fr){
  var out=[],showWrecks=$('layer-wrecks').checked;
  if(perspective==='omniscient'){
    (fr.units||[]).forEach(function(u){if(!u.destroyed||showWrecks)out.push({kind:'unit',id:u.id,side:u.side,pos:u.pos,destroyed:u.destroyed,data:u});});
  }else{
    (fr.units||[]).forEach(function(u){if(u.side===perspective&&(!u.destroyed||showWrecks))out.push({kind:'unit',id:u.id,side:u.side,pos:u.pos,destroyed:u.destroyed,data:u});});
    (fr.sight&&fr.sight[perspective]||[]).forEach(function(c){
      out.push({kind:'contact',id:c.id,side:perspective==='blue'?'red':'blue',pos:c.pos,destroyed:false,data:c});
    });
  }
  return out;
}
function findEntity(id){var list=visibleEntities(frames[frameIndex]);for(var i=0;i<list.length;i++)if(list[i].id===id)return list[i];return null;}

function shortLabel(it){
  if(it.kind==='contact'){var c=it.data;return c.kind?String(c.kind).replace(/^(cn|us|ru)_/,'').slice(0,12):(c.cls==='air'?'空':c.cls==='vehicle'?'车':'步')+(c.stale?'?':'');}
  var parts=it.id.split('-');return parts.length>2?parts.slice(-2).join('-'):it.id;
}
function unitGlyph(it){
  if(it.destroyed)return '<text x="0" y="8" text-anchor="middle" font-size="30" fill="#9aa5b1">✕</text>';
  if(it.kind==='contact'){
    if(it.data.stale)return '<circle cx="0" cy="0" r="20" fill="none" stroke="#e6edf3" stroke-width="2" stroke-dasharray="5 4"/><text x="0" y="6" text-anchor="middle" font-size="20" fill="#e6edf3">?</text>';
    if(it.data.cls==='air')return '<path d="M-22,8 L0,-18 L22,8 L0,2 Z" fill="none" stroke="#fff" stroke-width="2.5"/>';
    return '<rect x="-22" y="-15" width="44" height="30" rx="5" fill="none" stroke="#fff" stroke-width="2"/><text x="0" y="6" text-anchor="middle" font-size="16" fill="#fff">'+(it.data.cls==='vehicle'?'V':'I')+'</text>';
  }
  var u=it.data,cls=u.class||'';
  if(u.is_uav||cls==='air')return '<path d="M-25,7 L0,-14 L25,7 L10,4 L0,13 L-10,4 Z" fill="none" stroke="#eef6ff" stroke-width="2.3"/>';
  if(u.role==='battalion_hq'||u.role==='company_hq')return '<path d="M-18,-15 L16,-15 L16,6 L-18,6 Z M-18,-15 L-18,17" fill="none" stroke="#fff" stroke-width="2.5"/><text x="1" y="3" text-anchor="middle" font-size="12" fill="#fff">'+(u.role==='battalion_hq'?'B':'C')+'</text>';
  if(u.role==='ew_jammer'||u.role==='ew_detector'||u.ew_role)return '<path d="M-7,-17 L8,-17 L0,-2 L11,-2 L-8,17 L-3,3 L-13,3 Z" fill="none" stroke="#ffd86b" stroke-width="2"/>';
  if(u.supply)return '<path d="M-20,-10 L12,-10 L20,0 L20,10 L-20,10 Z M-12,12 m-5,0 a5,5 0 1,0 10,0 a5,5 0 1,0 -10,0 M13,12 m-5,0 a5,5 0 1,0 10,0 a5,5 0 1,0 -10,0" fill="none" stroke="#e5f6ec" stroke-width="2"/>';
  if(u.form)return '<path d="M-23,-15 L23,15 M23,-15 L-23,15" stroke="#eef6ff" stroke-width="2"/><rect x="-23" y="-15" width="46" height="30" fill="none" stroke="#eef6ff" stroke-width="1.6"/>';
  return '<ellipse cx="0" cy="0" rx="20" ry="11" fill="none" stroke="#eef6ff" stroke-width="2.4"/>';
}
function unitMarkup(it){
  var u=it.data,cx=worldPos(it.pos),fill=it.side==='blue'?'#1d568e':'#8b2d3b',stroke=it.side==='blue'?'#7cc2ff':'#ff8c96';
  if(it.destroyed){fill='#2b3036';stroke='#65707c';}
  if(it.kind==='contact'&&it.data.stale)fill='rgba(90,35,45,.48)';
  var f=u.facing!==undefined?Number(u.facing):0,rad=f*Math.PI/180,dx=Math.sin(rad)*48,dy=-Math.cos(rad)*48;
  var body='<rect x="-33" y="-24" width="66" height="48" rx="7" fill="'+fill+'" fill-opacity=".92" stroke="'+stroke+'" stroke-width="2.2"';
  if(it.kind==='contact'&&it.data.stale)body+=' stroke-dasharray="7 5"';
  body+='/>';
  var extra='';
  if(u.pending)extra+='<circle cx="29" cy="-24" r="8" fill="#f0b429" stroke="#10161d" stroke-width="2"/>';
  if(u.suppression>=0.45)extra+='<circle cx="-29" cy="-24" r="7" fill="#ef6c38" stroke="#10161d" stroke-width="2"/>';
  if(u.concealed)extra+='<circle cx="29" cy="24" r="6" fill="#5cc896" stroke="#10161d" stroke-width="2"/>';
  var op=it.kind==='contact'&&!it.data.stale?'.86':'1';
  return '<g class="unit-marker" data-entity="'+esc(it.id)+'" transform="translate('+cx.x.toFixed(1)+','+cx.y.toFixed(1)+')" style="cursor:pointer" opacity="'+op+'">'
    +'<circle r="52" fill="transparent"/>'+body+unitGlyph(it)
    +(f||u.facing!==undefined?'<line x1="0" y1="0" x2="'+dx.toFixed(1)+'" y2="'+dy.toFixed(1)+'" stroke="'+stroke+'" stroke-width="2" vector-effect="non-scaling-stroke" opacity=".7"/>':'')
    +extra+'<text x="0" y="43" text-anchor="middle" font-size="20" font-weight="600" fill="#f2f7fc" stroke="#0b1118" stroke-width="4" paint-order="stroke">'+esc(shortLabel(it))+'</text></g>';
}

function renderMap(){
  var fr=frames[frameIndex],prev=frames[Math.max(0,frameIndex-1)];
  var curById={},prevById={};
  (fr.units||[]).forEach(function(u){curById[u.id]=u;});(prev.units||[]).forEach(function(u){prevById[u.id]=u;});
  var vis=visibleEntities(fr),visIds={};vis.forEach(function(e){visIds[e.id]=true;});

  var smoke='';(fr.smoke||[]).forEach(function(p){var q=worldPos(p);smoke+='<circle cx="'+q.x+'" cy="'+q.y+'" r="92" fill="#dce8f2" fill-opacity=".2" stroke="#dce8f2" stroke-opacity=".35" stroke-width="2" vector-effect="non-scaling-stroke"/>';});
  $('smoke-layer').innerHTML=smoke;

  var objHtml='',jumps='';(fr.objectives||[]).forEach(function(o){
    var q=worldPos(o.pos),col=o.owner==='blue'?'#58a6ff':o.owner==='red'?'#ff6b6b':'#b5c0cc',fill=o.owner==='blue'?'#1f5f9e':o.owner==='red'?'#a32f3c':'#36414d';
    objHtml+='<polygon points="'+polyPoints(q.x,q.y,66,59)+'" fill="'+fill+'" fill-opacity=".32" stroke="'+col+'" stroke-width="4" vector-effect="non-scaling-stroke"/>'
      +'<circle cx="'+q.x+'" cy="'+q.y+'" r="10" fill="'+col+'"/><text x="'+q.x+'" y="'+(q.y+76)+'" text-anchor="middle" font-size="28" font-weight="700" fill="'+col+'" stroke="#0b1118" stroke-width="5" paint-order="stroke">'+esc(o.id)+' '+esc(o.kind)+'</text>';
    jumps+='<button data-obj="'+esc(o.id)+'" style="padding:2px 6px;font-size:11px;background:rgba(15,23,33,.85)" title="跳转到 '+esc(o.id)+' '+esc(o.kind)+'">'+esc(o.id)+' '+esc(o.kind)+'</button>';
  });
  $('obj-layer').innerHTML=objHtml;
  $('objective-jumps').innerHTML=jumps;

  var orderHtml='';
  if($('layer-orders').checked){
    var sets=perspective==='omniscient'?[['blue',fr.blue_orders],['red',fr.red_orders]]:[[perspective,perspective==='blue'?fr.blue_orders:fr.red_orders]];
    sets.forEach(function(pair){var side=pair[0],ord=pair[1],col=side==='blue'?'#68b8ff':'#ff858c';(ord&&ord.orders||[]).forEach(function(o){
      if(o.type!=='move'||!o.path||o.path.length<2)return;
      if(perspective!=='omniscient'&&!visIds[o.unit])return;
      var pts=o.path.map(function(p){var q=worldPos(p);return q.x.toFixed(1)+','+q.y.toFixed(1);}).join(' ');
      orderHtml+='<polyline points="'+pts+'" fill="none" stroke="'+col+'" stroke-opacity=".5" stroke-width="3" stroke-dasharray="12 10" vector-effect="non-scaling-stroke"/>';
    });});
  }
  $('order-layer').innerHTML=orderHtml;

  var intelHtml='';
  if($('layer-intel').checked){
    var list=perspective==='omniscient'?[].concat(fr.intel&&fr.intel.blue||[],fr.intel&&fr.intel.red||[]):(fr.intel&&fr.intel[perspective]||[]);
    list.forEach(function(it){var q=worldPos(it.approx_pos),col=it.level==='L2'?'#5ee2b3':'#f0b429';intelHtml+='<circle cx="'+q.x+'" cy="'+q.y+'" r="'+(it.level==='L2'?44:70)+'" fill="'+col+'" fill-opacity=".09" stroke="'+col+'" stroke-width="3" stroke-dasharray="10 7" vector-effect="non-scaling-stroke"/>';});
  }
  $('intel-layer').innerHTML=intelHtml;

  var fx='';
  if($('layer-fx').checked){
    var evs=fr.events||[];
    evs.slice(0,600).forEach(function(ev){
      if(ev.type==='shot'){
        var s=prevById[ev.shooter]||curById[ev.shooter],t=prevById[ev.target]||curById[ev.target];
        if(!s||!t)return;
        if(perspective!=='omniscient'&&(!visIds[ev.shooter]||!visIds[ev.target]))return;
        var a=worldPos(s.pos),b=worldPos(t.pos),hit=!!ev.hit;
        fx+='<line x1="'+a.x+'" y1="'+a.y+'" x2="'+b.x+'" y2="'+b.y+'" stroke="'+(hit?'#ffcf5a':'#a9c7e8')+'" stroke-width="'+(hit?4:2)+'" stroke-opacity=".85" vector-effect="non-scaling-stroke" '+(hit?'':'stroke-dasharray="7 6"')+'/>';
      }else if(ev.type==='impact'&&ev.impact){var q=worldPos(ev.impact);fx+='<circle cx="'+q.x+'" cy="'+q.y+'" r="135" fill="#ff8c42" fill-opacity=".13" stroke="#ff9f43" stroke-width="4" vector-effect="non-scaling-stroke"/><circle cx="'+q.x+'" cy="'+q.y+'" r="34" fill="#ffd166" fill-opacity=".45"/>';}
      else if(ev.type==='cqb'&&ev.pos){var q2=worldPos(ev.pos);fx+='<circle cx="'+q2.x+'" cy="'+q2.y+'" r="115" fill="none" stroke="#ff4d6d" stroke-width="5" vector-effect="non-scaling-stroke"/>';}
    });
  }
  $('fx-layer').innerHTML=fx;
  $('unit-layer').innerHTML=vis.map(unitMarkup).join('');

  var selHtml='';
  if(selectedId){var se=findEntity(selectedId);if(se){var p=worldPos(se.pos);selHtml='<circle cx="'+p.x+'" cy="'+p.y+'" r="62" fill="none" stroke="#ffffff" stroke-width="4" stroke-dasharray="12 8" vector-effect="non-scaling-stroke"/>';}}
  $('sel-layer').innerHTML=selHtml;
  $('map-hud').innerHTML='<span>'+(perspective==='omniscient'?'全知视角：双方真实位置':sideName(perspective)+'视角：只显示本方、可见接触与 last_known')+'</span><span>当前帧单位标记 '+vis.length+'</span>';
}

function renderHUD(){
  var fr=frames[frameIndex],s=fr.summary||{},u=s.units||{},ob=s.objectives||{};
  $('score-blue').textContent=fmtNum(fr.totals&&fr.totals.blue);$('score-red').textContent=fmtNum(fr.totals&&fr.totals.red);
  $('score-mid').textContent=frameIndex===0?'开局态势':'T'+fr.turn+' 回合末';
  $('stat-units').textContent=(u.blue||0)+':'+(u.red||0);$('stat-obj').textContent=(ob.blue||0)+':'+(ob.red||0);
  $('stat-fire').textContent=(s.hits||0)+'/'+(s.shots||0);$('stat-kills').textContent=String(s.kills||0);
  $('frame-slider').value=String(frameIndex);$('frame-num').value=String(frameIndex);
  $('frame-label').textContent=frameIndex===0?'开局（第 1 回合前）':'第 '+fr.turn+' 回合后';
  $('prev-btn').disabled=frameIndex<=0;$('start-btn').disabled=frameIndex<=0;
  $('next-btn').disabled=frameIndex>=frames.length-1;$('end-btn').disabled=frameIndex>=frames.length-1;
  $('play-btn').textContent=playing?'❚❚ 暂停':'▶ 播放';
  $('status-right').textContent='蓝 K='+(fr.units&&fr.units.find(function(x){return x.side==='blue'&&!x.destroyed;})||{k:1}).k.toFixed(2)+' · 事件 '+(fr.events||[]).length+' 条';
}

function renderScoreChart(){
  var w=360,h=58,max=1;
  frames.forEach(function(f){max=Math.max(max,f.totals?f.totals.blue:0,f.totals?f.totals.red:0);});
  function line(key){return frames.map(function(f,i){var x=4+i*(w-8)/Math.max(1,frames.length-1),y=h-5-(f.totals?f.totals[key]:0)/max*(h-12);return x.toFixed(1)+','+y.toFixed(1);}).join(' ');}
  var px=4+frameIndex*(w-8)/Math.max(1,frames.length-1);
  $('score-chart').innerHTML='<polyline points="'+line('blue')+'" fill="none" stroke="#58a6ff" stroke-width="2"/><polyline points="'+line('red')+'" fill="none" stroke="#ff6b6b" stroke-width="2"/><line x1="'+px+'" x2="'+px+'" y1="0" y2="'+h+'" stroke="#e6edf3" stroke-width="1"/>';
}

function evCat(t){
  if(t==='shot')return 'shot';if(t==='kill'||t==='casualty')return 'kill';
  if(t==='impact'||t==='smoke')return 'impact';if(t==='objective')return 'objective';
  if(t==='reject')return 'reject';
  return ['uav_launch','uav_return','uav_lost','ew_toggle','intel_created','air_control','radar_strike','surveillance'].indexOf(t)>=0?'m3':'other';
}
function describeEvent(ev){
  switch(ev.type){
    case 'shot':return ev.shooter+' → '+ev.target+' · '+ev.ammo+' · '+ev.range+'格 · '+(ev.hit?'命中':'未中')+(ev.pen?' · 穿透('+esc(ev.face||'')+')':'');
    case 'kill':return '击毁 '+ev.unit+'（攻击方 '+sideName(ev.by)+'，当量 '+ev.eq+'）';
    case 'casualty':return ev.unit+' 减员 '+ev.n+'（余 '+ev.left+'）';
    case 'rout':return ev.unit+' 溃散';case 'split':return ev.unit+' 解体';
    case 'cqb':return '同格混战 @ '+fmtPos(ev.pos);
    case 'impact':return '落点 '+fmtPos(ev.impact)+'（瞄准 '+fmtPos(ev.aim)+'，偏差 '+ev.deviation+'格，'+ev.rounds+'发）';
    case 'smoke':return '烟幕展开 @ '+fmtPos(ev.pos);case 'objective':return '目标点 '+ev.id+'：'+sideName(ev.from)+' → '+sideName(ev.to);
    case 'friendly-fire':return '友伤波及 '+ev.unit+'（'+ev.cause+'）';
    case 'uav_launch':return '放飞 '+ev.uav+'（'+ev.model+'）';case 'uav_return':return '无人机返航 '+ev.unit;case 'uav_lost':return '无人机损失 '+ev.unit+'（'+ev.cause+'）';
    case 'ew_toggle':return '电战 '+ev.unit+' 开机='+ev.on;case 'intel_created':return '生成 '+ev.level+' 情报 → '+ev.target+'（概略 '+fmtPos(ev.approx_pos)+'）';
    case 'air_control':return '制空检定 '+sideName(ev.side)+'：'+(ev.result||'—');case 'radar_strike':return '拔雷达 '+ev.radar+'：'+ev.status;
    case 'surveillance':return '持续监视达成 '+sideName(ev.side);case 'reject':return '拒单 '+ev.unit+'：'+ev.reason;
    default:return JSON.stringify(ev).slice(0,180);
  }
}
function renderEvents(){
  var cat=$('event-filter').value,q=$('event-search').value.trim().toLowerCase(),fr=frames[frameIndex];
  var evs=(fr.events||[]).filter(function(ev){
    if(cat!=='all'&&evCat(ev.type)!==cat)return false;
    if(q&&JSON.stringify(ev).toLowerCase().indexOf(q)<0)return false;return true;
  });
  $('tab-btn-events').textContent='事件 '+(fr.events||[]).length;
  if(!evs.length){$('events-list').innerHTML='<div class="empty">'+(frameIndex===0?'开局帧无结算事件；点击播放或下一回合查看。':'本回合没有符合筛选条件的事件。')+'</div>';return;}
  $('events-list').innerHTML=evs.slice(0,350).map(function(ev,i){
    var cls=ev.type==='shot'&&ev.hit?'hit':(['kill','objective','radar_strike'].indexOf(ev.type)>=0?'good':'');
    return '<div class="event" data-ev-idx="'+i+'"><div class="event-top"><span class="ev-type '+cls+'">'+esc(ev.type)+'</span><span>#'+i+'</span></div><div class="event-desc">'+esc(describeEvent(ev))+'</div></div>';
  }).join('')+(evs.length>350?'<div class="empty">仅显示前 350 条，请用类型或关键词筛选</div>':'');
  // 保存原始匹配数组供点击定位
  window.__matchedEvents=evs;
}

function renderUnits(){
  var q=$('unit-search').value.trim().toLowerCase(),fr=frames[frameIndex];
  var list=visibleEntities(fr).slice().sort(function(a,b){return a.side===b.side?(a.id<b.id?-1:a.id>b.id?1:0):(a.side<b.side?-1:1);});
  var shown=list.filter(function(it){var txt=(it.id+' '+(it.data.kind||'')+' '+(it.data.co||'')).toLowerCase();return !q||txt.indexOf(q)>=0;});
  if(!shown.length){$('units-list').innerHTML='<div class="empty">当前视角与搜索条件下没有算子。</div>';return;}
  $('units-list').innerHTML=shown.slice(0,400).map(function(it){
    var u=it.data,sub=it.kind==='contact'?('敌方接触 · '+u.confidence+' · '+fmtPos(it.pos)):((u.kind||'')+' · '+fmtPos(it.pos));
    return '<div class="unit-row'+(selectedId===it.id?' sel':'')+'" data-unit-row="'+esc(it.id)+'"><div class="unit-main"><b>'+esc(it.id)+'</b><small>'+esc(sub)+'</small></div><span class="badge '+it.side+(it.destroyed?' warn':'')+'">'+(it.destroyed?'已毁':sideName(it.side))+'</span></div>';
  }).join('')+(shown.length>400?'<div class="empty">仅显示前 400 项，请搜索过滤</div>':'');
}

function kvRow(k,v){return '<tr><td>'+esc(k)+'</td><td class="mono">'+esc(v)+'</td></tr>';}
function renderDetail(){
  var it=selectedId?findEntity(selectedId):null;
  if(!it){$('detail-box').className='empty';$('detail-box').innerHTML=selectedId?'选中对象在当前视角不可见（切回全知视角可查看导演数据）。<div style="margin-top:12px"><button id="clear-sel-btn">清除选择</button></div>':'点击地图上的算子或算子列表中的条目查看详情。';return;}
  $('detail-box').className='';var rowsHtml='';
  if(it.kind==='contact'){
    var c=it.data;
    rowsHtml+=kvRow('类型','敌方接触（受迷雾裁切）')+kvRow('ID',c.id)+kvRow('粗类',c.cls)+kvRow('置信度',c.confidence)+kvRow('观测位置',fmtPos(c.pos))+kvRow('最后发现回合',c.last_seen_turn)+(c.kind?kvRow('已识别型号',c.kind):'')+'';
  }else{
    var u=it.data;
    rowsHtml+=kvRow('阵营 / ID',sideName(u.side)+' / '+u.id)+kvRow('型号',u.kind)+kvRow('类别',u.class+' / '+u.role)+kvRow('连 / 国',(u.co||'营直属')+' / '+u.country)+kvRow('位置',fmtPos(u.pos))+kvRow('朝向 / 姿态',u.facing+'° / '+u.posture)+kvRow('人数 / 形态',(u.strength||'—')+' / '+(u.form||'—'))+kvRow('凝聚力 / 压制',u.cohesion+' / '+u.suppression)+kvRow('战备乘数 K',fmtNum(u.k))+kvRow('隐蔽 / 受损',u.concealed+' / '+u.damaged)+kvRow('待生效命令',u.pending?(u.pending.type+' → T'+u.pending.ready_turn+'（延迟 '+u.pending.delay+'）'):'无')+kvRow('当前执行',u.active_type?(u.active_type+'（余 '+u.active_steps+' 步）'):'无');
    if(u.ew_role)rowsHtml+=kvRow('电战',u.ew_role+' · 开机='+u.ew_on);if(u.is_uav)rowsHtml+=kvRow('无人机', '续航 '+u.endurance_left+' · 操作组 '+u.operator);
    if(u.ammo)rowsHtml+=kvRow('弹药',Object.keys(u.ammo).map(function(k){return k+':'+u.ammo[k];}).join('  '));
    if(u.supply)rowsHtml+=kvRow('补给载荷',Object.keys(u.supply).map(function(k){return k+':'+u.supply[k];}).join('  '));
  }
  $('detail-box').innerHTML='<div class="kv"><h3>'+esc(it.id)+'</h3><div class="sub">'+(it.destroyed?'已被击毁（当前位置为记录位置）':'点击位置可居中查看')+'</div><table class="kv-table">'+rowsHtml+'</table></div><div class="kv-actions"><button id="detail-center-btn">地图居中</button><button id="clear-sel-btn">取消选择</button></div>';
}

function renderOutcome(){
  var o=replay.outcome||{},meta=replay.scenario||{};
  var row=function(name,a,b){return '<tr><td>'+name+'</td><td>'+fmtNum(a)+'</td><td>'+fmtNum(b)+'</td></tr>';};
  var stages=(o.stages||[]).map(function(s){return '阶段 '+s.stage+'（至 T'+s.turns+'）：蓝 '+fmtNum(s.total.blue)+' / 红 '+fmtNum(s.total.red);}).join('<br>');
  $('outcome-box').innerHTML='<div class="outcome-card"><h3>'+esc(VERDICT_NAMES[o.verdict]||o.verdict||'—')+' · '+(o.winner==='draw'?'平局':sideName(o.winner)+'获胜')+'</h3><div style="color:var(--muted)">回合 '+o.turns+(o.finished?' · 提前达成判定':' · 未提前结束')+' · 判定码 '+esc(o.verdict)+'</div></div>'
    +'<div class="outcome-card"><h4 style="margin:0 0 8px">R-7.4 分项对账</h4><table class="bar-table"><tr><th>分项</th><th>蓝</th><th>红</th></tr>'
    +row('控点',o.blue&&o.blue.objective_score,o.red&&o.red.objective_score)+row('体系',o.blue&&o.blue.system_score,o.red&&o.red.system_score)+row('保存',o.blue&&o.blue.preserve_score,o.red&&o.red.preserve_score)+row('情报',o.blue&&o.blue.intel_score,o.red&&o.red.intel_score)+row('减分',o.blue&&o.blue.penalty_score,o.red&&o.red.penalty_score)+row('总分',o.totals&&o.totals.blue,o.totals&&o.totals.red)+'</table></div>'
    +'<div class="outcome-card"><h4 style="margin:0 0 8px">对局元信息</h4><div style="color:#cbd5e1;font-size:12px">地图：'+esc(meta.map_name)+'（'+esc(meta.map_id)+'）<br>来源国：蓝 '+esc(meta.blue_country)+' / 红 '+esc(meta.red_country)+' · 种子 '+esc(meta.seed)+'<br>Bot：蓝 '+esc(meta.blue_bot||'—')+' / 红 '+esc(meta.red_bot||'—')+'<br>协议：v'+esc(replay.protocol_version)+' · 格式 v'+esc(replay.format_version)+'<br>蓝 ORBAT 条目 '+Object.keys(meta.blue_orbat&&meta.blue_orbat.units||[]).length+' · 红 '+Object.keys(meta.red_orbat&&meta.red_orbat.units||[]).length+'</div>'+(stages?'<div style="margin-top:8px;color:var(--muted);font-size:12px">'+stages+'</div>':'')+'</div>';
}

function renderHeader(){
  var m=replay.map,s=replay.scenario||{},o=replay.outcome||{};
  $('subtitle').textContent=m.name+'（'+m.id+'） · 单文件快照回放';
  $('meta-chips').innerHTML='<span class="chip">蓝 <b>'+esc(s.blue_country||'—')+'</b> vs 红 <b>'+esc(s.red_country||'—')+'</b></span><span class="chip">种子 <b>'+esc(s.seed)+'</b></span><span class="chip">协议 <b>v'+esc(replay.protocol_version)+'</b></span><span class="chip">终局 <b>'+esc(o.grade_label||VERDICT_NAMES[o.verdict]||o.verdict||'—')+'</b></span>';
}
function renderAll(){renderMap();renderHUD();renderScoreChart();renderEvents();renderUnits();renderDetail();renderMinimap();}

function setFrame(i,fromPlay){
  i=Math.max(0,Math.min(frames.length-1,Number(i)||0));frameIndex=i;
  if(!fromPlay&&playing&&i>=frames.length-1){playing=false;}
  renderAll();
}
function togglePlay(){
  if(playing){playing=false;renderHUD();return;}
  if(frameIndex>=frames.length-1)frameIndex=0;
  playing=true;rafLast=performance.now();acc=0;renderHUD();requestAnimationFrame(tick);
}
function tick(now){
  if(!playing)return;var dt=now-rafLast;rafLast=now;acc+=dt;var step=1000/speed;
  if(acc>=step){var n=Math.floor(acc/step);acc-=n*step;setFrame(Math.min(frames.length-1,frameIndex+n),true);if(frameIndex>=frames.length-1){playing=false;renderHUD();return;}}
  requestAnimationFrame(tick);
}
function switchTab(name){
  activeTab=name;document.querySelectorAll('.tab').forEach(function(b){b.classList.toggle('active',b.dataset.tab===name);});
  document.querySelectorAll('.tab-panel').forEach(function(p){p.classList.toggle('active',p.id==='panel-'+name);});
}
function selectEntity(id,jumpTab){
  selectedId=id;var it=findEntity(id);if(it)centerOnPos(it.pos,Math.min(view.w,2400));renderMap();renderUnits();renderDetail();if(jumpTab)switchTab('detail');
}
function jumpObjective(id){
  var objs=frames[frameIndex].objectives||[];for(var i=0;i<objs.length;i++)if(objs[i].id===id){centerOnPos(objs[i].pos,3200);break;}
}

// 控件绑定
$('play-btn').onclick=togglePlay;
$('prev-btn').onclick=function(){setFrame(frameIndex-1,false);};
$('next-btn').onclick=function(){setFrame(frameIndex+1,false);};
$('start-btn').onclick=function(){setFrame(0,false);};
$('end-btn').onclick=function(){setFrame(frames.length-1,false);};
$('frame-slider').oninput=function(){setFrame(Number(this.value),false);};
$('frame-num').onchange=function(){setFrame(Number(this.value),false);};
$('speed-select').onchange=function(){speed=Number(this.value)||1;};
document.querySelectorAll('.persp-btn, [data-persp]').forEach(function(b){b.onclick=function(){
  perspective=b.dataset.persp;document.querySelectorAll('[data-persp]').forEach(function(x){x.classList.toggle('active',x===b);});renderAll();
};});
['layer-fx','layer-orders','layer-intel','layer-wrecks'].forEach(function(id){$(id).onchange=function(){renderMap();renderUnits();renderDetail();renderMinimap();};});
document.querySelectorAll('.tab').forEach(function(b){b.onclick=function(){switchTab(b.dataset.tab);};});
$('event-filter').onchange=renderEvents;$('event-search').oninput=renderEvents;$('unit-search').oninput=renderUnits;
$('events-list').onclick=function(e){
  var row=e.target.closest('[data-ev-idx]');if(!row||!window.__matchedEvents)return;var ev=window.__matchedEvents[Number(row.dataset.evIdx)];if(!ev)return;
  if(ev.impact){centerOnPos(ev.impact,2200);}else if(ev.pos){centerOnPos(ev.pos,2200);}else if(ev.approx_pos){centerOnPos(ev.approx_pos,2200);}
  if(ev.unit){var it=findEntity(ev.unit);if(it){selectedId=it.id;renderMap();renderDetail();}}
};
$('units-list').onclick=function(e){var r=e.target.closest('[data-unit-row]');if(r)selectEntity(r.dataset.unitRow,false);};
$('detail-box').onclick=function(e){if(e.target.id==='detail-center-btn'&&selectedId){var it=findEntity(selectedId);if(it)centerOnPos(it.pos,1600);}if(e.target.id==='clear-sel-btn'){selectedId=null;renderMap();renderDetail();}};
$('zoom-in').onclick=function(){zoomBy(.72);};$('zoom-out').onclick=function(){zoomBy(1.38);};$('fit-map').onclick=function(){fitMap(true);};$('fit-action').onclick=fitAction;
$('center-sel').onclick=function(){var it=selectedId&&findEntity(selectedId);if(it)centerOnPos(it.pos,1800);else notify('请先在地图上点击一个算子');};
$('score-chart').onclick=function(e){var r=this.getBoundingClientRect(),p=(e.clientX-r.left)/r.width;setFrame(Math.round(p*(frames.length-1)),false);};

var mapSvg=$('map-svg');
mapSvg.addEventListener('wheel',function(e){e.preventDefault();zoomBy(e.deltaY>0?1.16:.86);},{passive:false});
mapSvg.addEventListener('pointerdown',function(e){if(e.button!==0)return;drag={x:e.clientX,y:e.clientY,vx:view.x,vy:view.y,moved:false};mapSvg.setPointerCapture(e.pointerId);mapSvg.classList.add('dragging');});
mapSvg.addEventListener('pointermove',function(e){if(!drag)return;var rect=mapSvg.getBoundingClientRect(),dx=(e.clientX-drag.x)*view.w/rect.width,dy=(e.clientY-drag.y)*view.h/rect.height;if(Math.abs(e.clientX-drag.x)+Math.abs(e.clientY-drag.y)>4)drag.moved=true;view.x=drag.vx-dx;view.y=drag.vy-dy;setView(view);});
mapSvg.addEventListener('pointerup',function(e){if(!drag)return;mapSvg.classList.remove('dragging');if(!drag.moved){var m=e.target.closest('[data-entity]');if(m){selectedId=m.dataset.entity;renderMap();renderDetail();renderUnits();}}drag=null;});

var mini=$('minimap');
function miniJump(e){var r=mini.getBoundingClientRect(),px=(e.clientX-r.left)/r.width,py=(e.clientY-r.top)/r.height;setViewCenter(px*worldW,py*worldH,view.w);}
mini.onclick=miniJump;

$('load-btn').onclick=function(){$('file-input').click();};
$('file-input').onchange=function(){
  var f=this.files&&this.files[0];if(!f)return;var reader=new FileReader();
  reader.onload=function(){try{var data=JSON.parse(String(reader.result));loadData(data);switchTab('events');notify('已载入回放：'+f.name);}catch(err){notify('载入失败：'+err.message,true);}};
  reader.readAsText(f);this.value='';
};

document.addEventListener('keydown',function(e){
  var tag=(e.target&&e.target.tagName)||'';if(tag==='INPUT'||tag==='SELECT'||tag==='TEXTAREA')return;
  if(e.code==='Space'){e.preventDefault();togglePlay();}
  else if(e.code==='ArrowRight'){e.preventDefault();setFrame(frameIndex+1,false);}
  else if(e.code==='ArrowLeft'){e.preventDefault();setFrame(frameIndex-1,false);}
  else if(e.code==='Home'){setFrame(0,false);}else if(e.code==='End'){setFrame(frames.length-1,false);}
  else if(e.key==='1'||e.key==='2'||e.key==='3'){var p=e.key==='1'?'omniscient':e.key==='2'?'blue':'red';document.querySelector('[data-persp="'+p+'"]').click();}
  else if(e.key==='f'||e.key==='F'){fitAction();}
});
window.addEventListener('resize',function(){renderMinimap();});

document.addEventListener('click',function(e){var b=e.target.closest('[data-obj]');if(b)jumpObjective(b.dataset.obj);});

try{
  var embedded=JSON.parse($('replay-data').textContent);
  loadData(embedded);
  var params=new URLSearchParams(location.search),q=params.get('frame');if(q!==null)setFrame(Number(q)||0,false);
  var p=params.get('persp');if(p==='omniscient'||p==='blue'||p==='red'){document.querySelector('[data-persp="'+p+'"]').click();}
  var sel=params.get('select');if(sel){selectedId=sel;renderMap();renderUnits();renderDetail();}
  var tb=params.get('tab');if(tb==='events'||tb==='units'||tb==='detail'||tb==='outcome')switchTab(tb);
  if(params.get('focus')==='1')fitAction();
}catch(err){fatal(err&&err.message||err);}
})();
</script>
</body>
</html>`
