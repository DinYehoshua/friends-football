package server

import "testing"

func TestValidateScreenshot(t *testing.T) {
	png := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, make([]byte, 64)...)
	jpeg := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, make([]byte, 64)...)
	webp := append([]byte("RIFF\x40\x00\x00\x00WEBPVP8 "), make([]byte, 64)...)
	for name, data := range map[string][]byte{"png": png, "jpeg": jpeg, "webp": webp} {
		mime, err := validateScreenshot(data)
		if err != nil || mime != "image/"+name {
			t.Errorf("%s: mime=%q err=%v", name, mime, err)
		}
	}
	if _, err := validateScreenshot([]byte("not an image at all")); err == nil {
		t.Error("text should be rejected")
	}
	if _, err := validateScreenshot(nil); err == nil {
		t.Error("empty should be rejected")
	}
	big := append(png, make([]byte, maxScreenshotBytes)...)
	if _, err := validateScreenshot(big); err == nil {
		t.Error("oversize should be rejected")
	}
}
