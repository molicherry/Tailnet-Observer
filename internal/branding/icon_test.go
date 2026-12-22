package branding

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image/png"
	"os"
	"testing"
)

func TestClientBrandMatchesDashboard(t *testing.T) {
	original, err := os.ReadFile("../../web/public/observer.svg")
	if err != nil {
		t.Fatal(err)
	}
	svg := bytes.ReplaceAll(original, []byte("\r\n"), []byte("\n"))
	identity, err := os.ReadFile("observer.sha256")
	if err != nil {
		t.Fatal(err)
	}
	expected := fmt.Sprintf("%x  observer.svg\n%x  observer.ico\n", sha256.Sum256(svg), sha256.Sum256(WindowsIcon()))
	if !bytes.Equal(bytes.ReplaceAll(identity, []byte("\r\n"), []byte("\n")), []byte(expected)) {
		t.Fatal("dashboard and native artwork differ, regenerate with node web/icons.mjs")
	}
	for _, size := range []int{16, 20, 24, 32, 40, 48, 64, 128, 256} {
		img, err := png.Decode(bytes.NewReader(PNG(size)))
		if err != nil || img.Bounds().Dx() != size || img.Bounds().Dy() != size {
			t.Fatalf("missing %d px resource", size)
		}
		_, _, _, edge := img.At(0, 0).RGBA()
		r, g, b, a := img.At(size/2, size/2).RGBA()
		if edge != 0 || a != 0xffff || g <= r || g <= b || r > 0x3000 {
			t.Errorf("invalid icon at %d", size)
		}
	}
}
