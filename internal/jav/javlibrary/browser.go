// Package javlibrary scrapes JavLibrary user scores with the operator's browser.
//
// JavLibrary sits behind a Cloudflare challenge that rejects plain HTTP clients
// and headless browsers, but a normal Edge window passes it. The package
// therefore attaches to the already-running Edge instance over the DevTools
// protocol, opens a dedicated tab, and reads the rating out of the rendered DOM.
package javlibrary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"javboss/internal/common/logging"
)

// DefaultBaseURL is the JavLibrary origin used for lookups.
const DefaultBaseURL = "https://www.javlibrary.com"

// SearchPath builds the search-by-id path for a code.
func SearchPath(code string) string {
	return "/cn/vl_searchbyid.php?keyword=" + urlQueryEscape(strings.TrimSpace(code))
}

// Options configures how the scraper attaches to a browser.
type Options struct {
	// DebugPort is the DevTools port of the running Edge instance. Zero reads it
	// from DevToolsActivePort (the Edge 153 default-profile setting).
	DebugPort int
	// WebSocketURL overrides endpoint discovery entirely.
	WebSocketURL string
	// KeepTab leaves the scraped tab open for inspection instead of closing it.
	KeepTab bool
	// OwnProfile starts a dedicated Edge profile with --remote-debugging-port
	// instead of attaching to the operator's browser. A launch-flag port needs no
	// per-connection permission prompt, which is what makes unattended sweeps
	// possible. The trade-off is one manual Cloudflare verification on the first
	// run; the clearance cookie then persists in the profile.
	OwnProfile bool
	// ProfileDir is the dedicated profile location used with OwnProfile.
	ProfileDir string
	// ExecutablePath overrides Edge discovery when launching with OwnProfile.
	ExecutablePath string
}

// Browser is a DevTools connection bound to one scraped tab.
type Browser struct {
	conn      *websocket.Conn
	sessionID string
	targetID  string
	keepTab   bool
	launched  *launchedBrowser
	writeMu   sync.Mutex
	nextID    int
	pending   map[int]chan callResult

	mu     sync.Mutex
	closed bool
}

type callResult struct {
	payload json.RawMessage
	err     error
}

func defaultEdgeUserDataDir() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if localAppData == "" {
		return ""
	}
	return filepath.Join(localAppData, `Microsoft\Edge\User Data`)
}

// discoverEndpoint finds the DevTools WebSocket URL of the running browser.
// Edge 153 on a default profile exposes only the ws endpoint (no /json routes),
// so the port and browser path come from DevToolsActivePort.
func discoverEndpoint(opts Options) (string, error) {
	if value := strings.TrimSpace(opts.WebSocketURL); value != "" {
		return value, nil
	}
	userDataDir := defaultEdgeUserDataDir()
	if userDataDir == "" {
		return "", errors.New("javlibrary: unsupported platform; set the DevTools WebSocket URL")
	}
	port := opts.DebugPort
	browserPath := ""
	if port <= 0 {
		portFile := filepath.Join(userDataDir, "DevToolsActivePort")
		content, err := os.ReadFile(portFile)
		if err != nil {
			return "", fmt.Errorf("javlibrary: read %s: %w (enable remote debugging in edge://inspect, then retry)", portFile, err)
		}
		lines := strings.Split(strings.TrimSpace(string(content)), "\n")
		if len(lines) < 2 {
			return "", fmt.Errorf("javlibrary: %s is incomplete", portFile)
		}
		parsed, convErr := strconv.Atoi(strings.TrimSpace(lines[0]))
		if convErr != nil || parsed <= 0 {
			return "", fmt.Errorf("javlibrary: invalid port in %s", portFile)
		}
		port = parsed
		browserPath = strings.TrimSpace(lines[1])
	}
	if browserPath == "" {
		browserPath = "/devtools/browser"
	}
	return fmt.Sprintf("ws://127.0.0.1:%d%s", port, browserPath), nil
}

