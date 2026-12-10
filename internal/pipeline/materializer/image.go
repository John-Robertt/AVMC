package materializer

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	_ "image/png" // 注册 PNG 解码器（源 fanart 可能是 JPEG 或 PNG）
)

const (
	maxImageDimension = 16384
	maxImagePixels    = 100_000_000
)

type subImager interface {
	SubImage(r image.Rectangle) image.Image
}

// validateImagePayload 校验字节流为受支持的合法图片格式（JPEG/PNG）且尺寸处于安全范围内，
// 用于拦截空响应、HTML 防盗链伪 200 响应及恶意图片解压炸弹。
func validateImagePayload(data []byte) error {
	if len(data) == 0 {
		return errors.New("图片内容为空")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("响应内容不是有效的 JPEG/PNG 图片：%w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return errors.New("图片尺寸无效")
	}
	if cfg.Width > maxImageDimension || cfg.Height > maxImageDimension || int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return fmt.Errorf("图片分辨率超出安全上限：%dx%d", cfg.Width, cfg.Height)
	}
	return nil
}

// cropPosterRightHalfJPEG 从 fanart 图片字节流中裁切右半边并编码为 JPEG（质量 95）。
// 优先利用标准库 SubImage 接口零像素拷贝取右半边视图编码，仅对不支持 SubImage 的罕见图像回退 draw.Draw。
func cropPosterRightHalfJPEG(fanart []byte) ([]byte, error) {
	if err := validateImagePayload(fanart); err != nil {
		return nil, err
	}

	img, _, err := image.Decode(bytes.NewReader(fanart))
	if err != nil {
		return nil, err
	}

	b := img.Bounds()
	if b.Dx() < 2 || b.Dy() <= 0 {
		return nil, errors.New("图片尺寸无效或宽度不足以裁切右半边")
	}

	x0 := b.Min.X + b.Dx()/2
	srcRect := image.Rect(x0, b.Min.Y, b.Max.X, b.Max.Y)

	var cropped image.Image
	if si, ok := img.(subImager); ok {
		cropped = si.SubImage(srcRect)
	} else {
		dst := image.NewRGBA(image.Rect(0, 0, srcRect.Dx(), srcRect.Dy()))
		draw.Draw(dst, dst.Bounds(), img, srcRect.Min, draw.Src)
		cropped = dst
	}

	var out bytes.Buffer
	if err := jpeg.Encode(&out, cropped, &jpeg.Options{Quality: 95}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
