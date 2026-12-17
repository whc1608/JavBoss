package cover

import (
	"net/url"
	"regexp"
	"strings"
)

var jdbImagePath = regexp.MustCompile(`^/(?:rhe951l4q/)?(?:[^/]+/)?(covers|small_covers|thumbs)/([^/]+)/([^/]+)\.jpg$`)

// NormalizeCoverURL rewrites known JavDB image hosts to the watermark-free
// static CDN used by JavDB, matching the laosiji userscript behaviour, and
// upgrades thumbnail paths to the full-size cover:
//
//	tp.spfcas.com/<id>/small_covers/... → c0.jdbstatic.com/covers/...
//	c0.jdbstatic.com/thumbs/...         → c0.jdbstatic.com/covers/...
//
// It also upgrades DMM/JavLibrary style `ps.jpg` posters to `pl.jpg`.
func NormalizeCoverURL(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" {
		return value
	}
	host := strings.ToLower(u.Hostname())
	if host != "tp.spfcas.com" && host != "c0.jdbstatic.com" {
		upgradePosterSuffix(u)
		return u.String()
	}
	match := jdbImagePath.FindStringSubmatch(u.Path)
	if match == nil {
		return u.String()
	}
	u.Scheme = "https"
	u.Host = "c0.jdbstatic.com"
	// match[2]/match[3] come from the decoded path, so String() handles escaping.
	u.Path = "/covers/" + match[2] + "/" + match[3] + ".jpg"
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func upgradePosterSuffix(u *url.URL) {
	lower := strings.ToLower(u.Path)
	if !strings.HasSuffix(lower, "ps.jpg") {
		return
	}
	u.Path = u.Path[:len(u.Path)-len("ps.jpg")] + "pl.jpg"
	u.RawPath = ""
}