// dialWithPrompt connects to the DevTools endpoint and keeps raising the Edge
// window while it waits.
//
// The first connection to a browser opened through edge://inspect makes Edge
// show an "allow debugging" prompt. That prompt does not raise the browser
// window, so when Edge sits in the background the operator never sees it and
// the connection stalls until it times out. Retrying the dial while bringing
// the window forward keeps the prompt reachable, and the repeated attempts are
// cheap because Edge answers immediately once permission is granted.
func dialWithPrompt(ctx context.Context, endpoint string, timeout time.Duration) (*websocket.Conn, error) {
	deadline := time.Now().Add(timeout)
	// Edge refuses handshakes carrying an Origin header, and gorilla only omits
	// the header when the caller does not set it, so an empty slice is passed.
	headers := http.Header{}
	headers["Origin"] = []string{}

	var lastErr error
	var lastStatus string
	attempt := 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		attempt++
		raiseAttempts := attemptPerDial(attempt)

		dialCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		dialer := websocket.Dialer{HandshakeTimeout: 8 * time.Second}
		conn, resp, err := dialer.DialContext(dialCtx, endpoint, headers)
		cancel()
		if err == nil {
			return conn, nil
		}
		lastErr = err
		if resp != nil {
			lastStatus = resp.Status
			if resp.Body != nil {
				_ = resp.Body.Close()
			}
		}

		if time.Now().After(deadline) {
			break
		}
		// Raise the window a few times per retry so a minimised or covered Edge
		// still surfaces the prompt.
		for i := 0; i < raiseAttempts; i++ {
			activateBrowserWindow()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(400 * time.Millisecond):
			}
		}
		if raiseAttempts == 0 {
			// Nothing to raise any more: wait before the next dial instead of
			// spinning.
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(2 * time.Second):
			}
		}
	}

	if lastStatus != "" {
		return nil, fmt.Errorf("javlibrary: connect to %s: HTTP %s: %w", endpoint, lastStatus, lastErr)
	}
	return nil, fmt.Errorf("javlibrary: connect to %s: %w (grant the Edge debugging prompt, and enable remote debugging in edge://inspect)", endpoint, lastErr)
}

// launchedBrowser tracks an Edge process this package started. A browser it
// launched is closed again on Close, while an attached operator browser is left
// alone.
type launchedBrowser struct {
	cmd     *exec.Cmd
	profile string
	// release frees the profile lock once the browser is gone.
	release func()
}

// connectOwnProfile starts Edge with --remote-debugging-port and connects to it.
// A port passed on the command line does not require the per-connection
// permission prompt that edge://inspect imposes, so sweeps can run unattended.
func connectOwnProfile(ctx context.Context, opts Options, timeout time.Duration) (*websocket.Conn, *launchedBrowser, error) {
	executable := strings.TrimSpace(opts.ExecutablePath)
	if executable == "" {
		if candidates := edgeExecutables(); len(candidates) > 0 {
			executable = candidates[0]
		}
	}
	if executable == "" {
		return nil, nil, errors.New("javlibrary: Microsoft Edge was not found; set the executable path")
	}
	profile := strings.TrimSpace(opts.ProfileDir)
	if profile == "" {
		profile = filepath.Join(os.TempDir(), "javboss-javlibrary", "jl-profile")
	}
	if err := os.MkdirAll(profile, 0o755); err != nil {
		return nil, nil, fmt.Errorf("javlibrary: create profile %s: %w", profile, err)
	}
	// A profile directory can only back one Edge instance: a second launch hands
	// off to the first process and exits, leaving this process without a DevTools
	// port. Serialising on the profile turns that silent failure into a clear one.
	release, err := acquireProfileLock(ctx, profile, timeout)
	if err != nil {
		return nil, nil, err
	}
	ok := false
	defer func() {
		if !ok {
			release()
		}
	}()

	port := opts.DebugPort
	if port <= 0 {
		free, err := freeTCPPort()
		if err != nil {
			return nil, nil, err
		}
		port = free
	}

	cmd := exec.Command(executable,
		"--remote-debugging-port="+strconv.Itoa(port),
		"--user-data-dir="+profile,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-features=Translate",
		"--window-size=1366,900",
		"about:blank",
	)
	setDetachedProcess(cmd)
	if err := cmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("javlibrary: start Edge: %w", err)
	}
	launched := &launchedBrowser{cmd: cmd, profile: profile}

	endpoint := fmt.Sprintf("ws://127.0.0.1:%d/devtools/browser", port)
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			launched.close()
			return nil, nil, err
		}
		browserPath, err := browserDevToolsPath(ctx, port)
		if err == nil && browserPath != "" {
			headers := http.Header{}
			headers["Origin"] = []string{}
			dialCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			dialer := websocket.Dialer{HandshakeTimeout: 8 * time.Second}
			conn, _, dialErr := dialer.DialContext(dialCtx, fmt.Sprintf("ws://127.0.0.1:%d%s", port, browserPath), headers)
			cancel()
			if dialErr == nil {
				launched.release = release
				ok = true
				return conn, launched, nil
			}
			lastErr = dialErr
		} else if err != nil {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			launched.close()
			return nil, nil, ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
	launched.close()
	if lastErr == nil {
		lastErr = errors.New("DevTools endpoint did not come up")
	}
	return nil, nil, fmt.Errorf("javlibrary: connect to launched Edge at %s: %w", endpoint, lastErr)
}

