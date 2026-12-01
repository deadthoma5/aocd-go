package aocd

import (
	"bytes"
	"strings"

	"golang.org/x/net/html"
)

func parseHTML(body []byte) *html.Node {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		// html.Parse only fails on reader errors, which a bytes.Reader never has.
		return &html.Node{}
	}
	return doc
}

func isElement(n *html.Node, tag string) bool {
	return n.Type == html.ElementNode && n.Data == tag
}

// findAll returns every element named tag, in document order.
func findAll(n *html.Node, tag string) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if isElement(n, tag) {
			out = append(out, n)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return out
}

func findFirst(n *html.Node, tag string) *html.Node {
	if all := findAll(n, tag); len(all) > 0 {
		return all[0]
	}
	return nil
}

// textOf concatenates all text beneath n.
func textOf(n *html.Node) string {
	if n == nil {
		return ""
	}
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			sb.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return sb.String()
}

func attrOf(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// parseOwner extracts "authsource.username.userid" from the /settings page.
func parseOwner(body []byte) (string, error) {
	doc := parseHTML(body)
	code := findFirst(doc, "code")
	if code == nil {
		return "", ErrDeadToken
	}
	parts := strings.Split(textOf(code), "-")
	if len(parts) < 2 {
		return "", ErrDeadToken
	}
	userID := parts[1]
	authSource, username := "unknown", "unknown"
	for _, span := range findAll(doc, "span") {
		txt := textOf(span)
		if strings.HasPrefix(txt, "Link to ") {
			src := txt[len("Link to "):]
			src = strings.Replace(src, "https://twitter.com/", "twitter/", 1)
			src = strings.Replace(src, "https://github.com/", "github/", 1)
			src = strings.Replace(src, "https://www.reddit.com/u/", "reddit/", 1)
			before, after, found := strings.Cut(src, "/")
			if !found {
				authSource, username = "unknown", "unknown"
			} else {
				authSource, username = before, after
			}
		} else if img := findFirst(span, "img"); img != nil {
			if strings.Contains(attrOf(img, "src"), "googleusercontent.com") {
				authSource = "google"
				username = txt
				break
			}
		}
	}
	return authSource + "." + username + "." + userID, nil
}
