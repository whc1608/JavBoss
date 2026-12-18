package javlibrary

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"javboss/internal/common/logging"
)

// SweepOptions tunes one rating sweep.
type SweepOptions struct {
	// BaseURL overrides the JavLibrary origin.
	BaseURL string
	// PerPageTimeout bounds a single search navigation and read.
	PerPageTimeout time.Duration
	// Delay is the pause between lookups so the site is not hammered.
	Delay time.Duration
	// ChallengeWait is how long to wait for a Cloudflare challenge to clear on
	// the first page before giving up on the whole sweep.
	ChallengeWait time.Duration
}

func (o SweepOptions) baseURL() string {
	if value := strings.TrimSpace(o.BaseURL); value != "" {
		return strings.TrimRight(value, "/")
	}
	return DefaultBaseURL
}

func (o SweepOptions) perPageTimeout() time.Duration {
	if o.PerPageTimeout > 0 {
		return o.PerPageTimeout
	}
	return 30 * time.Second
}

func (o SweepOptions) delay() time.Duration {
	if o.Delay > 0 {
		return o.Delay
	}
	return 1500 * time.Millisecond
}

func (o SweepOptions) challengeWait() time.Duration {
	if o.ChallengeWait > 0 {
		return o.ChallengeWait
	}
	// The operator solves the challenge manually, so allow a generous window.
	return 5 * time.Minute
}

// scoreScript reads the score and resolved code straight from the live DOM, so
// the sweep never depends on the exact serialization of the saved HTML. It also
// reports the search-result list, because a keyword that matches several titles
// lands on a list page instead of a detail page and the right row has to be
// chosen by its printed code.
const scoreScript = `(() => {
  const el = document.querySelector('.score')
  const idNode = document.querySelector('#video_id td.text')
  const infoNode = document.querySelector('#video_info')
  const rows = [...document.querySelectorAll('.videos .video')].map(v => {
    const anchor = v.querySelector('a')
    return {
      // The id attribute is vid_<page>, where <page> is the detail filename stem.
      page: (v.id || '').replace(/^vid_/, ''),
      href: anchor ? anchor.getAttribute('href') : '',
      text: (v.textContent || '').replace(/\s+/g, ' ').trim()
    }
  })
  return JSON.stringify({
    url: location.href,
    title: document.title,
    score: el ? String(el.textContent || '').trim() : '',
    code: idNode ? String(idNode.textContent || '').trim() : '',
    // Settle reports that the information table finished rendering, so a page
    // without a .score element is genuinely unrated rather than still loading.
    settle: !!infoNode && (!!el || String(infoNode.textContent || '').includes('评价') || String(infoNode.textContent || '').includes('評價') || String(infoNode.textContent || '').includes('Rating')),
    results: rows,
    challenge: !el && !idNode && /just a moment|安全验证/i.test(document.body ? document.body.innerText.slice(0, 400) : '')
  })
})()`

type searchResultRow struct {
	Page string `json:"page"`
	Href string `json:"href"`
	Text string `json:"text"`
}

type pageSnapshot struct {
	URL       string            `json:"url"`
	Title     string            `json:"title"`
	Score     string            `json:"score"`
	Code      string            `json:"code"`
	Settle    bool              `json:"settle"`
	Results   []searchResultRow `json:"results"`
	Challenge bool              `json:"challenge"`
}

// LookupOne navigates to the search page for code and returns the parsed score.
// It reports ok=false when the title exists but has no rating.
func (b *Browser) LookupOne(ctx context.Context, baseURL, code string, opts SweepOptions) (Score, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		return Score{}, errors.New("javlibrary: code is required")
	}
	target := strings.TrimRight(baseURL, "/") + SearchPath(code)
	if err := b.Navigate(ctx, target, opts.perPageTimeout()); err != nil {
		return Score{}, err
	}

	snapshot, err := b.waitForDetail(ctx, opts)
	if err != nil {
		return Score{}, err
	}
	if snapshot.Challenge {
		// The operator clears the challenge by hand in the visible window; poll
		// until the detail block renders or the budget runs out.
		logging.Info("javlibrary: Cloudflare challenge detected for %s; waiting for manual verification", code)
		deadline := time.Now().Add(opts.challengeWait())
		for time.Now().Before(deadline) && snapshot.Challenge {
			select {
			case <-ctx.Done():
				return Score{}, ctx.Err()
			case <-time.After(2 * time.Second):
			}
			snapshot, err = b.readSnapshot(ctx)
			if err != nil {
				return Score{}, err
			}
		}
		if snapshot.Challenge {
			return Score{}, errors.New("javlibrary: Cloudflare challenge was not cleared in time; complete the verification in the browser window and retry")
		}
		logging.Info("javlibrary: challenge cleared for %s", code)
		// The clearance lands while the page is still reloading; poll again
		// instead of reading an empty snapshot as "unrated".
		snapshot, err = b.waitForDetail(ctx, opts)
		if err != nil {
			return Score{}, err
		}
		if snapshot.Challenge {
			return Score{}, errors.New("javlibrary: Cloudflare challenge reappeared after clearance")
		}
	}

	// A keyword that matches several titles lands on a result list rather than a
	// detail page. Pick the row whose printed code equals the queried code and
	// open it, instead of treating the whole lookup as a miss.
	if cleanCode(snapshot.Code) == "" && len(snapshot.Results) > 0 {
		listURL := strings.TrimRight(baseURL, "/") + SearchPath(code)
		detailURL, ok := pickSearchResult(snapshot.Results, code, listURL)
		if !ok {
			return Score{Code: code}, nil
		}
		if err := b.Navigate(ctx, detailURL, opts.perPageTimeout()); err != nil {
			return Score{}, err
		}
		snapshot, err = b.waitForDetail(ctx, opts)
		if err != nil {
			return Score{}, err
		}
		logging.Info("javlibrary: resolved %s from result list to %s", code, detailURL)
	}

	resolved := cleanCode(snapshot.Code)
	if resolved == "" {
		// Neither a detail page nor a result list named this code.
		return Score{Code: code}, nil
	}
	score, ok := ParseScoreText(snapshot.Score)
	return Score{Code: resolved, Score: score, Found: ok}, nil
}

