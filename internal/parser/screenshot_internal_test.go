package parser

import (
	"strings"
	"testing"

	"github.com/google/generative-ai-go/genai"
)

func TestBuildScreenshotParts(t *testing.T) {
	shots := []Screenshot{
		{MIMEType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}},
		{MIMEType: "image/jpeg", Data: []byte{0xFF, 0xD8, 0xFF}},
	}
	parts := buildScreenshotParts(shots)
	if len(parts) != 3 {
		t.Fatalf("parts = %d, want prompt + 2 images", len(parts))
	}
	prompt, ok := parts[0].(genai.Text)
	if !ok || !strings.Contains(string(prompt), "SCREENSHOTS") ||
		!strings.Contains(string(prompt), "running") {
		t.Errorf("first part should be the screenshot prompt, got %T", parts[0])
	}
	for i, shot := range shots {
		blob, ok := parts[i+1].(genai.Blob)
		if !ok || blob.MIMEType != shot.MIMEType || string(blob.Data) != string(shot.Data) {
			t.Errorf("part %d = %+v, want blob %s", i+1, parts[i+1], shot.MIMEType)
		}
	}
}
