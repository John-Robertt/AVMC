package materializer_test

import (
	"bytes"
	"context"
	"encoding/xml"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/John-Robertt/AVMC/internal/pipeline/materializer"
	"github.com/John-Robertt/AVMC/internal/protocol"
)

func makeTwoTonePNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	left := color.RGBA{R: 220, G: 20, B: 20, A: 255}
	right := color.RGBA{R: 20, G: 20, B: 220, A: 255}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < w/2 {
				img.SetRGBA(x, y, left)
			} else {
				img.SetRGBA(x, y, right)
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func makeTwoToneJPEG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	left := color.RGBA{R: 220, G: 20, B: 20, A: 255}
	right := color.RGBA{R: 20, G: 20, B: 220, A: 255}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < w/2 {
				img.SetRGBA(x, y, left)
			} else {
				img.SetRGBA(x, y, right)
			}
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95})
	return buf.Bytes()
}

func TestRunFullOpsNFOFanartAndZeroCopyPosterCrop(t *testing.T) {
	// 使用奇数宽度 JPEG 测试 YCbCr.SubImage 零拷贝边界（43 -> 右半边 22）。
	imgBytes := makeTwoToneJPEG(43, 20)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "https://www.javbus.com/CAWD-895" || r.Header.Get("Cookie") != "age=verified" {
			t.Errorf("未透传站点图片请求头: Referer=%q Cookie=%q", r.Header.Get("Referer"), r.Header.Get("Cookie"))
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(imgBytes)
	}))
	defer srv.Close()

	runner, err := materializer.New(materializer.Config{HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	stagingDir := filepath.Join(root, "cache", ".staging", "run-1", "CAWD-895")
	outDir := filepath.Join(root, "out", "CAWD-895")

	meta := &protocol.WorkMetadata{
		Code:           "CAWD-895",
		ProviderUsed:   "javbus",
		Website:        "https://www.javbus.com/CAWD-895",
		Title:          "Sample Movie",
		Director:       "Dir",
		Studio:         "Maker",
		Label:          "Label",
		Series:         "Series",
		ReleaseDate:    "2026-01-02",
		Year:           2026,
		RuntimeMinutes: 120,
		Rating:         &protocol.Rating{Value: 4.5, Votes: 100},
		Actors:         []string{"ActorB", "ActorA", "ActorA"},
		Genres:         []string{"Genre1"},
		Tags:           []string{"Tag1"},
		CoverURL:       srv.URL + "/cover.jpg",
		Fanart: &protocol.RemoteResource{
			URL: srv.URL + "/fanart.jpg",
			Headers: map[string]string{
				"Referer": "https://www.javbus.com/CAWD-895",
				"Cookie":  "age=verified",
			},
		},
	}

	env := runner.Run(context.Background(), protocol.MaterializeRequest{
		StagingDir: stagingDir,
		Metadata:   meta,
		Ops: []protocol.ArtifactOp{
			{Op: protocol.OpRenderNFO, TargetAbs: filepath.Join(outDir, "CAWD-895.nfo")},
			{Op: protocol.OpDownloadFanart, TargetAbs: filepath.Join(outDir, "fanart.jpg")},
			{Op: protocol.OpCropPosterFromStagedFanart, TargetAbs: filepath.Join(outDir, "poster.jpg")},
		},
	})
	if env.Status != protocol.StatusOK || env.Payload == nil || len(env.Payload.Artifacts) != 3 {
		t.Fatalf("期望生成 3 个暂存制品，实际 %#v", env)
	}

	// 验证 out/ 保持零触碰。
	if _, err := os.Stat(outDir); !os.IsNotExist(err) {
		t.Fatalf("materializer 不应创建 out/ 目录，实际 err=%v", err)
	}

	// 校验 NFO 全字段映射。
	nfoBytes, err := os.ReadFile(env.Payload.Artifacts[0].StagedAbs)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Title     string   `xml:"title"`
		SortTitle string   `xml:"sorttitle"`
		Studios   []string `xml:"studio"`
		Director  string   `xml:"director"`
		Set       struct {
			Name string `xml:"name"`
		} `xml:"set"`
		MPAA    string `xml:"mpaa"`
		Country string `xml:"country"`
		Ratings struct {
			Rating []struct {
				Name    string  `xml:"name,attr"`
				Max     int     `xml:"max,attr"`
				Default bool    `xml:"default,attr"`
				Value   float64 `xml:"value"`
				Votes   int     `xml:"votes"`
			} `xml:"rating"`
		} `xml:"ratings"`
		Actors []struct {
			Name  string `xml:"name"`
			Role  string `xml:"role"`
			Order int    `xml:"order"`
		} `xml:"actor"`
		Tags   []string `xml:"tag"`
		Genres []string `xml:"genre"`
	}
	if err := xml.Unmarshal(nfoBytes, &parsed); err != nil {
		t.Fatalf("解析生成 NFO 失败: %v", err)
	}
	if parsed.Title != "CAWD-895 Sample Movie" || parsed.SortTitle != "CAWD-895" ||
		parsed.Set.Name != "Series" || parsed.MPAA != "R18+" || parsed.Country != "JP" ||
		len(parsed.Studios) != 2 || len(parsed.Tags) != 3 || len(parsed.Genres) != 1 ||
		len(parsed.Actors) != 2 || parsed.Actors[0].Order != 0 || parsed.Actors[1].Order != 1 ||
		len(parsed.Ratings.Rating) != 1 || parsed.Ratings.Rating[0].Name != "javdb" || parsed.Ratings.Rating[0].Max != 5 {
		t.Fatalf("NFO 字段映射不符: %+v", parsed)
	}

	// 校验奇数宽裁切后的 poster.jpg 尺寸（43 - 21 = 22 x 20）及颜色偏蓝（右半边）。
	posterBytes, err := os.ReadFile(env.Payload.Artifacts[2].StagedAbs)
	if err != nil {
		t.Fatal(err)
	}
	posterImg, err := jpeg.Decode(bytes.NewReader(posterBytes))
	if err != nil {
		t.Fatalf("poster.jpg 解码失败: %v", err)
	}
	if posterImg.Bounds().Dx() != 22 || posterImg.Bounds().Dy() != 20 {
		t.Fatalf("奇数宽 poster 尺寸不符: %v", posterImg.Bounds())
	}
	r, _, b, _ := posterImg.At(11, 10).RGBA()
	if b <= r {
		t.Fatalf("poster 应取自蓝色右半边，实际 R=%d B=%d", r, b)
	}
}

