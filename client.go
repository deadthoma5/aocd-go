package aocd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultBaseURL   = "https://adventofcode.com"
	defaultUserAgent = "aocd-go"
)

// Client fetches puzzle inputs and submits answers. It shares its token and
// on-disk cache layout with the Python aocd package, so both can use the same
// ~/.config/aocd directory. Create one with New, or use the package-level
// functions, which use a default Client.
type Client struct {
	dataDir        string
	configDir      string
	token          string
	baseURL        string
	userAgent      string
	hc             *http.Client
	getTimeout     time.Duration // limit for GETs; 0 when the user supplied hc
	postTimeout    time.Duration // limit for answer POSTs; 0 means none
	waitOnCooldown bool

	sleep func(time.Duration)
	now   func() time.Time
	rl    rateLimiter

	mu       sync.Mutex
	token2id map[string]string
}

// Option configures a Client.
type Option func(*Client)

// WithToken uses this session token instead of AOC_SESSION or the token file.
func WithToken(token string) Option { return func(c *Client) { c.token = strings.TrimSpace(token) } }

// WithDataDir sets the cache directory (default: $AOCD_DIR or ~/.config/aocd).
func WithDataDir(dir string) Option { return func(c *Client) { c.dataDir = dir } }

// WithConfigDir sets where the token files live (default: $AOCD_CONFIG_DIR or the data dir).
func WithConfigDir(dir string) Option { return func(c *Client) { c.configDir = dir } }

// WithUserAgent sets the User-Agent header. Advent of Code asks automated clients
// to say who they are, for example "github.com/you/repo by you@example.com".
func WithUserAgent(ua string) Option { return func(c *Client) { c.userAgent = ua } }

// WithBaseURL points the client at another server. Meant for tests.
func WithBaseURL(u string) Option { return func(c *Client) { c.baseURL = strings.TrimRight(u, "/") } }

// WithHTTPClient replaces the underlying http.Client. Its own Timeout then
// applies to every request, including answer submissions, so leave it unset or
// generous: a POST cut short after the server judged the answer loses the reply.
// A nil hc is ignored.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.hc, c.getTimeout, c.postTimeout = hc, 0, 0
		}
	}
}

// WithPostTimeout limits how long an answer submission may take (default 2
// minutes; 0 means no limit). Keep it generous: if the limit hits after the server
// received the answer, the reply is lost. aocd then records the attempt as an
// unknown result and refuses to resend that answer until you check the website.
func WithPostTimeout(d time.Duration) Option { return func(c *Client) { c.postTimeout = d } }

// WithoutCooldownWait makes Submit return a TooRecent result instead of sleeping
// and retrying when the server says an answer was submitted too recently.
func WithoutCooldownWait() Option { return func(c *Client) { c.waitOnCooldown = false } }

// New creates a Client.
func New(opts ...Option) (*Client, error) {
	// The http.Client has no overall Timeout; GETs and POSTs get their own limits
	// (getTimeout, postTimeout) through their request contexts.
	c := &Client{
		baseURL:        defaultBaseURL,
		userAgent:      defaultUserAgent,
		hc:             &http.Client{},
		getTimeout:     30 * time.Second,
		postTimeout:    2 * time.Minute,
		waitOnCooldown: true,
		sleep:          time.Sleep,
		now:            time.Now,
	}
	c.rl = rateLimiter{cooloff: 160 * time.Millisecond}
	for _, o := range opts {
		o(c)
	}
	if c.dataDir == "" {
		if env := os.Getenv("AOCD_DIR"); env != "" {
			c.dataDir = expandHome(env)
		} else {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			c.dataDir = filepath.Join(home, ".config", "aocd")
		}
	}
	if c.configDir == "" {
		if env := os.Getenv("AOCD_CONFIG_DIR"); env != "" {
			c.configDir = expandHome(env)
		} else {
			c.configDir = c.dataDir
		}
	}
	return c, nil
}

// sessionToken finds the token: explicit option, then AOC_SESSION, then the token file.
func (c *Client) sessionToken() (string, error) {
	if c.token != "" {
		return c.token, nil
	}
	if env := strings.TrimSpace(os.Getenv("AOC_SESSION")); env != "" {
		return env, nil
	}
	b, err := os.ReadFile(filepath.Join(c.configDir, "token"))
	if err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			return f[0], nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return "", ErrMissingToken
}

// userID maps a token to its stable owner id (like "github.name.123456"), which
// keys the cache so it survives token refreshes. Unknown tokens are looked up
// on /settings once and remembered in token2id.json.
func (c *Client) userID(token string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	path := filepath.Join(c.configDir, "token2id.json")
	if c.token2id == nil {
		m := map[string]string{}
		b, err := os.ReadFile(path)
		switch {
		case err == nil:
			// On error c.token2id stays nil, so the file is read again next time.
			if err := json.Unmarshal(b, &m); err != nil {
				return "", fmt.Errorf("aocd: reading %s: %w", path, err)
			}
			if m == nil { // the file held "null"
				m = map[string]string{}
			}
		case !errors.Is(err, fs.ErrNotExist):
			return "", err
		}
		c.token2id = m
	}
	if id, ok := c.token2id[token]; ok {
		return id, nil
	}
	status, body, err := c.get(c.baseURL+"/settings", token, false)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", ErrDeadToken
	}
	owner, err := parseOwner(body)
	if err != nil {
		return "", err
	}
	c.token2id[token] = owner
	out, err := json.MarshalIndent(c.token2id, "", "  ")
	if err != nil {
		return "", err
	}
	// The file holds session tokens, so keep it private to the user.
	if err := writeFileAtomic(path, out, 0o600); err != nil {
		return "", err
	}
	return owner, nil
}

// get performs a rate-limited GET with the session cookie.
func (c *Client) get(url, token string, followRedirects bool) (int, []byte, error) {
	ctx := context.Background()
	if c.getTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.getTimeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, nil, err
	}
	return c.do(req, token, followRedirects)
}

// post sends a form without following redirects, limited by postTimeout. sent reports whether the request may have reached the server (its
// headers were written), even when err is not nil.
func (c *Client) post(url, token string, form string) (status int, body []byte, sent bool, err error) {
	ctx := context.Background()
	if c.postTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.postTimeout)
		defer cancel()
	}
	var wrote atomic.Bool
	trace := &httptrace.ClientTrace{WroteHeaders: func() { wrote.Store(true) }}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace),
		http.MethodPost, url, strings.NewReader(form))
	if err != nil {
		return 0, nil, false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	status, body, err = c.do(req, token, false)
	return status, body, wrote.Load(), err
}

func (c *Client) do(req *http.Request, token string, followRedirects bool) (int, []byte, error) {
	req.Header.Set("User-Agent", c.userAgent)
	if token != "" {
		req.Header.Set("Cookie", "session="+token)
	}
	hc := *c.hc
	if !followRedirects {
		hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	c.rl.wait(c.now, c.sleep)
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, body, err
}

// rateLimiter slows down bursts: the 5th request within 3 seconds waits 160ms,
// doubling on each repeat up to 10s. The same policy as the Python aocd, which
// was added at the request of AoC's author.
type rateLimiter struct {
	mu      sync.Mutex
	hist    [4]time.Time
	idx     int
	cooloff time.Duration
}

func (r *rateLimiter) wait(now func() time.Time, sleep func(time.Duration)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t := now()
	if t.Sub(r.hist[r.idx]) < 3*time.Second {
		sleep(r.cooloff)
		r.cooloff = min(r.cooloff*2, 10*time.Second)
	}
	r.hist[r.idx] = t
	r.idx = (r.idx + 1) % len(r.hist)
}
