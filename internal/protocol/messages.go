package protocol

import (
	"regexp"
	"strings"
)

var canonicalCodeRE = regexp.MustCompile(`^[A-Z]{2,6}-[0-9]{2,5}$`)

// ParseCode 校验输入是否符合规范化大写作品编号格式（形如 CAWD-895，仅去除首尾空白，不做大小写转换）。
func ParseCode(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if !canonicalCodeRE.MatchString(s) {
		return "", false
	}
	return s, true
}

// ScanRequest 是 scanner 模块的输入单据，指定扫描根目录与需要跳过的目录列表。
type ScanRequest struct {
	RootDir     string   `json:"root_dir"`
	ExcludeDirs []string `json:"exclude_dirs,omitempty"`
}

// FileAsset 描述 scanner 发现的一条视频文件资产，在扫描期一次性固化绝对与相对路径。
type FileAsset struct {
	AbsPath string `json:"abs_path"`
	RelPath string `json:"rel_path"`
}

// Filename 提取保留原始扩展名大小写的文件名（兼容 POSIX / 与 Windows \ 分隔符）。
// 当 RelPath 为空时回退读取 AbsPath；当路径为空、以分隔符结尾或末段为 "."/".." 时返回空串。
func (a FileAsset) Filename() string {
	p := strings.TrimSpace(a.RelPath)
	if p == "" {
		p = strings.TrimSpace(a.AbsPath)
	}
	if p == "" {
		return ""
	}
	last := p[len(p)-1]
	if last == '/' || last == '\\' {
		return ""
	}
	if idx := strings.LastIndexAny(p, "/\\"); idx >= 0 {
		p = p[idx+1:]
	}
	if p == "" || p == "." || p == ".." {
		return ""
	}
	return p
}

// ScanResult 是 scanner 模块的输出载荷。
type ScanResult struct {
	Files []FileAsset `json:"files"`
}

// ResolveRequest 是 resolver 模块的输入单据。
type ResolveRequest struct {
	Files []FileAsset `json:"files"`
}

// WorkUnit 表示归属同一个唯一作品编号的一组视频文件。
type WorkUnit struct {
	Code    string      `json:"code"`
	Sources []FileAsset `json:"sources"`
}

// UnresolvedReason 说明文件未能归入 WorkUnit 的具体原因。
type UnresolvedReason string

const (
	UnresolvedNoMatch   UnresolvedReason = "no_match"
	UnresolvedAmbiguous UnresolvedReason = "ambiguous"
)

// UnresolvedAsset 记录无法提取唯一编号的视频文件及歧义候选编号列表。
type UnresolvedAsset struct {
	Source     FileAsset        `json:"source"`
	Reason     UnresolvedReason `json:"reason"`
	Candidates []string         `json:"candidates,omitempty"`
}

// ResolveResult 是 resolver 模块的输出载荷。
type ResolveResult struct {
	Units      []WorkUnit        `json:"units"`
	Unresolved []UnresolvedAsset `json:"unresolved"`
}

// PlanRequest 是 planner 模块的输入单据。
type PlanRequest struct {
	WorkspaceRoot string   `json:"workspace_root"`
	Unit          WorkUnit `json:"unit"`
}

// ArtifactOpKind 标识 planner 编译出的具体制品生产算子。
type ArtifactOpKind string

const (
	OpRenderNFO                  ArtifactOpKind = "render_nfo"
	OpDownloadFanart             ArtifactOpKind = "download_fanart"
	OpCropPosterFromStagedFanart ArtifactOpKind = "crop_poster_from_staged_fanart"
	OpCropPosterFromLocalFanart  ArtifactOpKind = "crop_poster_from_local_fanart"
)

// ArtifactOp 描述一条可被 materializer 直接执行的制品生产指令。
type ArtifactOp struct {
	Op                ArtifactOpKind `json:"op"`
	TargetAbs         string         `json:"target_abs"`
	ExistingFanartAbs string         `json:"existing_fanart_abs,omitempty"`
}

// FileMove 描述一条源视频归档移动指令，同时携带规划期算好的目标相对路径。
type FileMove struct {
	Src    FileAsset `json:"src"`
	DstAbs string    `json:"dst_abs"`
	DstRel string    `json:"dst_rel"`
}

// UnitChangePlan 是 planner 针对单个作品单元输出的完整变更计划。
type UnitChangePlan struct {
	Code      string       `json:"code"`
	TargetDir string       `json:"target_dir"`
	Ops       []ArtifactOp `json:"ops,omitempty"`
	Moves     []FileMove   `json:"moves,omitempty"`
}