// browserDevToolsPath reads the browser WebSocket path from /json/version. A
// launch-flag browser exposes the discovery routes, unlike the edge://inspect
// mode.
func browserDevToolsPath(ctx context.Context, port int) (string, error) {
	url := fmt.Sprintf("http://127.0.0.1:%d/json/version", port)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("devtools version returned %s", resp.Status)
	}
	var payload struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", err
	}
	target := payload.WebSocketDebuggerURL
	if target == "" {
		return "", errors.New("devtools version is missing webSocketDebuggerUrl")
	}
	if _, after, ok := strings.Cut(target, "/devtools/"); ok {
		return "/devtools/" + after, nil
	}
	return "", fmt.Errorf("unexpected DevTools URL %q", target)
}

func freeTCPPort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("javlibrary: reserve port: %w", err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

// edgeExecutables lists existing Edge binaries in preference order.
func edgeExecutables() []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	candidates := []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), `Microsoft\Edge\Application\msedge.exe`),
		filepath.Join(os.Getenv("ProgramFiles"), `Microsoft\Edge\Application\msedge.exe`),
		filepath.Join(os.Getenv("LOCALAPPDATA"), `Microsoft\Edge\Application\msedge.exe`),
	}
	found := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			found = append(found, candidate)
		}
	}
	return found
}

// attemptPerDial lets the window activation taper off after the first few
// retries so a long wait does not steal focus repeatedly.
func attemptPerDial(attempt int) int {
	switch {
	case attempt <= 3:
		return 2
	case attempt <= 8:
		return 1
	default:
		return 0
	}
}