func (b *Browser) readSnapshot(ctx context.Context) (pageSnapshot, error) {
	raw, err := b.Evaluate(ctx, scoreScript)
	if err != nil {
		return pageSnapshot{}, err
	}
	var snapshot pageSnapshot
	if err := decodeJSON(raw, &snapshot); err != nil {
		return pageSnapshot{}, fmt.Errorf("javlibrary: decode page state: %w", err)
	}
	return snapshot, nil
}

// waitForDetail polls until the detail block is rendered. JavLibrary fills the
// id and rating cells from script after load, so readyState alone is too early.
// The rating cell appears slightly after the id cell, so both are waited for:
// returning as soon as the id is visible reads an empty score on fast paths and
// wrongly reports the title as unrated.
func (b *Browser) waitForDetail(ctx context.Context, opts SweepOptions) (pageSnapshot, error) {
	deadline := time.Now().Add(opts.perPageTimeout())
	var snapshot pageSnapshot
	sawDetail := false
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return pageSnapshot{}, err
		}
		current, err := b.readSnapshot(ctx)
		if err != nil {
			return pageSnapshot{}, err
		}
		snapshot = current
		if snapshot.Challenge {
			return snapshot, nil
		}
		if snapshot.Code != "" {
			sawDetail = true
		}
		// A rendered rating ends the wait; a detail page without one keeps
		// polling until the settle window below expires so an unrated title and a
		// not-yet-rendered rating are not confused.
		if snapshot.Score != "" {
			return snapshot, nil
		}
		if sawDetail && snapshot.Settle {
			return snapshot, nil
		}
		select {
		case <-ctx.Done():
			return pageSnapshot{}, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return snapshot, nil
}

// DebugSnapshot navigates to code and returns the raw page snapshot. It exists
// for live diagnostics of scraper breakage.
func (b *Browser) DebugSnapshot(ctx context.Context, baseURL, code string, opts SweepOptions) (map[string]any, error) {
	target := strings.TrimRight(baseURL, "/") + SearchPath(code)
	if err := b.Navigate(ctx, target, opts.perPageTimeout()); err != nil {
		return nil, err
	}
	raw, err := b.Evaluate(ctx, `(() => JSON.stringify({
  url: location.href,
  title: document.title,
  ready: document.readyState,
  scoreEl: document.querySelector('.score') ? document.querySelector('.score').outerHTML : null,
  scoreText: document.querySelector('.score') ? String(document.querySelector('.score').textContent||'').trim() : null,
  scoreCount: document.querySelectorAll('.score').length,
  idText: document.querySelector('#video_id td.text') ? String(document.querySelector('#video_id td.text').textContent||'').trim() : null,
  bodyHead: document.body ? document.body.innerText.slice(0, 200) : ''
}))()`)
	if err != nil {
		return nil, err
	}
	var snapshot map[string]any
	if err := decodeJSON(raw, &snapshot); err != nil {
		return nil, err
	}
	return snapshot, nil
}

// Sweep visits every code and reports each outcome through the callback. It
// stops early when the browser connection breaks or the context is cancelled.
func (b *Browser) Sweep(ctx context.Context, codes []string, opts SweepOptions, onResult func(Score, error)) error {
	baseURL := opts.baseURL()
	for index, code := range codes {
		if err := ctx.Err(); err != nil {
			return err
		}
		if index > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(opts.delay()):
			}
		}
		result, err := b.LookupOne(ctx, baseURL, code, opts)
		if err != nil {
			logging.Info("javlibrary lookup failed code=%s err=%v", code, err)
		}
		if onResult != nil {
			onResult(result, err)
		}
		// A lost connection cannot be recovered inside the sweep.
		if err != nil && strings.Contains(err.Error(), "DevTools connection closed") {
			return err
		}
	}
	return nil
}
