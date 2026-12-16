package proxy

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"github.com/kylebegeman/conduit/internal/policy"
)

func testPreview(t testing.TB, transparent bool) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 512, 384))
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	if transparent {
		img.Pix[3] = 0
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return pngURL + base64.StdEncoding.EncodeToString(buf.Bytes()) + `"`
}

func TestCompressToolImages(t *testing.T) {
	url := testPreview(t, false)
	part := `{"type":"input_image","extra":` + url + `,"image_url":` + url + `,"detail":"high"}`
	prefix := `{"n":9007199254740993,"previous_response_id":"parent","input":[{"role":"user","content":[` + part + `]},`
	body := []byte(prefix + `{"type":"custom_tool_call_output","output":[{"type":"input_text","text":"keep me"},` + part + `]}, {"output":[` + part + `],"type":"function_call_output"}]}`)
	client := &policy.Client{CompressToolImages: true}
	out := compressToolImages(t.Context(), client, body)
	if !json.Valid(out) || !bytes.HasPrefix(out, []byte(prefix)) || bytes.Count(out, []byte(jpegURL)) != 2 || len(out) >= len(body) {
		t.Fatal("expected only the two tool previews to shrink")
	}
	start := bytes.Index(out, []byte(jpegURL))
	end := start + len(jpegURL) + bytes.IndexByte(out[start+len(jpegURL):], '"')
	data, err := base64.StdEncoding.DecodeString(string(out[start+len(jpegURL) : end]))
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil || img.Bounds() != image.Rect(0, 0, 512, 384) {
		t.Fatalf("wrong JPEG geometry or decode failure: %v", err)
	}
	if !bytes.Equal(bytes.ReplaceAll(out, out[start:end+1], []byte(url)), body) {
		t.Fatal("changed non-image bytes or encoded identical previews inconsistently")
	}
	if again := compressToolImages(t.Context(), client, out); &again[0] != &out[0] {
		t.Fatal("recompressed a replay")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if &compressToolImages(ctx, client, body)[0] != &body[0] || &compressToolImages(t.Context(), &policy.Client{}, body)[0] != &body[0] {
		t.Fatal("changed disabled or cancelled request")
	}
}

func TestPreviewPassThrough(t *testing.T) {
	url := testPreview(t, false)
	client := &policy.Client{CompressToolImages: true}
	for name, part := range map[string]string{
		"transparent": `"image_url":` + testPreview(t, true),
		"duplicate":   `"image_url":` + url + `,"image_url":` + url,
		"escaped":     `"image\u005furl":` + url,
		"malformed":   `"image_url":` + pngURL + strings.Repeat("!", minPreviewBytes+1) + `"`,
		"small":       `"image_url":"data:image/png;base64,AA=="`,
	} {
		t.Run(name, func(t *testing.T) {
			body := []byte(`{"input":[{"type":"function_call_output","output":[{"type":"input_image",` + part + `}]}]}`)
			if got := compressToolImages(t.Context(), client, body); &got[0] != &body[0] {
				t.Fatal("expected unchanged request")
			}
		})
	}
	remaining := 1
	if previewJPEG(t.Context(), []byte(url[len(pngURL):len(url)-1]), &remaining) != nil || remaining != 1 {
		t.Fatal("pixel budget exceeded")
	}
}
