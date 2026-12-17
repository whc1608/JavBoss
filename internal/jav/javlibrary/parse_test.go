package javlibrary

import (
	"strings"
	"testing"
)

func TestParseScore(t *testing.T) {
	tests := []struct {
		name   string
		html   string
		want   float64
		wantOK bool
	}{
		{
			name:   "chinese score element",
			html:   `<tr><td>評價:</td><td><span class="score">(8.70)</span></td></tr>`,
			want:   8.7,
			wantOK: true,
		},
		{
			name:   "integer score",
			html:   `<span class="score">7</span>`,
			want:   7,
			wantOK: true,
		},
		{
			name:   "unrated page",
			html:   `<tr><td>評價:</td><td>----</td></tr>`,
			wantOK: false,
		},
		{
			name:   "score out of range",
			html:   `<span class="score">(87)</span>`,
			wantOK: false,
		},
		{
			name:   "empty html",
			html:   ``,
			wantOK: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseScore(tc.html)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if ok && got != tc.want {
				t.Errorf("score = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseScoreText(t *testing.T) {
	tests := []struct {
		raw    string
		want   float64
		wantOK bool
	}{
		{raw: "(8.70)", want: 8.7, wantOK: true},
		{raw: " 9.10 ", want: 9.1, wantOK: true},
		{raw: "10", want: 10, wantOK: true},
		{raw: "", wantOK: false},
		{raw: "----", wantOK: false},
		{raw: "0", wantOK: false},
	}
	for _, tc := range tests {
		got, ok := ParseScoreText(tc.raw)
		if ok != tc.wantOK {
			t.Errorf("ParseScoreText(%q) ok = %v, want %v", tc.raw, ok, tc.wantOK)
		}
		if ok && got != tc.want {
			t.Errorf("ParseScoreText(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestIsChallengePage(t *testing.T) {
	challenge := `<html><head><title>Just a moment...</title></head><body>正在进行安全验证</body></html>`
	if !IsChallengePage(challenge) {
		t.Error("challenge page should be detected")
	}
	detail := `<html><body><span class="score">(8.70)</span>正在进行安全验证</body></html>`
	if IsChallengePage(detail) {
		t.Error("a page with a score element must not be treated as a challenge")
	}
	if IsChallengePage("") {
		t.Error("empty html must not be treated as a challenge")
	}
}

func TestParseCode(t *testing.T) {
	html := `<tr><td class="header">識別碼:</td><td id="video_id"><table><tr><td class="text">SCD-248</td></tr></table></td></tr>`
	if got := ParseCode(html); got != "SCD-248" {
		t.Errorf("ParseCode = %q, want SCD-248", got)
	}
	if got := ParseCode("<html></html>"); got != "" {
		t.Errorf("ParseCode on unrelated html = %q, want empty", got)
	}
}

func TestSearchPathEncodesCode(t *testing.T) {
	if got := SearchPath(" SCD-248 "); got != "/cn/vl_searchbyid.php?keyword=SCD-248" {
		t.Errorf("SearchPath = %q", got)
	}
	if got := SearchPath("A B"); got != "/cn/vl_searchbyid.php?keyword=A+B" {
		t.Errorf("SearchPath = %q", got)
	}
}

func TestCleanCodeTrimsTrailingActionText(t *testing.T) {
	tests := []struct {
		raw  string
		want string
	}{
		{raw: "SCD-248", want: "SCD-248"},
		{raw: " SCd-248 ", want: "SCD-248"},
		{raw: "BLOR-305下载高清封面下载竖版高清封面", want: "BLOR-305"},
		{raw: "FC2-PPV-1234567", want: "FC2-PPV-1234567"},
		{raw: "", want: ""},
	}
	for _, tc := range tests {
		if got := cleanCode(tc.raw); got != tc.want {
			t.Errorf("cleanCode(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestPickSearchResultMatchesExactCode(t *testing.T) {
	list := "https://www.javlibrary.com/cn/vl_searchbyid.php?keyword=IPX-001"
	rows := []searchResultRow{
		{Page: "javli6ic2m", Href: "./javli6ic2m.html", Text: "IPX-000 15bod ねぇねぇエッチしちゃう？"},
		{Page: "javliktmzq", Href: "./javliktmzq.html", Text: "IPX-001 女子校生便所交際 妃月るい"},
		{Page: "javliktmym", Href: "./javliktmym.html", Text: "IPX-002 体液ダダ漏れジューシーFUCK"},
	}
	got, ok := pickSearchResult(rows, "IPX-001", list)
	if !ok {
		t.Fatal("expected a match for IPX-001")
	}
	if got != "https://www.javlibrary.com/cn/javliktmzq.html" {
		t.Errorf("resolved URL = %q", got)
	}
}

func TestPickSearchResultDoesNotMatchLongerNumber(t *testing.T) {
	list := "https://www.javlibrary.com/cn/vl_searchbyid.php?keyword=IPX-1"
	rows := []searchResultRow{
		{Page: "javli6ic2m", Href: "./javli6ic2m.html", Text: "IPX-100 some title"},
		{Page: "javli6ic2n", Href: "./javli6ic2n.html", Text: "IPX-12 another title"},
	}
	if got, ok := pickSearchResult(rows, "IPX-1", list); ok {
		t.Errorf("IPX-1 must not match a longer number, got %q", got)
	}
}

func TestPickSearchResultMatchesGluedTitle(t *testing.T) {
	list := "https://www.javlibrary.com/cn/vl_searchbyid.php?keyword=SCD-248"
	rows := []searchResultRow{
		{Page: "javme3jwtq", Href: "./javme3jwtq.html", Text: "SCD-248清楚なあの子は町内会の肉便器 沙月ふみの"},
	}
	got, ok := pickSearchResult(rows, "SCD-248", list)
	if !ok || !strings.HasSuffix(got, "/javme3jwtq.html") {
		t.Errorf("glued title not matched: %q ok=%v", got, ok)
	}
}

func TestPickSearchResultFallsBackToPageSlug(t *testing.T) {
	// With no printed code in the row text, the page slug decides.
	list := "https://www.javlibrary.com/cn/vl_searchbyid.php?keyword=ABC-123"
	rows := []searchResultRow{
		{Page: "other", Href: "./other.html", Text: "完全に別の作品 タイトル"},
		{Page: "abc123", Href: "./abc123.html", Text: ""},
	}
	got, ok := pickSearchResult(rows, "ABC-123", list)
	if !ok || !strings.HasSuffix(got, "/abc123.html") {
		t.Errorf("slug fallback not used: %q ok=%v", got, ok)
	}
}

func TestCodeSlug(t *testing.T) {
	cases := map[string]string{
		"IPX-228":      "ipx228",
		"SCD_248":      "scd248",
		"FC2-PPV-1234": "fc2ppv1234",
	}
	for in, want := range cases {
		if got := codeSlug(in); got != want {
			t.Errorf("codeSlug(%q) = %q, want %q", in, got, want)
		}
	}
}