func TestRunEdgeCasesHTMLFake200Width1AndCancel(t *testing.T) {
	// 1. 服务端返回 HTTP 200 但正文是防盗链 HTML -> 必须拒绝并返回 ErrFetchFailed。
	srvHTML := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<html><body>Hotlink Blocked</body></html>"))
	}))
	defer srvHTML.Close()

	runner, err := materializer.New(materializer.Config{HTTPClient: srvHTML.Client()})
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	envFake := runner.Run(context.Background(), protocol.MaterializeRequest{
		StagingDir: filepath.Join(root, "cache", ".staging", "r1", "CAWD-895"),
		Metadata: &protocol.WorkMetadata{
			Code:   "CAWD-895",
			Fanart: &protocol.RemoteResource{URL: srvHTML.URL + "/f.jpg"},
		},
		Ops: []protocol.ArtifactOp{{Op: protocol.OpDownloadFanart, TargetAbs: filepath.Join(root, "out", "CAWD-895", "fanart.jpg")}},
	})
	if envFake.Status != protocol.StatusFailed || envFake.Diagnostic.Code != protocol.ErrFetchFailed {
		t.Fatalf("HTML 伪 200 响应期望 ErrFetchFailed，实际 %#v", envFake)
	}

	// 2. 1px 宽本地 PNG 无法对半裁切 -> 返回 ErrIOFailed。
	narrowPath := filepath.Join(root, "narrow.png")
	if err := os.WriteFile(narrowPath, makeTwoTonePNG(1, 10), 0o644); err != nil {
		t.Fatal(err)
	}
	envNarrow := runner.Run(context.Background(), protocol.MaterializeRequest{
		StagingDir: filepath.Join(root, "cache", ".staging", "r2", "CAWD-895"),
		Ops: []protocol.ArtifactOp{{
			Op:                protocol.OpCropPosterFromLocalFanart,
			TargetAbs:         filepath.Join(root, "out", "CAWD-895", "poster.jpg"),
			ExistingFanartAbs: narrowPath,
		}},
	})
	if envNarrow.Status != protocol.StatusFailed || envNarrow.Diagnostic.Code != protocol.ErrIOFailed {
		t.Fatalf("1px 宽图裁切期望 ErrIOFailed，实际 %#v", envNarrow)
	}

	// 3. 预取消 ctx 立即短路，不创建 staging 目录。
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	stageCancel := filepath.Join(root, "cache", ".staging", "canceled", "CAWD-895")
	envCancel := runner.Run(canceledCtx, protocol.MaterializeRequest{
		StagingDir: stageCancel,
		Metadata:   &protocol.WorkMetadata{Code: "CAWD-895"},
		Ops:        []protocol.ArtifactOp{{Op: protocol.OpRenderNFO, TargetAbs: filepath.Join(root, "out", "CAWD-895", "CAWD-895.nfo")}},
	})
	if envCancel.Status != protocol.StatusFailed {
		t.Fatalf("已取消 ctx 应当立即失败: %#v", envCancel)
	}
	if _, err := os.Stat(stageCancel); !os.IsNotExist(err) {
		t.Fatalf("已取消 ctx 不应创建暂存目录")
	}

	// 4. 缺 Fanart URL -> ErrParseFailed；空 Title 的 NFO 回退为 CODE 且省略 ratings。
	envNoURL := runner.Run(context.Background(), protocol.MaterializeRequest{
		StagingDir: filepath.Join(root, "cache", ".staging", "r3", "CAWD-895"),
		Metadata:   &protocol.WorkMetadata{Code: "CAWD-895"},
		Ops:        []protocol.ArtifactOp{{Op: protocol.OpDownloadFanart, TargetAbs: filepath.Join(root, "out", "CAWD-895", "fanart.jpg")}},
	})
	if envNoURL.Status != protocol.StatusFailed || envNoURL.Diagnostic.Code != protocol.ErrParseFailed {
		t.Fatalf("缺 fanart URL 期望 ErrParseFailed，实际 %#v", envNoURL)
	}

	envFallbackNFO := runner.Run(context.Background(), protocol.MaterializeRequest{
		StagingDir: filepath.Join(root, "cache", ".staging", "r4", "CAWD-895"),
		Metadata:   &protocol.WorkMetadata{Code: "CAWD-895"},
		Ops:        []protocol.ArtifactOp{{Op: protocol.OpRenderNFO, TargetAbs: filepath.Join(root, "out", "CAWD-895", "CAWD-895.nfo")}},
	})
	if envFallbackNFO.Status != protocol.StatusOK {
		t.Fatalf("空标题 NFO 应回退 CODE 成功: %#v", envFallbackNFO)
	}
	b, _ := os.ReadFile(envFallbackNFO.Payload.Artifacts[0].StagedAbs)
	if !bytes.Contains(b, []byte("<title>CAWD-895</title>")) || bytes.Contains(b, []byte("<ratings>")) {
		t.Fatalf("回退 NFO 内容不符: %s", string(b))
	}

	// 5. 本地 fanart 路径为目录（非普通文件）-> 归类为 ErrTargetConflict。
	fanartDir := filepath.Join(root, "out", "CAWD-895", "fanart-dir")
	if err := os.MkdirAll(fanartDir, 0o755); err != nil {
		t.Fatal(err)
	}
	envConflict := runner.Run(context.Background(), protocol.MaterializeRequest{
		StagingDir: filepath.Join(root, "cache", ".staging", "r5", "CAWD-895"),
		Ops: []protocol.ArtifactOp{{
			Op:                protocol.OpCropPosterFromLocalFanart,
			TargetAbs:         filepath.Join(root, "out", "CAWD-895", "poster.jpg"),
			ExistingFanartAbs: fanartDir,
		}},
	})
	if envConflict.Status != protocol.StatusFailed || envConflict.Diagnostic.Code != protocol.ErrTargetConflict {
		t.Fatalf("本地 fanart 非普通文件期望 ErrTargetConflict，实际 %#v", envConflict)
	}
}
