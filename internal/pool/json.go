package pool

import (
	"encoding/json"
	"strconv"
	"time"
	"unicode/utf8"
)

// AppendAvailabilityJSON appends the controller's pool-wide model availability as
// compact JSON matching encoding/json.Marshal(c.Availability(now)) byte-for-byte,
// avoiding intermediate []ModelAvailability/[]ModelAccountDecision heap allocations
// and reflection on the dashboard and /api/v1/availability hot paths.
func (c *Controller) AppendAvailabilityJSON(dst []byte, now time.Time) []byte {
	idx := c.availIdx.Load()
	if idx == nil {
		return append(dst, '[', ']')
	}
	return idx.appendAvailabilityJSON(dst, now)
}

func (idx *availabilityIndex) appendAvailabilityJSON(dst []byte, now time.Time) []byte {
	if idx == nil || len(idx.modelIDs) == 0 {
		return append(dst, '[', ']')
	}
	nowMs := now.UnixMilli()

	var stackAges [64]int64
	var ageVals []int64
	if len(idx.accounts) <= len(stackAges) {
		ageVals = stackAges[:len(idx.accounts)]
	} else {
		ageVals = make([]int64, len(idx.accounts))
	}
	for i := range idx.accounts {
		if idx.accounts[i].hasUsageAt {
			age := nowMs - idx.accounts[i].usageAtMs
			if age < 0 {
				age = 0
			}
			ageVals[i] = age
		}
	}

	var stackDecs [32]ModelAccountDecision
	var availByProv map[Provider][]string

	dst = append(dst, '[')
	for mi, id := range idx.modelIDs {
		if mi > 0 {
			dst = append(dst, ',')
		}
		prov := idx.modelProv[id]
		if prov == providerAmbiguous {
			dst = append(dst, `{"id":`...)
			dst = appendPoolJSONString(dst, id)
			dst = append(dst, `,"provider":"","state":"unknown","reasonCode":"provider-ambiguous","reason":"Model ID appears across multiple providers","eligibleCount":0,"creditCount":0,"nextResetAt":null,"accounts":[]}`...)
			continue
		}
		accts := idx.byProvider[prov]
		var decs []ModelAccountDecision
		if len(accts) <= len(stackDecs) {
			decs = stackDecs[:len(accts)]
		} else {
			decs = make([]ModelAccountDecision, len(accts))
		}

		var readyCount, creditCount, unknownCount int
		var primaryAccount string
		var earliestResetVal int64
		hasEarliestReset := false

		for i, p := range accts {
			var agePtr *int64
			if p.hasUsageAt {
				agePtr = &ageVals[p.idx]
			}
			dec := evaluatePreparedAccount(p, id, nowMs, agePtr)
			decs[i] = dec
			if dec.Eligible {
				if dec.CreditOnly {
					creditCount++
				} else {
					readyCount++
					if primaryAccount == "" {
						primaryAccount = p.acct.Name
					}
				}
			} else if dec.ReasonCode == "usage-reading-stale" || dec.ReasonCode == "usage-read-failed" || dec.ReasonCode == "route-unknown" {
				unknownCount++
			}
			if dec.ResetsAt != nil && *dec.ResetsAt > nowMs {
				if !hasEarliestReset || *dec.ResetsAt < earliestResetVal {
					earliestResetVal = *dec.ResetsAt
					hasEarliestReset = true
				}
			}
		}

		var state, reasonCode, reason string
		switch {
		case readyCount > 0:
			state = "available"
			reasonCode = "ready"
			if readyCount == 1 {
				reason = "1 ready account can serve this model"
			} else {
				reason = strconv.Itoa(readyCount) + " ready accounts can serve this model"
			}
		case creditCount > 0:
			state = "restricted"
			reasonCode = "credits"
			if creditCount == 1 {
				reason = "Only 1 credit-backed account can serve this model"
			} else {
				reason = "Only " + strconv.Itoa(creditCount) + " credit-backed accounts can serve this model"
			}
			if primaryAccount == "" {
				for i := range decs {
					if decs[i].Eligible {
						primaryAccount = decs[i].Account
						break
					}
				}
			}
		case unknownCount > 0:
			state = "unknown"
			reasonCode = "usage-reading-stale"
			reason = "Account readings are missing or stale"
		default:
			state = "unavailable"
			reasonCode = "allowance-exhausted"
			reason = "No account currently has allowance or permission for this model"
		}

		dst = append(dst, `{"id":`...)
		dst = appendPoolJSONString(dst, id)
		dst = append(dst, `,"provider":`...)
		dst = appendPoolJSONString(dst, string(prov))
		dst = append(dst, `,"state":`...)
		dst = appendPoolJSONString(dst, state)
		dst = append(dst, `,"reasonCode":`...)
		dst = appendPoolJSONString(dst, reasonCode)
		dst = append(dst, `,"reason":`...)
		dst = appendPoolJSONString(dst, reason)
		dst = append(dst, `,"eligibleCount":`...)
		dst = strconv.AppendInt(dst, int64(readyCount), 10)
		dst = append(dst, `,"creditCount":`...)
		dst = strconv.AppendInt(dst, int64(creditCount), 10)
		dst = append(dst, `,"nextResetAt":`...)
		if hasEarliestReset {
			dst = strconv.AppendInt(dst, earliestResetVal, 10)
		} else {
			dst = append(dst, "null"...)
		}
		if primaryAccount != "" {
			dst = append(dst, `,"primaryAccount":`...)
			dst = appendPoolJSONString(dst, primaryAccount)
		}
		if state != "available" {
			if availByProv == nil {
				availByProv = idx.availableModelsByProvider(nowMs)
			}
			alts := availByProv[prov]
			hasAlt := false
			for _, alt := range alts {
				if alt == id {
					continue
				}
				if !hasAlt {
					dst = append(dst, `,"alternatives":[`...)
					hasAlt = true
				} else {
					dst = append(dst, ',')
				}
				dst = appendPoolJSONString(dst, alt)
			}
			if hasAlt {
				dst = append(dst, ']')
			}
		}
		dst = append(dst, `,"accounts":[`...)
		for i := range decs {
			if i > 0 {
				dst = append(dst, ',')
			}
			d := &decs[i]
			dst = append(dst, `{"account":`...)
			dst = appendPoolJSONString(dst, d.Account)
			if d.DisplayName != "" {
				dst = append(dst, `,"displayName":`...)
				dst = appendPoolJSONString(dst, d.DisplayName)
			}
			dst = append(dst, `,"provider":`...)
			dst = appendPoolJSONString(dst, string(d.Provider))
			dst = append(dst, `,"state":`...)
			dst = appendPoolJSONString(dst, string(d.State))
			dst = append(dst, `,"priority":`...)
			dst = strconv.AppendInt(dst, int64(d.Priority), 10)
			dst = append(dst, `,"eligible":`...)
			if d.Eligible {
				dst = append(dst, "true"...)
			} else {
				dst = append(dst, "false"...)
			}
			if d.CreditOnly {
				dst = append(dst, `,"creditOnly":true`...)
			}
			dst = append(dst, `,"reasonCode":`...)
			dst = appendPoolJSONString(dst, d.ReasonCode)
			dst = append(dst, `,"explanation":`...)
			dst = appendPoolJSONString(dst, d.Explanation)
			dst = append(dst, `,"resetsAt":`...)
			if d.ResetsAt != nil {
				dst = strconv.AppendInt(dst, *d.ResetsAt, 10)
			} else {
				dst = append(dst, "null"...)
			}
			if d.ReadingAgeMs != nil {
				dst = append(dst, `,"readingAgeMs":`...)
				dst = strconv.AppendInt(dst, *d.ReadingAgeMs, 10)
			}
			dst = append(dst, '}')
		}
		dst = append(dst, "]}"...)
	}
	return append(dst, ']')
}

