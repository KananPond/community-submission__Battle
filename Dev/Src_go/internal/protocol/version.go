package protocol

// 协议版本与线格式常量。对应 RULES.md R-9、R-8.4。
const (
	// ProtocolVersion 协议版本号。字段语义变化时递增，冻结后不得随意改（R-9）。
	// v2：地形按行字符串、intel 与电战 / 空中状态入协议。
	ProtocolVersion = 2

	// MaxLineBytes 单行 JSON 字节上限。R-8.4 标【待标定】，这里给一个够用的默认值。
	MaxLineBytes = 1024 * 1024
)

// 地图网格规模（R-1.1：六角 100m，150×150）。
const (
	GridCols = 150
	GridRows = 150
	GridHexM = 100
)

// StackLimit 每格每方堆叠上限（R-2.8）。
const StackLimit = 3

// SquadFullStrength 步兵班满编人数（R-2.3.1）。
const SquadFullStrength = 6

// MaxSupplyTargets 补给车一次最多补几个单位（R-4.7.1：营部 1 个、补给车 3 个）。
const MaxSupplyTargets = 3

// GridSize 是网格的宽高对，供越界检查使用。
type GridSize struct {
	Cols int
	Rows int
}

// DefaultGrid 与地图 json 的 grid 一致。
var DefaultGrid = GridSize{Cols: GridCols, Rows: GridRows}
