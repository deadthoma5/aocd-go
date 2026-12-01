package aocd

import "sync"

var (
	defaultOnce   sync.Once
	defaultClient *Client
	defaultErr    error
)

// Default returns the shared Client used by the package-level functions. It is
// configured from the environment (AOC_SESSION, AOCD_DIR, AOCD_CONFIG_DIR) and
// ~/.config/aocd, exactly like the Python aocd.
func Default() (*Client, error) {
	defaultOnce.Do(func() { defaultClient, defaultErr = New() })
	return defaultClient, defaultErr
}

// Input returns the puzzle input using the default Client. See Client.Input.
func Input(year, day int) (string, error) {
	c, err := Default()
	if err != nil {
		return "", err
	}
	return c.Input(year, day)
}

// Submit submits an answer using the default Client. See Client.Submit.
func Submit(year, day int, part Part, answer any) (Result, error) {
	c, err := Default()
	if err != nil {
		return Result{}, err
	}
	return c.Submit(year, day, part, answer)
}

// Answer returns an accepted answer using the default Client. See Client.Answer.
func Answer(year, day int, part Part) (string, error) {
	c, err := Default()
	if err != nil {
		return "", err
	}
	return c.Answer(year, day, part)
}
