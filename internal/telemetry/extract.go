package telemetry

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// ExtractUsageAndServiceTier extracts numeric token usage counters (into dst, if non-nil)
// and/or normalized OpenAI service_tier metadata in a single zero-copy scan of raw JSON.
// Message content is never copied or retained.
func ExtractUsageAndServiceTier(raw []byte, dst *TokenUsage, wantTier bool) string {
	hasUsage := dst != nil
	if len(raw) == 0 || (!hasUsage && !wantTier) {
		return ""
	}

	var topUsage, topGemini, topTier, respObj, msgObj []byte
	ok, fallback := walkJSONObject(raw, func(key, val []byte) {
		switch string(key) {
		case "usage":
			if hasUsage {
				topUsage = val
			}
		case "usageMetadata":
			if hasUsage {
				topGemini = val
			}
		case "service_tier":
			if wantTier {
				topTier = val
			}
		case "response":
			respObj = val
		case "message":
			if hasUsage {
				msgObj = val
			}
		}
	})
	if fallback {
		return extractUsageAndTierFallback(raw, dst, hasUsage, wantTier)
	}
	if !ok {
		return ""
	}

	var respUsage, respTier, msgUsage []byte
	if len(respObj) > 0 && respObj[0] == '{' {
		rok, rfb := walkJSONObject(respObj, func(key, val []byte) {
			switch string(key) {
			case "usage":
				if hasUsage {
					respUsage = val
				}
			case "service_tier":
				if wantTier {
					respTier = val
				}
			}
		})
		if rfb {
			return extractUsageAndTierFallback(raw, dst, hasUsage, wantTier)
		}
		if !rok {
			return ""
		}
	}
	if len(msgObj) > 0 && msgObj[0] == '{' && hasUsage {
		mok, mfb := walkJSONObject(msgObj, func(key, val []byte) {
			if string(key) == "usage" {
				msgUsage = val
			}
		})
		if mfb {
			return extractUsageAndTierFallback(raw, dst, hasUsage, wantTier)
		}
		if !mok {
			return ""
		}
	}

	var tier string
	if wantTier {
		if len(topTier) > 0 {
			tier = parseTierJSONValue(topTier)
		}
		if tier == "" && len(respTier) > 0 {
			tier = parseTierJSONValue(respTier)
		}
	}

	if hasUsage && (len(topUsage) > 0 || len(respUsage) > 0 || len(msgUsage) > 0 || len(topGemini) > 0) {
		tmp := *dst
		if len(topUsage) > 0 && !parseUsageObject(topUsage, &tmp) {
			return extractUsageAndTierFallback(raw, dst, hasUsage, wantTier)
		}
		if len(respUsage) > 0 && !parseUsageObject(respUsage, &tmp) {
			return extractUsageAndTierFallback(raw, dst, hasUsage, wantTier)
		}
		if len(msgUsage) > 0 && !parseUsageObject(msgUsage, &tmp) {
			return extractUsageAndTierFallback(raw, dst, hasUsage, wantTier)
		}
		if len(topGemini) > 0 && !parseGeminiUsageObject(topGemini, &tmp) {
			return extractUsageAndTierFallback(raw, dst, hasUsage, wantTier)
		}
		*dst = tmp
	}
	return tier
}

