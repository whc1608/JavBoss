package javlibrary

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Score is one parsed JavLibrary lookup result.
type Score struct {
	Code  string
	Score float64
	// Found reports whether the page contained a scorable rating element at all,
	// which distinguishes "visited but unscored" from "parse failed".
	Found bool
}

var (
	scoreElementPattern = regexp.MustCompile(`(?i)<span[^>]*class="[^"]*\bscore\b[^"]*"[^>]*>\s*\(?\s*([0-9]+(?:\.[0-9]+)?)\s*\)?\s*</span>`)
	codeInputPattern    = regexp.MustCompile(`(?i)id="video_id"[\s\S]{0,200}?<td[^>]*class="[^"]*\btext\b[^"]*"[^>]*>\s*([A-Za-z0-9_-]+)`)
	challengePattern    = regexp.MustCompile(`(?i)(just a moment|cf-challenge|安全验证|正在进行安全验证|challenge-platform)`)
	// codeTextPattern pulls the leading identifier out of the cell text, which
	// also carries trailing action links such as "下载高清封面".
	codeTextPattern = regexp.MustCompile(`^\s*([A-Za-z0-9]+(?:[-_][A-Za-z0-9]+)*)`)
)

// cleanCode keeps only the leading identifier of a code cell.
func cleanCode(raw string) string {
	text := strings.TrimSpace(raw)
	if match := codeTextPattern.FindStringSubmatch(text); match != nil {
		return strings.ToUpper(match[1])
	}
	return strings.ToUpper(text)
}

func urlQueryEscape(value string) string { return url.QueryEscape(value) }

// IsChallengePage reports whether the HTML is a Cloudflare interstitial rather
// than a real JavLibrary page.
func IsChallengePage(html string) bool {
	if strings.TrimSpace(html) == "" {
		return false
	}
	if scoreElementPattern.MatchString(html) {
		return false
	}
	return challengePattern.MatchString(html)
}

// ParseScore extracts the user score from a JavLibrary detail page. JavLibrary
// shows it as `<span class="score">(8.70)</span>`; a page without that element
// means the title exists but nobody has rated it yet.
func ParseScore(html string) (float64, bool) {
	match := scoreElementPattern.FindStringSubmatch(html)
	if match == nil {
		return 0, false
	}
	value, err := strconv.ParseFloat(match[1], 64)
	if err != nil || value <= 0 || value > 10 {
		return 0, false
	}
	return value, true
}

// ParseCode extracts the identifier JavLibrary resolved, which differs from the
// queried keyword when the search redirected to a single result.
func ParseCode(html string) string {
	if match := codeInputPattern.FindStringSubmatch(html); match != nil {
		return cleanCode(match[1])
	}
	return ""
}

// pickSearchResult chooses the row matching code out of a search result list.
//
// JavLibrary prints the identifier at the start of every row's text, so the
// match is anchored there rather than a loose substring search: a loose match
// would let "IPX-1" select "IPX-100". Rows are matched on that printed code; the
// page slug is only a last resort because it is not always derived from the code.
func pickSearchResult(rows []searchResultRow, code, listURL string) (string, bool) {
	want := normalizeCodeForMatch(code)
	if want == "" {
		return "", false
	}
	slug := codeSlug(code)
	for _, row := range rows {
		if resultTextMatchesCode(row.Text, want) {
			return resolveResultURL(row, listURL), true
		}
	}
	for _, row := range rows {
		if slug != "" && row.Page != "" && strings.EqualFold(codeSlug(row.Page), slug) {
			return resolveResultURL(row, listURL), true
		}
	}
	return "", false
}

// resolveResultURL turns the row's relative href into an absolute URL, falling
// back to the detail page convention when the anchor is missing.
func resolveResultURL(row searchResultRow, listURL string) string {
	if href := strings.TrimSpace(row.Href); href != "" {
		if base, err := url.Parse(listURL); err == nil {
			if ref, err := url.Parse(href); err == nil {
				return base.ResolveReference(ref).String()
			}
		}
	}
	if row.Page != "" {
		return "https://www.javlibrary.com/cn/" + row.Page + ".html"
	}
	return ""
}

func normalizeCodeForMatch(code string) string {
	value := strings.ToUpper(strings.TrimSpace(code))
	value = strings.ReplaceAll(value, "_", "-")
	return strings.Join(strings.Fields(value), "")
}

// resultTextMatchesCode reports whether the identifier printed at the start of
// the row text equals want.
func resultTextMatchesCode(text, want string) bool {
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) == 0 {
		return false
	}
	head := strings.ToUpper(strings.ReplaceAll(fields[0], "_", "-"))
	if head == want {
		return true
	}
	// Some rows print the identifier with the title glued on, so fall back to a
	// prefix match that stops at a digit boundary.
	if !strings.HasPrefix(head, want) {
		return false
	}
	rest := head[len(want):]
	return rest == "" || (rest[0] < '0' || rest[0] > '9')
}

// codeSlug converts a code into the page-slug form JavLibrary uses in its
// detail filenames: IPX-228 becomes ipx228.
func codeSlug(code string) string {
	value := strings.ToLower(strings.TrimSpace(code))
	value = strings.NewReplacer("-", "", "_", "", " ", "").Replace(value)
	return value
}

var scoreTextPattern = regexp.MustCompile(`\(?\s*([0-9]+(?:\.[0-9]+)?)\s*\)?`)

// ParseScoreText parses the raw text of the `.score` element, which renders as
// "(8.70)" on Chinese locales and "8.70" elsewhere.
func ParseScoreText(raw string) (float64, bool) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return 0, false
	}
	match := scoreTextPattern.FindStringSubmatch(text)
	if match == nil {
		return 0, false
	}
	value, err := strconv.ParseFloat(match[1], 64)
	if err != nil || value <= 0 || value > 10 {
		return 0, false
	}
	return value, true
}

func decodeJSON(raw string, out any) error {
	raw = strings.TrimSpace(raw)
	// Runtime.evaluate returns strings double-encoded when the page stringifies
	// the payload itself.
	if strings.HasPrefix(raw, `"`) {
		var unquoted string
		if err := json.Unmarshal([]byte(raw), &unquoted); err == nil {
			raw = unquoted
		}
	}
	return json.Unmarshal([]byte(raw), out)
}
