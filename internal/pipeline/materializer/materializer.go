package materializer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/John-Robertt/AVMC/internal/protocol"
	"github.com/John-Robertt/AVMC/internal/support/fsx"
	"github.com/John-Robertt/AVMC/internal/support/httpx"
)

// Config 是 materializer 模块的独立配置，接收最终生效的图片代理地址（空串代表直连）。
type Config struct {
	ImageProxyURL string
	// HTTPClient 仅供单元测试注入本地模拟传输；生产路径留空由模块通过 support/httpx 创建。
	HTTPClient *http.Client
}

// Runner 是无状态衍生制品算子执行器：按算子指令在暂存目录中生成并落盘 NFO 与图片文件。
type Runner struct {
	client *http.Client
}

// New 根据模块配置构造制品生产执行器。
func New(cfg Config) (*Runner, error) {
	c := cfg.HTTPClient
	if c == nil {
		var err error
		c, err = httpx.NewClient(cfg.ImageProxyURL)
		if err != nil {
			return nil, err
		}
	}
	return &Runner{client: c}, nil
}

// Run 按 req.Ops 顺序在 req.StagingDir 内生成并 fsync 落盘全部配套文件，返回暂存文件引用列表。
func (r *Runner) Run(ctx context.Context, req protocol.MaterializeRequest) protocol.Envelope[protocol.MaterializeResult] {
	if len(req.Ops) == 0 {
		return protocol.OK(protocol.MaterializeResult{Artifacts: []protocol.StagedArtifact{}})
	}
	stagingDir := strings.TrimSpace(req.StagingDir)
	if stagingDir == "" {
		return protocol.Fail[protocol.MaterializeResult](protocol.Diagnostic{
			Code:    protocol.ErrIOFailed,
			Message: "staging_dir 不能为空",
		})
	}
	stagingDir = filepath.Clean(stagingDir)

	var (
		stagedFanartBytes []byte
		seenNames         = make(map[string]struct{}, len(req.Ops))
		artifacts         = make([]protocol.StagedArtifact, 0, len(req.Ops))
	)

	for _, op := range req.Ops {
		if err := ctx.Err(); err != nil {
			return protocol.Fail[protocol.MaterializeResult](protocol.Diagnostic{
				Code:     protocol.ErrIOFailed,
				Message:  fmt.Sprintf("制品生产已取消：%v", err),
				Canceled: true,
			})
		}

		name := extractTargetFilename(op.TargetAbs)
		if name == "" {
			return protocol.Fail[protocol.MaterializeResult](protocol.Diagnostic{
				Code:    protocol.ErrIOFailed,
				Message: fmt.Sprintf("算子目标路径非法：%q", op.TargetAbs),
			})
		}
		lowerName := strings.ToLower(name)
		if _, dup := seenNames[lowerName]; dup {
			return protocol.Fail[protocol.MaterializeResult](protocol.Diagnostic{
				Code:    protocol.ErrIOFailed,
				Message: fmt.Sprintf("算子列表包含重复的目标文件名：%q", name),
			})
		}
		seenNames[lowerName] = struct{}{}

		var data []byte
		switch op.Op {
		case protocol.OpRenderNFO:
			if req.Metadata == nil {
				return protocol.Fail[protocol.MaterializeResult](protocol.Diagnostic{
					Code:    protocol.ErrIOFailed,
					Message: "渲染 NFO 缺少作品元数据",
				})
			}
			b, err := encodeNFO(*req.Metadata)
			if err != nil {
				return protocol.Fail[protocol.MaterializeResult](protocol.Diagnostic{
					Code:    protocol.ErrIOFailed,
					Message: fmt.Sprintf("生成 NFO 失败：%v", err),
				})
			}
			data = b

		case protocol.OpDownloadFanart:
			if req.Metadata == nil || req.Metadata.Fanart == nil || strings.TrimSpace(req.Metadata.Fanart.URL) == "" {
				return protocol.Fail[protocol.MaterializeResult](protocol.Diagnostic{
					Code:    protocol.ErrParseFailed,
					Message: "provider 未提供 fanart_url，无法下载 fanart.jpg",
				})
			}
			b, err := r.downloadImage(ctx, *req.Metadata.Fanart)
			if err != nil {
				canceled := ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
				return protocol.Fail[protocol.MaterializeResult](protocol.Diagnostic{
					Code:     protocol.ErrFetchFailed,
					Message:  fmt.Sprintf("下载 fanart 失败：%v", err),
					Canceled: canceled,
				})
			}
			stagedFanartBytes = b
			data = b

		case protocol.OpCropPosterFromStagedFanart, protocol.OpCropPosterFromLocalFanart:
			var srcBytes []byte
			if op.Op == protocol.OpCropPosterFromStagedFanart {
				if len(stagedFanartBytes) == 0 {
					return protocol.Fail[protocol.MaterializeResult](protocol.Diagnostic{
						Code:    protocol.ErrIOFailed,
						Message: "裁切 poster 失败：缺少同批次下载的 fanart 数据",
					})
				}
				srcBytes = stagedFanartBytes
			} else {
				var err error
				srcBytes, err = readBoundedLocalFile(op.ExistingFanartAbs, httpx.MaxImageBytes)
				if err != nil {
					code := protocol.ErrIOFailed
					if fsx.IsPathTypeConflict(err) {
						code = protocol.ErrTargetConflict
					}
					return protocol.Fail[protocol.MaterializeResult](protocol.Diagnostic{
						Code:    code,
						Message: fmt.Sprintf("读取 fanart 失败，无法生成 poster：%v", err),
					})
				}
			}
			b, err := cropPosterRightHalfJPEG(srcBytes)
			if err != nil {
				return protocol.Fail[protocol.MaterializeResult](protocol.Diagnostic{
					Code:    protocol.ErrIOFailed,
					Message: fmt.Sprintf("生成 poster 失败：%v", err),
				})
			}
			data = b

		default:
			return protocol.Fail[protocol.MaterializeResult](protocol.Diagnostic{
				Code:    protocol.ErrIOFailed,
				Message: fmt.Sprintf("不支持的制品算子：%q", op.Op),
			})
		}

		if err := fsx.WriteFileAtomicReplace(stagingDir, name, data); err != nil {
			code := protocol.ErrIOFailed
			if fsx.IsPathTypeConflict(err) {
				code = protocol.ErrTargetConflict
			}
			return protocol.Fail[protocol.MaterializeResult](protocol.Diagnostic{
				Code:    code,
				Message: fmt.Sprintf("写入暂存文件 %q 失败：%v", name, err),
			})
		}

		artifacts = append(artifacts, protocol.StagedArtifact{
			StagedAbs: filepath.Join(stagingDir, name),
			TargetAbs: filepath.Clean(strings.TrimSpace(op.TargetAbs)),
		})
	}

	return protocol.OK(protocol.MaterializeResult{Artifacts: artifacts})
}

