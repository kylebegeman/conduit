package pool

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"time"
	"unicode/utf8"
)

// AppendAvailabilityJSON appends the controller's pool-wide model availability as
// compact JSON matching encoding/json.Marshal(c.Availability(now)) byte-for-byte,
// avoiding intermediate []ModelAvailability/[]ModelAccountDecision heap allocations
// and reflection on the dashboard and /api/v1/availability hot paths.
func (c *Controller) AppendAvailabilityJSON(dst []byte, now time.Time) []byte {
	idx := c.indexAt(now)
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
			} else if dec.unconfirmed() {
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

// AppendHistoryJSON appends recorded usage history for account (or all accounts
// when empty) within the last hours (1..168) as compact JSON matching
// encoding/json.Marshal(c.History(account, hours)) byte-for-byte, without
// allocating an intermediate []HistoryPoint copy or reflection overhead.
func (c *Controller) AppendHistoryJSON(dst []byte, account string, hours int) []byte {
	if hours < 1 {
		hours = 24
	}
	if hours > 168 {
		hours = 168
	}
	cutoff := c.nowFn().Add(-time.Duration(hours) * time.Hour).UnixMilli()
	c.mu.Lock()
	defer c.mu.Unlock()
	dst = append(dst, '[')
	if c.histCount == 0 {
		return append(dst, ']')
	}
	bufLen := len(c.histBuf)
	var s1, s2 []HistoryPoint
	if c.histSorted {
		start := sort.Search(c.histCount, func(i int) bool {
			idx := c.histHead + i
			if idx >= bufLen {
				idx -= bufLen
			}
			return c.histBuf[idx].At >= cutoff
		})
		if start == c.histCount {
			return append(dst, ']')
		}
		rem := c.histCount - start
		p := c.histHead + start
		if p >= bufLen {
			p -= bufLen
		}
		first := rem
		if p+first > bufLen {
			first = bufLen - p
		}
		s1 = c.histBuf[p : p+first]
		if rem > first {
			s2 = c.histBuf[:rem-first]
		}
	} else {
		first := c.histCount
		if c.histHead+first > bufLen {
			first = bufLen - c.histHead
		}
		s1 = c.histBuf[c.histHead : c.histHead+first]
		if c.histCount > first {
			s2 = c.histBuf[:c.histCount-first]
		}
	}

	wrote := false
	appendSlice := func(pts []HistoryPoint) {
		for i := range pts {
			p := &pts[i]
			if !c.histSorted && p.At < cutoff {
				continue
			}
			if account != "" && p.Account != account {
				continue
			}
			if wrote {
				dst = append(dst, ',')
			}
			wrote = true
			dst = appendHistoryPointJSON(dst, p)
		}
	}
	appendSlice(s1)
	if len(s2) > 0 {
		appendSlice(s2)
	}
	return append(dst, ']')
}

func appendHistoryPointJSON(dst []byte, p *HistoryPoint) []byte {
	dst = append(dst, `{"account":`...)
	dst = appendPoolJSONString(dst, p.Account)
	dst = append(dst, `,"provider":`...)
	dst = appendPoolJSONString(dst, string(p.Provider))
	dst = append(dst, `,"at":`...)
	dst = strconv.AppendInt(dst, p.At, 10)
	if p.SessionUsed != nil {
		dst = append(dst, `,"sessionUsed":`...)
		dst = appendPoolJSONFloat(dst, *p.SessionUsed)
	}
	if p.SessionRst != nil {
		dst = append(dst, `,"sessionResetsAt":`...)
		dst = strconv.AppendInt(dst, *p.SessionRst, 10)
	}
	if p.WeeklyUsed != nil {
		dst = append(dst, `,"weeklyUsed":`...)
		dst = appendPoolJSONFloat(dst, *p.WeeklyUsed)
	}
	if p.WeeklyRst != nil {
		dst = append(dst, `,"weeklyResetsAt":`...)
		dst = strconv.AppendInt(dst, *p.WeeklyRst, 10)
	}
	if p.CreditBal != nil {
		dst = append(dst, `,"creditBalance":`...)
		dst = appendPoolJSONFloat(dst, *p.CreditBal)
	}
	if len(p.Scoped) > 0 {
		dst = append(dst, `,"scoped":[`...)
		for i := range p.Scoped {
			if i > 0 {
				dst = append(dst, ',')
			}
			s := &p.Scoped[i]
			dst = append(dst, `{"model":`...)
			dst = appendPoolJSONString(dst, s.Model)
			dst = append(dst, `,"usedPercent":`...)
			dst = appendPoolJSONFloat(dst, s.UsedPercent)
			dst = append(dst, `,"resetsAt":`...)
			if s.ResetsAt != nil {
				dst = strconv.AppendInt(dst, *s.ResetsAt, 10)
			} else {
				dst = append(dst, "null"...)
			}
			dst = append(dst, '}')
		}
		dst = append(dst, ']')
	}
	if len(p.Windows) > 0 {
		dst = append(dst, `,"windows":[`...)
		for i := range p.Windows {
			if i > 0 {
				dst = append(dst, ',')
			}
			w := &p.Windows[i]
			dst = append(dst, `{"id":`...)
			dst = appendPoolJSONString(dst, w.ID)
			dst = append(dst, `,"label":`...)
			dst = appendPoolJSONString(dst, w.Label)
			dst = append(dst, `,"kind":`...)
			dst = appendPoolJSONString(dst, w.Kind)
			if w.StartsAt != nil {
				dst = append(dst, `,"startsAt":`...)
				dst = strconv.AppendInt(dst, *w.StartsAt, 10)
			}
			dst = append(dst, `,"usedPercent":`...)
			dst = appendPoolJSONFloat(dst, w.UsedPercent)
			dst = append(dst, `,"resetsAt":`...)
			if w.ResetsAt != nil {
				dst = strconv.AppendInt(dst, *w.ResetsAt, 10)
			} else {
				dst = append(dst, "null"...)
			}
			dst = append(dst, '}')
		}
		dst = append(dst, ']')
	}
	return append(dst, '}')
}

func appendPoolJSONFloat(dst []byte, f float64) []byte {
	abs := math.Abs(f)
	if abs == 0 || (abs >= 1e-6 && abs < 1e21) {
		return strconv.AppendFloat(dst, f, 'f', -1, 64)
	}
	if b, err := json.Marshal(f); err == nil {
		return append(dst, b...)
	}
	return append(dst, '0')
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
