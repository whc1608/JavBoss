package online

import (
	"net/url"
	"strings"
	"testing"
)

func TestRewriteHLSMediaPlaylist(t *testing.T) {
	base, err := url.Parse("https://cdn.example/hls/token/100/200/200.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	session := &hlsSession{id: "pid", segmentPos: make(map[int]int)}
	playlist := strings.Join([]string{
		"#EXTM3U",
		"#EXT-X-VERSION:3",
		`#EXT-X-KEY:METHOD=AES-128,URI="key.ts",IV=0x12`,
		"#EXTINF:4.0,",
		"2000.ts",
		"#EXTINF:4.0,",
		"2001.ts",
		"#EXT-X-ENDLIST",
		"",
	}, "\n")

	out := rewriteHLSMediaPlaylist(playlist, base, session)
	token := "&t=" + hlsRelayToken
	wantLines := []string{
		`#EXT-X-KEY:METHOD=AES-128,URI="res?pid=pid&i=0` + token + `",IV=0x12`,
		"res?pid=pid&i=1" + token,
		"res?pid=pid&i=2" + token,
	}
	for _, want := range wantLines {
		if !strings.Contains(out, want) {
			t.Errorf("rewritten playlist missing %q:\n%s", want, out)
		}
	}
	if len(session.resources) != 3 {
		t.Fatalf("resources = %v, want 3", session.resources)
	}
	if session.resources[0] != "https://cdn.example/hls/token/100/200/key.ts" {
		t.Errorf("key URL = %q", session.resources[0])
	}
	if session.resources[1] != "https://cdn.example/hls/token/100/200/2000.ts" {
		t.Errorf("first segment URL = %q", session.resources[1])
	}
	if len(session.segments) != 2 || session.segments[0] != 1 || session.segments[1] != 2 {
		t.Errorf("segments = %v, want [1 2]", session.segments)
	}
	if session.segmentPos[2] != 1 {
		t.Errorf("segmentPos[2] = %d, want 1", session.segmentPos[2])
	}
}

func TestRewriteHLSMasterPlaylist(t *testing.T) {
	base, err := url.Parse("https://cdn.example/hls/master.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	text := "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1280000\nlow/playlist.m3u8\n"
	out := rewriteHLSMasterPlaylist(text, base, "https://provider.example/watch/abc")
	for _, want := range []string{
		"index.m3u8?",
		"u=https%3A%2F%2Fcdn.example%2Fhls%2Flow%2Fplaylist.m3u8",
		"ref=https%3A%2F%2Fprovider.example%2Fwatch%2Fabc",
		"t=" + hlsRelayToken,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("master rewrite = %q, want contains %q", out, want)
		}
	}
}

func TestFirstVideoLinkRequiresCodePrefix(t *testing.T) {
	html := `<a href="/videos/xvsr-612/">other</a><a href="/videos/xvsr-843-uncensored/">match</a>`
	if got := firstVideoLink(html, "xvsr-843"); got != jableOrigin+"/videos/xvsr-843-uncensored/" {
		t.Errorf("firstVideoLink = %q", got)
	}
	if got := firstVideoLink(html, "xvsr-999"); got != "" {
		t.Errorf("unrelated results must not match, got %q", got)
	}
}