func (r *Runner) downloadImage(ctx context.Context, res protocol.RemoteResource) ([]byte, error) {
	if r.client == nil {
		return nil, errors.New("image client 为空")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSpace(res.URL), nil)
	if err != nil {
		return nil, err
	}
	for k, v := range res.Headers {
		req.Header.Set(k, v)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := httpx.ReadAllBounded(resp.Body, httpx.MaxImageBytes)
	if err != nil {
		return nil, err
	}
	if err := validateImagePayload(b); err != nil {
		return nil, err
	}
	return b, nil
}

func extractTargetFilename(targetAbs string) string {
	p := strings.TrimSpace(targetAbs)
	if p == "" {
		return ""
	}
	last := p[len(p)-1]
	if last == '/' || last == '\\' {
		return ""
	}
	name := filepath.Base(p)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return ""
	}
	return name
}

func readBoundedLocalFile(path string, maxBytes int64) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, &fsx.PathTypeConflictError{
			Path: path,
			Want: "regular file",
			Got:  fsx.FileModeKind(fi.Mode()),
		}
	}
	if fi.Size() > maxBytes {
		return nil, fmt.Errorf("本地 fanart 文件过大（size=%d limit=%d bytes）", fi.Size(), maxBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := httpx.ReadAllBounded(f, maxBytes)
	if errors.Is(err, httpx.ErrBodyTooLarge) {
		return nil, fmt.Errorf("本地 fanart 文件超过大小上限（limit=%d bytes）", maxBytes)
	}
	return b, err
}