// IsNoOp 判断该作品单元是否目标状态已完整、无需补齐制品也无需移动文件。
func (p UnitChangePlan) IsNoOp() bool {
	return len(p.Ops) == 0 && len(p.Moves) == 0
}

// RequiresMetadata 判断该计划是否需要调用 metadata 模块获取作品信息。
func (p UnitChangePlan) RequiresMetadata() bool {
	for _, op := range p.Ops {
		if op.Op == OpRenderNFO || op.Op == OpDownloadFanart {
			return true
		}
	}
	return false
}

// CachePolicy 控制 metadata 模块访问本地快照缓存的读写权限。
type CachePolicy string

const (
	CacheReadOnly  CachePolicy = "read_only"
	CacheReadWrite CachePolicy = "read_write"
)

// MetadataRequest 是 metadata 模块的输入单据。
type MetadataRequest struct {
	Code          string      `json:"code"`
	ProviderChain []string    `json:"provider_chain"`
	CachePolicy   CachePolicy `json:"cache_policy"`
}

// Rating 描述作品评分与评价人数（当前来源固定为 5 分制；无评分时 WorkMetadata.Rating 置为 nil）。
type Rating struct {
	Value float64 `json:"value"`
	Votes int     `json:"votes"`
}

// RemoteResource 描述一个可下载的远程媒体资源及其站点要求的请求头。
// 对 Fanart 而言，URL 同时用于下载 fanart.jpg 与写入 NFO 的 <fanart><thumb> 节点。
type RemoteResource struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

// WorkMetadata 是 metadata 模块输出的标准化作品信息单据。
type WorkMetadata struct {
	Code           string          `json:"code"`
	ProviderUsed   string          `json:"provider_used"`
	Website        string          `json:"website"`
	Title          string          `json:"title"`
	Director       string          `json:"director,omitempty"`
	Studio         string          `json:"studio,omitempty"`
	Label          string          `json:"label,omitempty"`
	Series         string          `json:"series,omitempty"`
	ReleaseDate    string          `json:"release_date,omitempty"`
	Year           int             `json:"year,omitempty"`
	RuntimeMinutes int             `json:"runtime_minutes,omitempty"`
	Rating         *Rating         `json:"rating,omitempty"`
	Actors         []string        `json:"actors,omitempty"`
	Genres         []string        `json:"genres,omitempty"`
	Tags           []string        `json:"tags,omitempty"`
	CoverURL       string          `json:"cover_url,omitempty"`
	Fanart         *RemoteResource `json:"fanart,omitempty"`
}

// MetadataResult 是 metadata 模块的输出载荷，同时携带完整站点尝试链路（失败时亦随信封返回）。
type MetadataResult struct {
	Metadata *WorkMetadata     `json:"metadata,omitempty"`
	Attempts []ProviderAttempt `json:"attempts,omitempty"`
}

// MaterializeRequest 是 materializer 模块的输入单据。
type MaterializeRequest struct {
	StagingDir string        `json:"staging_dir"`
	Ops        []ArtifactOp  `json:"ops"`
	Metadata   *WorkMetadata `json:"metadata,omitempty"`
}

// StagedArtifact 描述已在同分区暂存区生成完毕的配套文件引用，由 committer 以不覆盖原子方式落盘。
type StagedArtifact struct {
	StagedAbs string `json:"staged_abs"`
	TargetAbs string `json:"target_abs"`
}

// MaterializeResult 是 materializer 模块的输出载荷。
type MaterializeResult struct {
	Artifacts []StagedArtifact `json:"artifacts"`
}

// CommitRequest 是 committer 模块的输入单据，只包含目标目录、暂存文件路径与移动映射。
type CommitRequest struct {
	TargetDir string           `json:"target_dir"`
	Artifacts []StagedArtifact `json:"artifacts,omitempty"`
	Moves     []FileMove       `json:"moves,omitempty"`
}

// FileState 表示单个视频文件在本次归档中的最终状态。
type FileState string

const (
	FilePlanned    FileState = "planned"
	FileMoved      FileState = "moved"
	FileRolledBack FileState = "rolled_back"
	FileFailed     FileState = "failed"
)

// CommitReceipt 是 committer 模块的输出载荷，记录每个视频文件的最终状态（移动中途回滚时亦随信封返回）。
type CommitReceipt struct {
	Files []FileResult `json:"files"`
}
