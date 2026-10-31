package websearch

import (
	"bytes"
	"errors"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

func parseDuckDuckGo(data []byte) ([]Result, error) {
	page := strings.ToLower(string(data))
	if strings.Contains(page, "anomaly.js") || strings.Contains(page, "anomaly-modal") {
		return nil, errors.New("search blocked by a bot challenge; configure Tavily, Serper, or SearXNG")
	}
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("cannot parse search page")
	}
	var results []Result
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && hasClass(n, "result") {
			var result Result
			var visit func(*html.Node)
			visit = func(child *html.Node) {
				if child.Type == html.ElementNode && hasClass(child, "result__a") {
					result.Title = nodeText(child)
					for _, a := range child.Attr {
						if a.Key == "href" {
							result.URL = duckDuckGoURL(a.Val)
						}
					}
				}
				if child.Type == html.ElementNode && hasClass(child, "result__snippet") {
					result.Snippet = nodeText(child)
				}
				for c := child.FirstChild; c != nil; c = c.NextSibling {
					visit(c)
				}
			}
			visit(n)
			if result.URL != "" {
				results = append(results, result)
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if len(results) == 0 && !strings.Contains(page, "no-results") && !strings.Contains(page, "no results found") {
		return nil, errors.New("unrecognized search page; configure Tavily, Serper, or SearXNG")
	}
	return results, nil
}

func hasClass(n *html.Node, name string) bool {
	for _, attr := range n.Attr {
		if attr.Key == "class" {
			for _, value := range strings.Fields(attr.Val) {
				if value == name {
					return true
				}
			}
		}
	}
	return false
}

func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.TextNode {
			b.WriteString(node.Data)
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func duckDuckGoURL(raw string) string {
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.Hostname() == "duckduckgo.com" || strings.HasSuffix(u.Hostname(), ".duckduckgo.com") || u.Host == "" {
		return u.Query().Get("uddg")
	}
	return raw
}
