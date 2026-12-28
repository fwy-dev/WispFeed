package media

import (
	"encoding/binary"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"

	"github.com/fwy-dev/WispFeed/internal/posts"
)

type format struct {
	kind      posts.MediaType
	mime, ext string
}

// 从暂存文件独立读取文件头，不信任客户端文件名和类型
func inspect(src io.ReaderAt, size int64) (format, error) {
	if size <= 0 {
		return format{}, ErrInvalid
	}
	if size > VideoLimit {
		return format{}, ErrTooLarge
	}
	var header [512]byte
	n, err := src.ReadAt(header[:min(size, 512)], 0)
	if err != nil {
		return format{}, ErrInvalid
	}
	mime := http.DetectContentType(header[:n])
	if mime == "video/mp4" {
		if valid, _ := videoLayout(src, size); !valid {
			return format{}, ErrInvalid
		}
		return format{posts.MediaVideo, mime, ".mp4"}, nil
	}
	ext := map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/gif": ".gif"}[mime]
	if ext == "" {
		return format{}, ErrInvalid
	}
	if size > ImageLimit {
		return format{}, ErrTooLarge
	}
	cfg, _, err := image.DecodeConfig(io.NewSectionReader(src, 0, size))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return format{}, ErrInvalid
	}
	return format{posts.MediaImage, mime, ext}, nil
}

// 音频也可能有 MP4 文件头，需检查视频轨和非空数据块，按长度跳过载荷
func videoLayout(src io.ReaderAt, size int64) (valid, fastStart bool) {
	var track, data bool
	remaining := 4096
	var walk func(start, end int64, parent string) bool
	walk = func(start, end int64, parent string) bool {
		for off := start; off < end; {
			remaining--
			var h [16]byte
			if remaining < 0 || end-off < 8 {
				return false
			}
			if _, err := src.ReadAt(h[:8], off); err != nil {
				return false
			}
			length := int64(binary.BigEndian.Uint32(h[:4]))
			head := int64(8)
			switch length {
			case 0:
				length = end - off
			case 1:
				if end-off < 16 {
					return false
				}
				if _, err := src.ReadAt(h[8:], off+8); err != nil {
					return false
				}
				head = 16
				length = int64(binary.BigEndian.Uint64(h[8:]))
			}
			if length < head || length > end-off {
				return false
			}
			box := string(h[4:8])
			switch parent + "/" + box {
			case "/mdat":
				data = data || length > head
			case "/moov", "moov/trak", "trak/mdia":
				if parent == "" {
					fastStart = !data
				}
				if !walk(off+head, off+length, box) {
					return false
				}
			case "mdia/hdlr":
				if length-head < 12 {
					return false
				}
				if _, err := src.ReadAt(h[:4], off+head+8); err != nil {
					return false
				}
				track = track || string(h[:4]) == "vide"
			}
			off += length
		}
		return true
	}
	valid = walk(0, size, "") && track && data
	return valid, fastStart
}