// availableModelsByProvider computes the sorted list of "available" model IDs
// per provider without allocating full ModelAccountDecision slices.
func (idx *availabilityIndex) availableModelsByProvider(nowMs int64) map[Provider][]string {
	out := make(map[Provider][]string, len(idx.byProvider))
	for _, id := range idx.modelIDs {
		prov := idx.modelProv[id]
		if prov == providerAmbiguous {
			continue
		}
		accts := idx.byProvider[prov]
		for _, p := range accts {
			dec := evaluatePreparedAccount(p, id, nowMs, nil)
			if dec.Eligible && !dec.CreditOnly {
				out[prov] = append(out[prov], id)
				break
			}
		}
	}
	return out
}

func appendPoolJSONString(dst []byte, s string) []byte {
	const hexDigits = "0123456789abcdef"
	base := len(dst)
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			if b >= 0x20 && b != '"' && b != '\\' && b != '<' && b != '>' && b != '&' {
				i++
				continue
			}
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			switch b {
			case '\\', '"':
				dst = append(dst, '\\', b)
			case '\b':
				dst = append(dst, '\\', 'b')
			case '\f':
				dst = append(dst, '\\', 'f')
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				dst = append(dst, '\\', 'u', '0', '0', hexDigits[b>>4], hexDigits[b&0x0f])
			}
			i++
			start = i
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			// Go 1.26 and 1.27 escape invalid UTF-8 differently. Let the
			// current encoder handle just this malformed string.
			quoted, _ := json.Marshal(s)
			return append(dst[:base], quoted...)
		}
		if r == '\u2028' || r == '\u2029' {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = append(dst, `\u202`...)
			dst = append(dst, hexDigits[r&0x0f])
			i += size
			start = i
			continue
		}
		i += size
	}
	if start < len(s) {
		dst = append(dst, s[start:]...)
	}
	dst = append(dst, '"')
	return dst
}
