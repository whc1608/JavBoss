package enrichment

import (
	"context"
	"errors"
	"math/rand"
	"strings"
	"time"
	"unicode"

	"javboss/internal/common/logging"
	"javboss/internal/db"
	"javboss/internal/jav/scrape"
	"javboss/internal/util"
)

// StartIdolProfileEnrichment periodically fills missing JAV idol profile fields.
func StartIdolProfileEnrichment(ctx context.Context, interval time.Duration) {
	startPeriodicJob(ctx, interval, "idol profile", EnrichIdolProfiles)
}

// EnrichIdolProfiles fills missing profile fields on jav_idol rows.
// For each idol, it tries to find a solo work code, queries AV Wiki, JavDatabase, and JavModel
// concurrently, merges details in that priority order, normalizes Chinese names, and writes the
// completed profile fields back to the database.
func EnrichIdolProfiles(ctx context.Context) error {
	idols, err := db.Default().ListIdolsMissingProfile(ctx)
	if err != nil {
		return err
	}
	rand.New(rand.NewSource(time.Now().UnixNano())).Shuffle(len(idols), func(i, j int) {
		idols[i], idols[j] = idols[j], idols[i]
	})
	logging.Info("found %d idols missing profile info", len(idols))
	for _, idol := range idols {
		if err := ctx.Err(); err != nil {
			return err
		}
		names := idolLookupNames(idol.Name, idol.Aliases)
		var (
			javDatabaseInfo *scrape.ActressInfo
			avWikiInfo      *scrape.ActressInfo
			javModelInfo    *scrape.ActressInfo
			javDBInfo       *scrape.ActressInfo
			code            string
		)
		code, err = db.Default().FindIdolSoloCode(ctx, idol.ID)
		if err != nil {
			logging.Error("find solo code failed idol=%s err=%v", idol.Name, err)
		}

		var javDatabaseLookup idolActressLookup
		if code != "" {
			javDatabaseLookup = func() (*scrape.ActressInfo, error) {
				return scrape.LookupActressByCode(ctx, code, scrape.ProviderJavDatabase)
			}
		}

		// 上游把单名字查询改成按 names 逐个重试；本地保留 JavDB 这一路，
		// 所以这里用 lookupByName 统一包一层再传给并发表。
		lookupByName := func(provider scrape.Provider) idolActressLookup {
			return func() (*scrape.ActressInfo, error) {
				for _, name := range names {
					info, err := scrape.LookupActressByJapaneseName(ctx, name, provider)
					if !errors.Is(err, scrape.ErrNotFound) {
						return info, err
					}
				}
				return nil, scrape.ErrNotFound
			}
		}

		var avWikiLookup, javModelLookup, javDBLookup idolActressLookup
		if len(names) > 0 {
			avWikiLookup = lookupByName(scrape.ProviderAVWiki)
			javModelLookup = lookupByName(scrape.ProviderJavModel)
			javDBLookup = lookupByName(scrape.ProviderJavDB)
		}

		lookupResults := lookupActressProfilesConcurrently(avWikiLookup, javDatabaseLookup, javModelLookup, javDBLookup)
		avWikiInfo = lookupResults[0].info
		javDatabaseInfo = lookupResults[1].info
		javModelInfo = lookupResults[2].info
		javDBInfo = lookupResults[3].info
		if lookupErr := lookupResults[0].err; lookupErr != nil && !errors.Is(lookupErr, scrape.ErrNotFound) {
			logging.Error("lookup actress (avwiki) failed idol=%d name=%s err=%v", idol.ID, idol.Name, lookupErr)
		}
		if lookupErr := lookupResults[1].err; lookupErr != nil && !errors.Is(lookupErr, scrape.ErrNotFound) {
			logging.Error("lookup actress (javdatabase) failed idol=%s code=%s err=%v", idol.Name, code, lookupErr)
		}
		if lookupErr := lookupResults[2].err; lookupErr != nil && !errors.Is(lookupErr, scrape.ErrNotFound) {
			logging.Error("lookup actress (javmodel) failed idol=%d name=%s err=%v", idol.ID, idol.Name, lookupErr)
		}
		if lookupErr := lookupResults[3].err; lookupErr != nil && !errors.Is(lookupErr, scrape.ErrNotFound) {
			logging.Error("lookup actress (javdb) failed idol=%d name=%s err=%v", idol.ID, idol.Name, lookupErr)
		}

		info := mergeActressInfosByPriority(avWikiInfo, javDatabaseInfo, javModelInfo, javDBInfo)
		if info == nil {
			continue
		}
		if info.ChineseName != "" {
			info.ChineseName = util.SimplifyChineseName(info.ChineseName)
		}
		updated, err := db.Default().UpdateIdolProfile(ctx, idol.ID, info)
		if err != nil {
			logging.Error("update idol profile failed idol=%d name=%s err=%v", idol.ID, idol.Name, err)
			continue
		}
		if updated {
			logging.Info("idol profile updated idol=%d name=%s code=%s", idol.ID, idol.Name, code)
		}
	}
	return nil
}

// Prefer Japanese script when the primary name is romanized.
func idolLookupNames(name string, aliases []string) []string {
	var preferred, other []string
	for _, n := range append([]string{name}, aliases...) {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if strings.IndexFunc(n, func(r rune) bool { return unicode.In(r, unicode.Hiragana, unicode.Katakana, unicode.Han) }) >= 0 {
			preferred = append(preferred, n)
		} else {
			other = append(other, n)
		}
	}
	return append(preferred, other...)
}
