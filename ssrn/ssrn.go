// Package ssrn is the library behind the ssrn command line: the HTTP client,
// request shaping, and typed data models for SSRN (Social Science Research Network).
//
// SSRN (ssrn.com) hosts preprints in economics, law, finance, and social science.
// The site offers a public search API via Algolia. Paper abstract pages are scraped
// via HTML when the API does not return full metadata.
package ssrn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DefaultUserAgent identifies the client to SSRN.
const DefaultUserAgent = "ssrn/dev (+https://github.com/tamnd/ssrn-cli)"

// Host is the SSRN hostname.
const Host = "ssrn.com"

// BaseURL is the root every request is built from.
const BaseURL = "https://" + Host

// PapersURL is the SSRN papers host.
const PapersURL = "https://papers.ssrn.com"

// ErrNotFound is returned when a paper is not found.
var ErrNotFound = errors.New("not found")

// Paper represents an SSRN paper.
type Paper struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Authors   string `json:"authors"`
	Abstract  string `json:"abstract"`
	Downloads int    `json:"downloads"`
	Date      string `json:"date"`
	URL       string `json:"url"`
}

// Page is the record type for raw page navigation (scaffold fallback).
type Page struct {
	ID    string `json:"id" kit:"id"`
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty" kit:"body"`
}

// searchResult is the Algolia/SSRN search response.
type searchResult struct {
	Hits []struct {
		ObjectID     string   `json:"objectID"`
		Title        string   `json:"title"`
		Authors      []string `json:"authors"`
		AbstractText string   `json:"abstractText"`
		Downloads    int      `json:"downloads"`
		DatePosted   string   `json:"datePosted"`
	} `json:"hits"`
	NbHits int `json:"nbHits"`
}

// Client talks to SSRN.
type Client struct {
	HTTP      *http.Client
	UserAgent string
	// Rate is the minimum gap between requests. Zero means no pacing.
	Rate    time.Duration
	Retries int

	last time.Time
}

// NewClient returns a Client with sensible defaults.
func NewClient() *Client {
	return &Client{
		HTTP:      &http.Client{Timeout: 30 * time.Second},
		UserAgent: DefaultUserAgent,
		Rate:      300 * time.Millisecond,
		Retries:   3,
	}
}

// Search searches SSRN for papers matching query.
func (c *Client) Search(ctx context.Context, query string, limit int) ([]Paper, error) {
	if limit <= 0 {
		limit = 25
	}
	// SSRN uses Algolia for search; the public endpoint can be probed from the site.
	// Fallback: use the search results page and scrape it.
	u := fmt.Sprintf("%s/sol3/results.cfm?form_name=journalBrowse&txtBox=%s&sniff=1",
		PapersURL, url.QueryEscape(query))
	body, err := c.Get(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("search %q: %w", query, err)
	}
	// Try JSON endpoint
	jsonURL := fmt.Sprintf("%s/search/json/?query=%s&start=0&count=%d",
		PapersURL, url.QueryEscape(query), limit)
	if jbody, jerr := c.Get(ctx, jsonURL); jerr == nil {
		if papers, err := parseSearchJSON(jbody, limit); err == nil && len(papers) > 0 {
			return papers, nil
		}
	}
	// Fall back to HTML scraping
	return parseSearchHTML(body, query, limit), nil
}

// GetPaper fetches a paper's metadata by ID.
func (c *Client) GetPaper(ctx context.Context, id string) (*Paper, error) {
	id = strings.TrimSpace(id)
	u := fmt.Sprintf("%s/sol3/papers.cfm?abstract_id=%s", PapersURL, url.QueryEscape(id))
	body, err := c.Get(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("paper %q: %w", id, err)
	}
	p := parsePaperHTML(id, u, body)
	return p, nil
}

// RecentPapers returns recently posted papers, optionally filtered by subject.
func (c *Client) RecentPapers(ctx context.Context, subject string, limit int) ([]Paper, error) {
	if limit <= 0 {
		limit = 25
	}
	var u string
	if subject != "" {
		u = fmt.Sprintf("%s/sol3/results.cfm?form_name=journalBrowse&netsec=%s&sniff=1",
			PapersURL, url.QueryEscape(subject))
	} else {
		u = fmt.Sprintf("%s/sol3/results.cfm?form_name=journalBrowse&start=0&count=%d&sniff=1",
			PapersURL, limit)
	}
	body, err := c.Get(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("recent papers: %w", err)
	}
	return parseSearchHTML(body, "", limit), nil
}

// GetPage fetches one page by its path (scaffold fallback).
func (c *Client) GetPage(ctx context.Context, path string) (*Page, error) {
	path = strings.Trim(path, "/")
	u := BaseURL + "/" + path
	body, err := c.Get(ctx, u)
	if err != nil {
		return nil, err
	}
	return &Page{ID: path, URL: u, Title: path, Body: pageText(body)}, nil
}

// PageLinks fetches a page and returns linked pages as stubs.
func (c *Client) PageLinks(ctx context.Context, path string, limit int) ([]*Page, error) {
	path = strings.Trim(path, "/")
	body, err := c.Get(ctx, BaseURL+"/"+path)
	if err != nil {
		return nil, err
	}
	var out []*Page
	seen := map[string]bool{}
	for _, p := range linkPaths(body) {
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, &Page{ID: p, URL: BaseURL + "/" + p})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// Get fetches url and returns the body.
func (c *Client) Get(ctx context.Context, rawURL string) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt <= c.Retries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff(attempt)):
			}
		}
		body, retry, err := c.do(ctx, rawURL)
		if err == nil {
			return body, nil
		}
		lastErr = err
		if !retry {
			return nil, err
		}
	}
	return nil, fmt.Errorf("get %s: %w", rawURL, lastErr)
}

