package proxy

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"image/jpeg"
	"image/png"
	"sync"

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

type previewCandidate struct {
	start, end int
	jobIdx     int
}

type previewJob struct {
	data   []byte
	jpeg   []byte
	pixels int
}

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
	cands := collectPreviewCandidates(body)
	if len(cands) == 0 || ctx.Err() != nil {
		return body
	}

	// Deduplicate identical image payloads without hashing multi-MB buffers.
	jobs := make([]previewJob, 0, len(cands))
	buckets := make(map[[24]byte][]int, len(cands))
	for i := range cands {
		data := body[cands[i].start+len(pngURL) : cands[i].end-1]
		sig := previewFingerprint(data)
		idx := -1
		for _, j := range buckets[sig] {
			if len(jobs[j].data) == len(data) && bytes.Equal(jobs[j].data, data) {
				idx = j
				break
			}
		}
		if idx < 0 {
			idx = len(jobs)
			jobs = append(jobs, previewJob{data: data})
			buckets[sig] = append(buckets[sig], idx)
		}
		cands[i].jobIdx = idx
	}

	remaining := maxTurnPixels
	for k := 0; k < len(jobs) && ctx.Err() == nil; {
		// When remaining covers two full-sized previews, neither job can
		// exhaust the other's budget, so a pair can encode concurrently
		// without waiting on each other while holding previewSlots.
		if k+1 < len(jobs) && remaining >= 2*maxPreviewPixels {
			var wg sync.WaitGroup
			wg.Add(1)
			go func(job *previewJob) {
				defer wg.Done()
				job.jpeg, job.pixels = previewJPEGWithLimit(ctx, job.data, maxPreviewPixels)
			}(&jobs[k+1])
			jobs[k].jpeg, jobs[k].pixels = previewJPEGWithLimit(ctx, jobs[k].data, maxPreviewPixels)
			wg.Wait()
			remaining -= jobs[k].pixels + jobs[k+1].pixels
			k += 2
			continue
		}
		jobs[k].jpeg = previewJPEG(ctx, jobs[k].data, &remaining)
		k++
	}

	if ctx.Err() != nil {
		return body
	}
	var edits []previewEdit
	size := len(body)
	for _, c := range cands {
		compressed := jobs[c.jobIdx].jpeg
		if len(compressed) == 0 {
			continue
		}
		edits = append(edits, previewEdit{c.start, c.end, compressed})
		size -= (c.end - c.start) - (len(jpegURL) + base64.StdEncoding.EncodedLen(len(compressed)) + 1)
	}
	if len(edits) == 0 {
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

func previewFingerprint(data []byte) [24]byte {
	var sig [24]byte
	binary.LittleEndian.PutUint64(sig[0:8], uint64(len(data)))
	if len(data) >= 16 {
		copy(sig[8:16], data[:8])
		copy(sig[16:24], data[len(data)-8:])
	} else {
		copy(sig[8:], data)
	}
	return sig
}

// collectPreviewCandidates validates the request object and locates eligible
// tool-output PNG image_url spans in a single pass over body. Ambiguous or
// escaped field names on an object cause only that object (or the whole
// request if top-level) to be treated as opaque.
func collectPreviewCandidates(body []byte) []previewCandidate {
	var cands []previewCandidate
	var seenType, seenInput, dup bool
	ok, _, _ := jsonscan.WalkObjectWithValue(body, func(key []byte, pos int) (start, end int, vOk, vDeep, handled bool) {
		if string(key) != "input" || seenInput || pos >= len(body) || body[pos] != '[' {
			return 0, 0, false, false, false
		}
		end, vOk, vDeep = scanInputArray(body, pos, &cands)
		return pos, end, vOk, vDeep, true
	}, func(key []byte, _, _ int) {
		switch string(key) {
		case "type":
			dup = dup || seenType
			seenType = true
		case "input":
			dup = dup || seenInput
			seenInput = true
		}
	})
	if !ok || dup {
		return nil
	}
	return cands
}

func scanInputArray(b []byte, pos int, cands *[]previewCandidate) (end int, ok, deep bool) {
	n := len(b)
	i := jsonscan.SkipSpace(b, pos+1)
	if i >= n {
		return 0, false, false
	}
	if b[i] == ']' {
		return i + 1, true, false
	}
	for {
		if i >= n {
			return 0, false, false
		}
		var vEnd int
		var vOk, vDeep bool
		if b[i] == '{' {
			vEnd, vOk, vDeep = scanInputItem(b, i, 2, cands)
		} else {
			_, vEnd, vOk, vDeep = jsonscan.Value(b, i, 2)
		}
		if !vOk {
			return 0, false, vDeep
		}
		i = jsonscan.SkipSpace(b, vEnd)
		if i >= n {
			return 0, false, false
		}
		if b[i] == ',' {
			i = jsonscan.SkipSpace(b, i+1)
			continue
		}
		if b[i] == ']' {
			return i + 1, true, false
		}
		return 0, false, false
	}
}

func scanInputItem(b []byte, pos, depth int, cands *[]previewCandidate) (end int, ok, deep bool) {
	mark := len(*cands)
	var kind []byte
	var seenOutput, dup bool
	end, ok, fb := jsonscan.WalkObjectAt(b, pos, depth, func(key []byte, vPos int) (start, vEnd int, vOk, vDeep, handled bool) {
		if string(key) != "output" || seenOutput || vPos >= len(b) || b[vPos] != '[' {
			return 0, 0, false, false, false
		}
		vEnd, vOk, vDeep = scanOutputArray(b, vPos, depth+1, cands)
		return vPos, vEnd, vOk, vDeep, true
	}, func(key []byte, start, end int) {
		switch string(key) {
		case "type":
			dup = dup || kind != nil
			kind = b[start:end]
		case "output":
			dup = dup || seenOutput
			seenOutput = true
		}
	})
	if fb {
		// Escaped key or deep nesting inside this item: skip replacing it
		// while still validating the JSON span for the enclosing document.
		*cands = (*cands)[:mark]
		_, vEnd, vOk, vDeep := jsonscan.Value(b, pos, depth)
		return vEnd, vOk, vDeep
	}
	if !ok {
		*cands = (*cands)[:mark]
		return 0, false, false
	}
	if dup || (!bytes.Equal(kind, []byte(`"function_call_output"`)) && !bytes.Equal(kind, []byte(`"custom_tool_call_output"`))) {
		*cands = (*cands)[:mark]
	}
	return end, true, false
}

func scanOutputArray(b []byte, pos, depth int, cands *[]previewCandidate) (end int, ok, deep bool) {
	n := len(b)
	i := jsonscan.SkipSpace(b, pos+1)
	if i >= n {
		return 0, false, false
	}
	if b[i] == ']' {
		return i + 1, true, false
	}
	for {
		if i >= n {
			return 0, false, false
		}
		var vEnd int
		var vOk, vDeep bool
		if b[i] == '{' {
			vEnd, vOk, vDeep = scanOutputPart(b, i, depth+1, cands)
		} else {
			_, vEnd, vOk, vDeep = jsonscan.Value(b, i, depth+1)
		}
		if !vOk {
			return 0, false, vDeep
		}
		i = jsonscan.SkipSpace(b, vEnd)
		if i >= n {
			return 0, false, false
		}
		if b[i] == ',' {
			i = jsonscan.SkipSpace(b, i+1)
			continue
		}
		if b[i] == ']' {
			return i + 1, true, false
		}
		return 0, false, false
	}
}

func scanOutputPart(b []byte, pos, depth int, cands *[]previewCandidate) (end int, ok, deep bool) {
	var kind []byte
	var urlStart, urlEnd int
	var seenURL, dup bool
	end, ok, fb := jsonscan.WalkObjectAt(b, pos, depth, nil, func(key []byte, start, end int) {
		switch string(key) {
		case "type":
			dup = dup || kind != nil
			kind = b[start:end]
		case "image_url":
			dup = dup || seenURL
			seenURL = true
			urlStart, urlEnd = start, end
		}
	})
	if fb {
		_, vEnd, vOk, vDeep := jsonscan.Value(b, pos, depth)
		return vEnd, vOk, vDeep
	}
	if !ok {
		return 0, false, false
	}
	if !dup && seenURL && bytes.Equal(kind, []byte(`"input_image"`)) {
		url := b[urlStart:urlEnd]
		if bytes.HasPrefix(url, []byte(pngURL)) && len(url) > len(pngURL)+1 {
			dataLen := len(url) - len(pngURL) - 1
			if dataLen > minPreviewBytes && dataLen <= 16<<20 {
				*cands = append(*cands, previewCandidate{start: urlStart, end: urlEnd})
			}
		}
	}
	return end, true, false
}

// hasAPNGChunk walks PNG chunk headers before IDAT to detect APNG animations
// without scanning multi-MB compressed pixel payloads.
func hasAPNGChunk(raw []byte) bool {
	if len(raw) < 8 || string(raw[:8]) != "\x89PNG\r\n\x1a\n" {
		return false
	}
	for pos := 8; pos+12 <= len(raw); {
		chunkLen := uint64(binary.BigEndian.Uint32(raw[pos : pos+4]))
		chunkType := raw[pos+4 : pos+8]
		if string(chunkType) == "acTL" {
			return true
		}
		if string(chunkType) == "IDAT" || string(chunkType) == "IEND" {
			return false
		}
		if chunkLen > uint64(len(raw)-pos-12) {
			return false
		}
		pos += 12 + int(chunkLen)
	}
	return false
}

func previewJPEG(ctx context.Context, data []byte, remaining *int) []byte {
	out, pixels := previewJPEGWithLimit(ctx, data, min(maxPreviewPixels, *remaining))
	*remaining -= pixels
	return out
}

func previewJPEGWithLimit(ctx context.Context, data []byte, pixelLimit int) ([]byte, int) {
	select {
	case previewSlots <- struct{}{}:
		defer func() { <-previewSlots }()
	case <-ctx.Done():
		return nil, 0
	}
	raw, err := base64.StdEncoding.AppendDecode(nil, data)
	if err != nil || hasAPNGChunk(raw) {
		return nil, 0
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > pixelLimit {
		return nil, 0
	}
	pixels := cfg.Width * cfg.Height
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil || ctx.Err() != nil {
		return nil, pixels
	}
	if opaque, ok := img.(interface{ Opaque() bool }); !ok || !opaque.Opaque() {
		return nil, pixels
	}
	var buf bytes.Buffer
	buf.Grow(min(len(raw)/4, 256<<10))
	if jpeg.Encode(&buf, img, &jpeg.Options{Quality: 82}) != nil || buf.Len() >= len(raw)*9/10 {
		return nil, pixels
	}
	return buf.Bytes(), pixels
}
