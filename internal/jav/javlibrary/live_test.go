package javlibrary

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// TestLookupOneLive attaches to the operator's running Edge instance. It is
// skipped unless JAVBOSS_JL_LIVE is set, because it needs the browser window
// with an already-cleared Cloudflare challenge.
func TestLookupOneLive(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live browser test in short mode")
	}
	codes := liveCodes()
	if len(codes) == 0 {
		t.Skip("set JAVBOSS_JL_LIVE=1 to attach to the running Edge instance")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	browser, err := Attach(ctx, Options{}, 20*time.Second)
	if err != nil {
		t.Fatalf("attach browser: %v", err)
	}
	defer browser.Close()

	opts := SweepOptions{}
	for _, code := range codes {
		snapshot, snapErr := browser.DebugSnapshot(ctx, DefaultBaseURL, code, opts)
		if snapErr == nil {
			fmt.Printf("snapshot %s => %+v\n", code, snapshot)
		}
		score, err := browser.LookupOne(ctx, DefaultBaseURL, code, opts)
		if err != nil {
			t.Fatalf("lookup %s: %v", code, err)
		}
		fmt.Printf("%s => code=%s score=%.2f rated=%v\n", code, score.Code, score.Score, score.Found)
		if score.Found && (score.Score <= 0 || score.Score > 10) {
			t.Errorf("score out of range for %s: %v", code, score.Score)
		}
	}
}

func liveCodes() []string {
	value := strings.TrimSpace(os.Getenv("JAVBOSS_JL_LIVE"))
	switch value {
	case "", "0":
		return nil
	case "1":
		return []string{"SCD-248"}
	default:
		return []string{value}
	}
}
