package aocd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

// WithHTTPClient replaces the underlying http.Client.
func WithHTTPClient(hc *http.Client) Option { return func(c *Client) { c.hc = hc } }

// WithoutCooldownWait makes Submit return a TooRecent result instead of sleeping
// and retrying when the server says an answer was submitted too recently.
func WithoutCooldownWait() Option { return func(c *Client) { c.waitOnCooldown = false } }

// New creates a Client.
func New(opts ...Option) (*Client, error) {
	c := &Client{
		baseURL:        defaultBaseURL,
		userAgent:      defaultUserAgent,
		hc:             &http.Client{Timeout: 30 * time.Second},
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
		c.token2id = map[string]string{}
		b, err := os.ReadFile(path)
		switch {
		case err == nil:
			if err := json.Unmarshal(b, &c.token2id); err != nil {
				return "", fmt.Errorf("aocd: reading %s: %w", path, err)
			}
		case !errors.Is(err, fs.ErrNotExist):
			return "", err
		}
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
	if err := writeFileAtomic(path, out); err != nil {
		return "", err
	}
	return owner, nil
}

// get performs a rate-limited GET with the session cookie.
func (c *Client) get(url, token string, followRedirects bool) (int, []byte, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return 0, nil, err
	}
	return c.do(req, token, followRedirects)
}

func (c *Client) post(url, token string, form string) (int, []byte, error) {
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(form))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.do(req, token, true)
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
