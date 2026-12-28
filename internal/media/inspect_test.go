package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

// 构造最小容器结构测试轨道识别
func box(name string, payload []byte) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint32(b, uint32(8+len(payload)))
	copy(b[4:], name)
	return append(b, payload...)
}

func TestInspectVideo(t *testing.T) {
	ftyp := box("ftyp", []byte("isom0000isommp42"))
	track := func(handler string) []byte {
		return box("moov", box("trak", box("mdia", box("hdlr", []byte("00000000"+handler)))))
	}
	clip := bytes.Join([][]byte{ftyp, box("mdat", []byte("payload")), track("vide")}, nil)
	f, err := inspect(bytes.NewReader(clip), int64(len(clip)))
	if err != nil || f.mime != "video/mp4" {
		t.Fatalf("MP4: %v %v", f, err)
	}
	for _, data := range [][]byte{
		ftyp, clip[:len(clip)-1], bytes.Join([][]byte{ftyp, box("mdat", []byte("payload")), track("soun")}, nil),
		bytes.Join([][]byte{ftyp, track("vide"), box("mdat", nil)}, nil),
	} {
		if _, err := inspect(bytes.NewReader(data), int64(len(data))); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted invalid video: %v", err)
		}
	}
	if _, err := inspect(bytes.NewReader(clip), VideoLimit+1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("video limit: %v", err)
	}
}

func TestInspectImages(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	var jpg, pngFile, gifFile bytes.Buffer
	if err := jpeg.Encode(&jpg, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&pngFile, img); err != nil {
		t.Fatal(err)
	}
	if err := gif.Encode(&gifFile, img, nil); err != nil {
		t.Fatal(err)
	}
	for mime, buf := range map[string]*bytes.Buffer{"image/png": &pngFile, "image/jpeg": &jpg, "image/gif": &gifFile} {
		f, err := inspect(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil || f.mime != mime {
			t.Fatalf("%s: %v %v", mime, f, err)
		}
	}
	if _, err := inspect(bytes.NewReader(make([]byte, 0)), 0); !errors.Is(err, ErrInvalid) {
		t.Error("empty file accepted")
	}
	large := append(pngFile.Bytes(), make([]byte, 512)...)
	if _, err := inspect(bytes.NewReader(large), ImageLimit+1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("image limit: %v", err)
	}
}