func extractUsageAndTierFallback(raw []byte, dst *TokenUsage, wantUsage, wantTier bool) string {
	var env struct {
		Usage       *usageShape `json:"usage"`
		ServiceTier string      `json:"service_tier"`
		Response    *struct {
			Usage       *usageShape `json:"usage"`
			ServiceTier string      `json:"service_tier"`
		} `json:"response"`
		Message *struct {
			Usage *usageShape `json:"usage"`
		} `json:"message"`
		UsageMetadata *geminiUsageShape `json:"usageMetadata"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return ""
	}
	if wantUsage && dst != nil {
		applyUsageShape(env.Usage, dst)
		if env.Response != nil {
			applyUsageShape(env.Response.Usage, dst)
		}
		if env.Message != nil {
			applyUsageShape(env.Message.Usage, dst)
		}
		applyGeminiUsageShape(env.UsageMetadata, dst)
	}
	if wantTier {
		if t := normalizeTier(env.ServiceTier); t != "" {
			return t
		}
		if env.Response != nil {
			return normalizeTier(env.Response.ServiceTier)
		}
	}
	return ""
}

func parseTierJSONValue(raw []byte) string {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return ""
	}
	inner := raw[1 : len(raw)-1]
	if bytes.IndexByte(inner, '\\') >= 0 {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return ""
		}
		return normalizeTier(s)
	}
	return normalizeTierBytes(inner)
}

func normalizeTierBytes(raw []byte) string {
	b := bytes.TrimSpace(raw)
	switch len(b) {
	case 4:
		if eqASCIIFold(b, "flex") {
			return "flex"
		}
		if eqASCIIFold(b, "auto") {
			return "auto"
		}
	case 5:
		if eqASCIIFold(b, "scale") {
			return "scale"
		}
	case 7:
		if eqASCIIFold(b, "default") {
			return "default"
		}
	case 8:
		if eqASCIIFold(b, "priority") {
			return "priority"
		}
	case 9:
		if eqASCIIFold(b, "ultrafast") {
			return "ultrafast"
		}
	}
	return ""
}

func eqASCIIFold(b []byte, lower string) bool {
	if len(b) != len(lower) {
		return false
	}
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}

func parseUsageObject(raw []byte, dst *TokenUsage) bool {
	if bytes.Equal(raw, []byte("null")) {
		return true
	}
	if len(raw) == 0 || raw[0] != '{' {
		return false
	}
	var (
		inTok, hasIn               int64
		promptTok, hasPrompt       int64
		outTok, hasOut             int64
		compTok, hasComp           int64
		cacheRead, hasCacheRead    int64
		cacheWrite, hasCacheWrite  int64
		inDetails, promptDetails   []byte
		parseErr                   bool
	)
	hasIn, hasPrompt, hasOut, hasComp, hasCacheRead, hasCacheWrite = -1, -1, -1, -1, -1, -1

	ok, fb := walkJSONObject(raw, func(key, val []byte) {
		if parseErr {
			return
		}
		switch string(key) {
		case "input_tokens":
			v, valid, isNull := parseJSONInt64(val)
			if !valid {
				parseErr = true
			} else if !isNull {
				inTok, hasIn = v, 1
			}
		case "prompt_tokens":
			v, valid, isNull := parseJSONInt64(val)
			if !valid {
				parseErr = true
			} else if !isNull {
				promptTok, hasPrompt = v, 1
			}
		case "output_tokens":
			v, valid, isNull := parseJSONInt64(val)
			if !valid {
				parseErr = true
			} else if !isNull {
				outTok, hasOut = v, 1
			}
		case "completion_tokens":
			v, valid, isNull := parseJSONInt64(val)
			if !valid {
				parseErr = true
			} else if !isNull {
				compTok, hasComp = v, 1
			}
		case "cache_read_input_tokens":
			v, valid, isNull := parseJSONInt64(val)
			if !valid {
				parseErr = true
			} else if !isNull {
				cacheRead, hasCacheRead = v, 1
			}
		case "cache_creation_input_tokens":
			v, valid, isNull := parseJSONInt64(val)
			if !valid {
				parseErr = true
			} else if !isNull {
				cacheWrite, hasCacheWrite = v, 1
			}
		case "input_tokens_details":
			inDetails = val
		case "prompt_tokens_details":
			promptDetails = val
		}
	})
	if fb || !ok || parseErr {
		return false
	}

	if hasIn == 1 && inTok >= 0 {
		v := inTok
		dst.InputTokens = &v
	} else if hasPrompt == 1 && promptTok >= 0 {
		v := promptTok
		dst.InputTokens = &v
	}
	if hasOut == 1 && outTok >= 0 {
		v := outTok
		dst.OutputTokens = &v
	} else if hasComp == 1 && compTok >= 0 {
		v := compTok
		dst.OutputTokens = &v
	}
	if hasCacheRead == 1 && cacheRead >= 0 {
		v := cacheRead
		dst.CacheReadTokens = &v
	} else if cVal, cFound, cValid := parseCachedTokensDetails(inDetails); !cValid {
		return false
	} else if cFound && cVal >= 0 {
		v := cVal
		dst.CacheReadTokens = &v
	} else if cVal, cFound, cValid := parseCachedTokensDetails(promptDetails); !cValid {
		return false
	} else if cFound && cVal >= 0 {
		v := cVal
		dst.CacheReadTokens = &v
	}
	if hasCacheWrite == 1 && cacheWrite >= 0 {
		v := cacheWrite
		dst.CacheWriteTokens = &v
	}
	return true
}

func parseCachedTokensDetails(raw []byte) (val int64, found bool, valid bool) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return 0, false, true
	}
	if raw[0] != '{' {
		return 0, false, false
	}
	var parseErr bool
	ok, fb := walkJSONObject(raw, func(key, v []byte) {
		if parseErr || string(key) != "cached_tokens" {
			return
		}
		n, okInt, isNull := parseJSONInt64(v)
		if !okInt {
			parseErr = true
			return
		}
		if !isNull {
			val = n
			found = true
		}
	})
	if fb || !ok || parseErr {
		return 0, false, false
	}
	return val, found, true
}

func parseGeminiUsageObject(raw []byte, dst *TokenUsage) bool {
	if bytes.Equal(raw, []byte("null")) {
		return true
	}
	if len(raw) == 0 || raw[0] != '{' {
		return false
	}
	var parseErr bool
	var prompt, cand, cached int64
	var hasPrompt, hasCand, hasCached bool
	ok, fb := walkJSONObject(raw, func(key, val []byte) {
		if parseErr {
			return
		}
		switch string(key) {
		case "promptTokenCount":
			v, valid, isNull := parseJSONInt64(val)
			if !valid {
				parseErr = true
			} else if !isNull {
				prompt, hasPrompt = v, true
			}
		case "candidatesTokenCount":
			v, valid, isNull := parseJSONInt64(val)
			if !valid {
				parseErr = true
			} else if !isNull {
				cand, hasCand = v, true
			}
		case "cachedContentTokenCount":
			v, valid, isNull := parseJSONInt64(val)
			if !valid {
				parseErr = true
			} else if !isNull {
				cached, hasCached = v, true
			}
		}
	})
	if fb || !ok || parseErr {
		return false
	}
	if hasPrompt && prompt >= 0 {
		v := prompt
		dst.InputTokens = &v
	}
	if hasCand && cand >= 0 {
		v := cand
		dst.OutputTokens = &v
	}
	if hasCached && cached >= 0 {
		v := cached
		dst.CacheReadTokens = &v
	}
	return true
}

func parseJSONInt64(raw []byte) (val int64, valid bool, isNull bool) {
	if len(raw) == 0 {
		return 0, false, false
	}
	if bytes.Equal(raw, []byte("null")) {
		return 0, true, true
	}
	// Fast integer path (handles 99.99% of token counts with 0 allocs).
	neg := false
	i := 0
	if raw[0] == '-' {
		neg = true
		i = 1
	}
	if i >= len(raw) {
		return 0, false, false
	}
	var acc uint64
	for ; i < len(raw); i++ {
		c := raw[i]
		if c < '0' || c > '9' {
			// Fall back to strconv for edge cases or let caller reject non-ints.
			v, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
			if err != nil {
				return 0, false, false
			}
			return v, true, false
		}
		d := uint64(c - '0')
		if acc > (1<<63-1-d)/10 {
			v, err := strconv.ParseInt(string(raw), 10, 64)
			if err != nil {
				return 0, false, false
			}
			return v, true, false
		}
		acc = acc*10 + d
	}
	if neg {
		return -int64(acc), true, false
	}
	return int64(acc), true, false
}

func skipJSONWS(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

// scanJSONString advances past a JSON string starting at b[i] == '"', using SIMD
// bytes.IndexByte to skip large string bodies without allocations.
func scanJSONString(b []byte, i int) (int, bool) {
	i++ // skip opening '"'
	for i < len(b) {
		off := bytes.IndexByte(b[i:], '"')
		if off < 0 {
			return 0, false
		}
		pos := i + off
		// Check whether this quote is escaped by counting preceding backslashes.
		bs := 0
		for j := pos - 1; j >= i && b[j] == '\\'; j-- {
			bs++
		}
		if bs&1 == 0 {
			return pos + 1, true
		}
		i = pos + 1
	}
	return 0, false
}

func scanJSONValue(b []byte, i int) (int, int, bool) {
	i = skipJSONWS(b, i)
	if i >= len(b) {
		return 0, 0, false
	}
	start := i
	switch b[i] {
	case '"':
		end, ok := scanJSONString(b, i)
		return start, end, ok
	case '{', '[':
		depth := 1
		i++
		for i < len(b) && depth > 0 {
			switch b[i] {
			case '"':
				end, ok := scanJSONString(b, i)
				if !ok {
					return 0, 0, false
				}
				i = end
			case '{', '[':
				depth++
				i++
			case '}', ']':
				depth--
				i++
			default:
				i++
			}
		}
		if depth != 0 {
			return 0, 0, false
		}
		return start, i, true
	default:
		for i < len(b) {
			switch b[i] {
			case ',', '}', ']', ' ', '\t', '\r', '\n':
				if i == start {
					return 0, 0, false
				}
				return start, i, true
			default:
				i++
			}
		}
		return start, i, i > start
	}
}

// walkJSONObject iterates top-level key/value slices of a JSON object without decoding
// nested payloads. Returns (ok, needFallback); needFallback is true if an escaped key is seen.
func walkJSONObject(b []byte, fn func(key, val []byte)) (ok, needFallback bool) {
	i := skipJSONWS(b, 0)
	if i >= len(b) || b[i] != '{' {
		return false, false
	}
	i = skipJSONWS(b, i+1)
	if i >= len(b) {
		return false, false
	}
	if b[i] == '}' {
		i = skipJSONWS(b, i+1)
		return i == len(b), false
	}
	for {
		if i >= len(b) || b[i] != '"' {
			return false, false
		}
		keyEnd, kOk := scanJSONString(b, i)
		if !kOk {
			return false, false
		}
		key := b[i+1 : keyEnd-1]
		if bytes.IndexByte(key, '\\') >= 0 {
			return false, true
		}
		i = skipJSONWS(b, keyEnd)
		if i >= len(b) || b[i] != ':' {
			return false, false
		}
		valStart, valEnd, vOk := scanJSONValue(b, i+1)
		if !vOk {
			return false, false
		}
		fn(key, b[valStart:valEnd])
		i = skipJSONWS(b, valEnd)
		if i >= len(b) {
			return false, false
		}
		switch b[i] {
		case ',':
			i = skipJSONWS(b, i+1)
		case '}':
			i = skipJSONWS(b, i+1)
			return i == len(b), false
		default:
			return false, false
		}
	}
}
