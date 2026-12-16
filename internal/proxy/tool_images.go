package proxy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"image/jpeg"
	"image/png"

	"github.com/kylebegeman/conduit/internal/jsonscan"
	"github.com/kylebegeman/conduit/internal/policy"
)

const (
	pngURL           = `"data:image/png;base64,`
	jpegURL          = `"data:image/jpeg;base64,`
	minPreviewBytes  = 512 << 10
	maxPreviewPixels = 4096 * 2160
	maxTurnPixels    = 96 << 20
)

// Bound decoded memory and CPU across concurrent clients. Never keep pixels or
// encoded previews beyond the request and its existing replay history.
var previewSlots = make(chan struct{}, 2)

type previewEdit struct {
	start, end int
	jpeg       []byte
}

// Only replace inline tool images. In particular, never serialize the rest of
// the prompt through interface{} or modify user images, text or opaque fields.
func compressToolImages(ctx context.Context, client *policy.Client, body []byte) []byte {
	if client == nil || !client.CompressToolImages || len(body) <= minPreviewBytes ||
		!bytes.Contains(body, []byte(pngURL)) || ctx.Err() != nil {
		return body
	}
	_, input, inputOffset := imageFields(body, "input")
	if input == nil {
		return body
	}
	var edits []previewEdit
	size, remaining := len(body), maxTurnPixels
	seen := make(map[[sha256.Size]byte][]byte)
	walkPreviewArray(input, inputOffset, func(item []byte, offset int) {
		kind, output, outputOffset := imageFields(item, "output")
		if !bytes.Equal(kind, []byte(`"function_call_output"`)) && !bytes.Equal(kind, []byte(`"custom_tool_call_output"`)) {
			return
		}
		walkPreviewArray(output, offset+outputOffset, func(part []byte, partOffset int) {
			kind, url, urlOffset := imageFields(part, "image_url")
			if !bytes.Equal(kind, []byte(`"input_image"`)) || !bytes.HasPrefix(url, []byte(pngURL)) || ctx.Err() != nil {
				return
			}
			data := url[len(pngURL) : len(url)-1]
			if len(data) <= minPreviewBytes || len(data) > 16<<20 {
				return
			}
			key := sha256.Sum256(data)
			compressed, ok := seen[key]
			if !ok {
				compressed = previewJPEG(ctx, data, &remaining)
				seen[key] = compressed
			}
			if len(compressed) == 0 {
				return
			}
			start := partOffset + urlOffset
			edits = append(edits, previewEdit{start, start + len(url), compressed})
			size -= len(url) - (len(jpegURL) + base64.StdEncoding.EncodedLen(len(compressed)) + 1)
		})
	})
	if len(edits) == 0 || ctx.Err() != nil {
		return body
	}
	out := make([]byte, 0, size)
	at := 0
	for _, edit := range edits {
		out = append(out, body[at:edit.start]...)
		out = append(out, jpegURL...)
		out = base64.StdEncoding.AppendEncode(out, edit.jpeg)
		out = append(out, '"')
		at = edit.end
	}
	return append(out, body[at:]...)
}

// Treat ambiguous or escaped field names as opaque. Only walk arrays whose
// containing object has already been validated by WalkObject.
func imageFields(obj []byte, field string) (kind, value []byte, offset int) {
	var duplicate bool
	ok, _, _ := jsonscan.WalkObject(obj, func(key []byte, start, end int) {
		switch string(key) {
		case "type":
			duplicate = duplicate || kind != nil
			kind = obj[start:end]
		case field:
			duplicate = duplicate || value != nil
			value, offset = obj[start:end], start
		}
	})
	if !ok || duplicate {
		return nil, nil, 0
	}
	return kind, value, offset
}

func walkPreviewArray(array []byte, offset int, visit func([]byte, int)) {
	if len(array) < minPreviewBytes || array[0] != '[' {
		return
	}
	for i := 1; i < len(array)-1; {
		start, end, ok, _ := jsonscan.Value(array, i, 1)
		if !ok {
			return
		}
		if end-start > minPreviewBytes && array[start] == '{' {
			visit(array[start:end], offset+start)
		}
		i = jsonscan.SkipSpace(array, end) + 1
	}
}

func previewJPEG(ctx context.Context, data []byte, remaining *int) []byte {
	select {
	case previewSlots <- struct{}{}:
		defer func() { <-previewSlots }()
	case <-ctx.Done():
		return nil
	}
	raw, err := base64.StdEncoding.AppendDecode(nil, data)
	if err != nil || bytes.Contains(raw, []byte("acTL")) {
		return nil
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > min(maxPreviewPixels, *remaining) {
		return nil
	}
	*remaining -= cfg.Width * cfg.Height
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil || ctx.Err() != nil {
		return nil
	}
	if opaque, ok := img.(interface{ Opaque() bool }); !ok || !opaque.Opaque() {
		return nil
	}
	var buf bytes.Buffer
	if jpeg.Encode(&buf, img, &jpeg.Options{Quality: 82}) != nil || buf.Len() >= len(raw)*9/10 {
		return nil
	}
	return buf.Bytes()
}