func (c *Client) do(ctx context.Context, rawURL string) ([]byte, bool, error) {
	c.pace()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "text/html,application/json,*/*;q=0.9")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return nil, false, ErrNotFound
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, true, fmt.Errorf("http 429")
	}
	if resp.StatusCode >= 500 {
		return nil, true, fmt.Errorf("http %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("http %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, true, err
	}
	return b, false, nil
}

func (c *Client) pace() {
	if c.Rate <= 0 {
		return
	}
	if wait := c.Rate - time.Since(c.last); wait > 0 {
		time.Sleep(wait)
	}
	c.last = time.Now()
}

func backoff(attempt int) time.Duration {
	d := time.Duration(attempt) * 500 * time.Millisecond
	if d > 5*time.Second {
		d = 5 * time.Second
	}
	return d
}

// parseSearchJSON tries to decode an SSRN JSON search response.
func parseSearchJSON(body []byte, limit int) ([]Paper, error) {
	var resp searchResult
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, err
	}
	var out []Paper
	for _, h := range resp.Hits {
		if len(out) >= limit {
			break
		}
		out = append(out, Paper{
			ID:        h.ObjectID,
			Title:     h.Title,
			Authors:   strings.Join(h.Authors, ", "),
			Abstract:  truncate(h.AbstractText, 300),
			Downloads: h.Downloads,
			Date:      h.DatePosted,
			URL:       PapersURL + "/sol3/papers.cfm?abstract_id=" + h.ObjectID,
		})
	}
	return out, nil
}

var (
	hrefRE     = regexp.MustCompile(`href="(/[^":#?]+)"`)
	tagRE      = regexp.MustCompile(`<[^>]+>`)
	// SSRN abstract page patterns
	titleTagRE  = regexp.MustCompile(`(?i)<title[^>]*>([^<]+)</title>`)
	abstractRE  = regexp.MustCompile(`(?s)class="abstract-text[^"]*"[^>]*>(.*?)</div>`)
	authorsRE   = regexp.MustCompile(`(?i)class="author[^"]*"[^>]*>([^<]+)<`)
	dlCountRE   = regexp.MustCompile(`(\d[\d,]*)\s*(?:downloads|Downloads)`)
	paperLinkRE = regexp.MustCompile(`/sol3/papers\.cfm\?abstract_id=(\d+)`)
	paperTitleScrapeRE = regexp.MustCompile(`(?i)<h1[^>]*>([^<]+)</h1>`)
)

// parseSearchHTML extracts paper stubs from SSRN search result HTML.
func parseSearchHTML(body []byte, _ string, limit int) []Paper {
	s := string(body)
	var out []Paper
	seen := map[string]bool{}
	matches := paperLinkRE.FindAllStringSubmatch(s, -1)
	for _, m := range matches {
		id := m[1]
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, Paper{
			ID:  id,
			URL: PapersURL + "/sol3/papers.cfm?abstract_id=" + id,
		})
		if len(out) >= limit {
			break
		}
	}
	return out
}

// parsePaperHTML extracts paper metadata from an SSRN abstract page.
func parsePaperHTML(id, u string, body []byte) *Paper {
	s := string(body)
	p := &Paper{ID: id, URL: u}

	if m := paperTitleScrapeRE.FindStringSubmatch(s); len(m) > 1 {
		p.Title = strings.TrimSpace(stripTags(m[1]))
	}
	if p.Title == "" {
		if m := titleTagRE.FindStringSubmatch(s); len(m) > 1 {
			p.Title = strings.TrimSpace(m[1])
			// Remove " :: SSRN" suffix if present
			if idx := strings.LastIndex(p.Title, " :: "); idx > 0 {
				p.Title = p.Title[:idx]
			}
		}
	}

	if m := abstractRE.FindStringSubmatch(s); len(m) > 1 {
		p.Abstract = truncate(strings.TrimSpace(stripTags(m[1])), 500)
	}

	var authors []string
	for _, m := range authorsRE.FindAllStringSubmatch(s, 10) {
		a := strings.TrimSpace(m[1])
		if a != "" && !strings.Contains(a, "class=") {
			authors = append(authors, a)
		}
	}
	p.Authors = strings.Join(authors, ", ")

	if m := dlCountRE.FindStringSubmatch(s); len(m) > 1 {
		n, _ := strconv.Atoi(strings.ReplaceAll(m[1], ",", ""))
		p.Downloads = n
	}

	return p
}

func linkPaths(body []byte) []string {
	var out []string
	for _, m := range hrefRE.FindAllSubmatch(body, -1) {
		if p := strings.Trim(string(m[1]), "/"); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func pageText(body []byte) string {
	s := strings.Join(strings.Fields(tagRE.ReplaceAllString(string(body), " ")), " ")
	if len(s) > 500 {
		s = s[:500]
	}
	return s
}

func stripTags(s string) string {
	return strings.Join(strings.Fields(tagRE.ReplaceAllString(s, " ")), " ")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