// Attach connects to a browser and opens a scraping tab. With OwnProfile it
// launches a dedicated Edge first, which needs no per-connection permission
// prompt; otherwise it attaches to the operator's running browser.
func Attach(ctx context.Context, opts Options, startupTimeout time.Duration) (*Browser, error) {
	if startupTimeout <= 0 {
		startupTimeout = 20 * time.Second
	}
	var conn *websocket.Conn
	var launched *launchedBrowser
	var err error
	if opts.OwnProfile {
		conn, launched, err = connectOwnProfile(ctx, opts, startupTimeout)
	} else {
		var endpoint string
		endpoint, err = discoverEndpoint(opts)
		if err == nil {
			conn, err = dialWithPrompt(ctx, endpoint, startupTimeout)
		}
	}
	if err != nil {
		return nil, err
	}

	browser := &Browser{
		conn:     conn,
		keepTab:  opts.KeepTab,
		launched: launched,
		pending:  map[int]chan callResult{},
	}
	go browser.readLoop()

	rawTarget, err := browser.send(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"})
	if err != nil {
		browser.Close()
		return nil, fmt.Errorf("javlibrary: open scraping tab: %w", err)
	}
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := json.Unmarshal(rawTarget, &created); err != nil || created.TargetID == "" {
		browser.Close()
		return nil, errors.New("javlibrary: browser did not report a new tab")
	}
	if err := browser.attachToTarget(ctx, created.TargetID); err != nil {
		browser.Close()
		return nil, err
	}
	for _, method := range []string{"Page.enable", "Runtime.enable"} {
		if _, err := browser.Call(ctx, method, nil); err != nil {
			browser.Close()
			return nil, err
		}
	}
	return browser, nil
}

func (b *Browser) attachToTarget(ctx context.Context, targetID string) error {
	raw, err := b.send(ctx, "", "Target.attachToTarget", map[string]any{
		"targetId": targetID,
		"flatten":  true,
	})
	if err != nil {
		return err
	}
	var decoded struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	if decoded.SessionID == "" {
		return errors.New("javlibrary: attach to tab returned no session")
	}
	b.sessionID = decoded.SessionID
	b.targetID = targetID
	return nil
}

type cdpMessage struct {
	ID        int             `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *cdpError       `json:"error,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
}

type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (b *Browser) readLoop() {
	for {
		_, payload, err := b.conn.ReadMessage()
		if err != nil {
			b.mu.Lock()
			closed := b.closed
			b.mu.Unlock()
			if !closed {
				logging.Info("javlibrary: DevTools connection closed: %v", err)
			}
			for _, ch := range b.pending {
				ch <- callResult{err: errors.New("javlibrary: DevTools connection closed")}
			}
			b.pending = map[int]chan callResult{}
			return
		}
		var msg cdpMessage
		if err := json.Unmarshal(payload, &msg); err != nil {
			continue
		}
		if msg.ID == 0 {
			continue
		}
		ch, ok := b.pending[msg.ID]
		if !ok {
			continue
		}
		delete(b.pending, msg.ID)
		if msg.Error != nil {
			ch <- callResult{err: fmt.Errorf("%s", msg.Error.Message)}
		} else {
			ch <- callResult{payload: msg.Result}
		}
	}
}

func (b *Browser) send(ctx context.Context, sessionID, method string, params any) (json.RawMessage, error) {
	b.writeMu.Lock()
	b.nextID++
	id := b.nextID
	ch := make(chan callResult, 1)
	b.pending[id] = ch
	payload := cdpMessage{ID: id, Method: method, SessionID: sessionID}
	if params != nil {
		raw, err := json.Marshal(params)
		if err != nil {
			b.writeMu.Unlock()
			return nil, err
		}
		payload.Params = raw
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		b.writeMu.Unlock()
		return nil, err
	}
	writeErr := b.conn.WriteMessage(websocket.TextMessage, encoded)
	b.writeMu.Unlock()
	if writeErr != nil {
		return nil, fmt.Errorf("javlibrary: write %s: %w", method, writeErr)
	}

	select {
	case result := <-ch:
		if result.err != nil {
			return nil, fmt.Errorf("javlibrary: %s failed: %w", method, result.err)
		}
		return result.payload, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Call sends one tab-scoped DevTools command.
func (b *Browser) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return b.send(ctx, b.sessionID, method, params)
}

// Navigate opens url in the scraping tab and waits until loading completes.
func (b *Browser) Navigate(ctx context.Context, url string, timeout time.Duration) error {
	if _, err := b.Call(ctx, "Page.navigate", map[string]any{"url": url}); err != nil {
		return err
	}
	return b.waitForLoad(ctx, timeout)
}

func (b *Browser) waitForLoad(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		state, err := b.Evaluate(ctx, "document.readyState")
		if err == nil && strings.EqualFold(strings.TrimSpace(state), "complete") {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
	return errors.New("javlibrary: page did not finish loading")
}

// Evaluate runs a JavaScript expression and returns its value as text.
func (b *Browser) Evaluate(ctx context.Context, expression string) (string, error) {
	raw, err := b.Call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expression,
		"returnByValue": true,
		"awaitPromise":  true,
	})
	if err != nil {
		return "", err
	}
	var decoded struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return "", err
	}
	if decoded.ExceptionDetails != nil && decoded.ExceptionDetails.Text != "" {
		return "", errors.New(decoded.ExceptionDetails.Text)
	}
	switch value := decoded.Result.Value.(type) {
	case nil:
		return "", nil
	case string:
		return value, nil
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			return "", err
		}
		return string(encoded), nil
	}
}

// Close detaches from the tab and, unless asked to keep it, closes it. The
// operator's browser keeps running.
func (b *Browser) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	conn := b.conn
	targetID := b.targetID
	keepTab := b.keepTab
	launched := b.launched
	b.mu.Unlock()

	if targetID != "" && !keepTab {
		// Target.closeTarget is a browser-scoped command.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _ = b.send(ctx, "", "Target.closeTarget", map[string]any{"targetId": targetID})
		cancel()
	}
	if conn != nil {
		_ = conn.Close()
	}
	// Only a browser this package started is shut down; an attached operator
	// browser is left running.
	if launched != nil {
		launched.close()
	}
}

func (l *launchedBrowser) close() {
	if l == nil {
		return
	}
	if l.cmd != nil && l.cmd.Process != nil {
		_ = l.cmd.Process.Kill()
		_, _ = l.cmd.Process.Wait()
	}
	if l.release != nil {
		l.release()
		l.release = nil
	}
}

// ProbeEndpoint reports whether a browser accepts DevTools connections. It
// dials and closes immediately, which is what the settings UI needs.
func ProbeEndpoint(ctx context.Context, opts Options) error {
	endpoint, err := discoverEndpoint(opts)
	if err != nil {
		return err
	}
	dialer := websocket.Dialer{HandshakeTimeout: 8 * time.Second}
	conn, _, err := dialer.DialContext(ctx, endpoint, nil)
	if err != nil {
		return fmt.Errorf("javlibrary: %w", err)
	}
	_ = conn.Close()
	return nil
}
