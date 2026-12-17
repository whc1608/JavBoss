package cover

import (
	"bytes"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

func TestCoverWidthGuard(t *testing.T) {
	dir := t.TempDir()
	mk := func(name string, w, h int) string {
		var b bytes.Buffer
		jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h)), nil)
		p := filepath.Join(dir, name)
		os.WriteFile(p, b.Bytes(), 0o644)
		return p
	}
	// 窄图：宽度探测应返回真实宽度
	p := mk("abc-001.jpg", 240, 320)
	if w, ok := coverImageWidth(p); !ok || w != 240 {
		t.Fatalf("width=%d ok=%v, want 240/true", w, ok)
	}
	if isSharpCover(p) {
		t.Fatal("240px 不应算清晰封面")
	}
	// 宽图
	p2 := mk("abc-002.jpg", 1200, 1600)
	if !isSharpCover(p2) {
		t.Fatal("1200px 应算清晰封面")
	}
	t.Logf("窄图 isSharp=false，宽图 isSharp=true，判定正确")
}
