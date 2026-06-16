package ssrn

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			t.Error("request carried no User-Agent")
		}
		_, _ = w.Write([]byte("<html><body>SSRN paper</body></html>"))
	}))
	defer srv.Close()

	c := NewClient()
	c.Rate = 0

	body, err := c.Get(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "SSRN") {
		t.Errorf("body = %q, want to contain SSRN", body)
	}
}

func TestGetRetriesOn503(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("<html>recovered</html>"))
	}))
	defer srv.Close()

	c := NewClient()
	c.Rate = 0
	c.Retries = 5

	start := time.Now()
	body, err := c.Get(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "recovered") {
		t.Errorf("body = %q after retries", body)
	}
	if hits != 3 {
		t.Errorf("server saw %d hits, want 3", hits)
	}
	if time.Since(start) < 500*time.Millisecond {
		t.Error("retries did not back off")
	}
}

func TestNewClientDefaults(t *testing.T) {
	c := NewClient()
	if c == nil {
		t.Fatal("NewClient returned nil")
	}
	if c.UserAgent == "" {
		t.Error("UserAgent is empty")
	}
	if c.Rate <= 0 {
		t.Error("Rate should be > 0")
	}
}

func TestParseSearchHTML(t *testing.T) {
	html := `<html><body>
<a href="/sol3/papers.cfm?abstract_id=4444444">Machine Learning Paper</a>
<a href="/sol3/papers.cfm?abstract_id=5555555">Deep Learning Paper</a>
</body></html>`
	papers := parseSearchHTML([]byte(html), "machine learning", 10)
	if len(papers) != 2 {
		t.Errorf("got %d papers, want 2", len(papers))
	}
	if len(papers) > 0 && papers[0].ID != "4444444" {
		t.Errorf("first ID = %q, want 4444444", papers[0].ID)
	}
}

func TestParsePaperHTML(t *testing.T) {
	html := `<html><head><title>Machine Learning in Finance :: SSRN</title></head>
<body>
<h1>Machine Learning in Finance</h1>
<div class="abstract-text">This paper studies machine learning methods in finance.</div>
<span class="author">John Smith</span>
<span>1,234 downloads</span>
</body></html>`
	p := parsePaperHTML("4444444", "https://papers.ssrn.com/sol3/papers.cfm?abstract_id=4444444", []byte(html))
	if p.ID != "4444444" {
		t.Errorf("ID = %q, want 4444444", p.ID)
	}
	if p.Title == "" {
		t.Error("Title is empty")
	}
}

func TestGetNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := NewClient()
	c.Rate = 0
	c.Retries = 0

	_, err := c.Get(context.Background(), srv.URL)
	if err == nil {
		t.Fatal("expected error for 404, got nil")
	}
}

func TestErrConstants(t *testing.T) {
	if ErrNotFound == nil {
		t.Error("ErrNotFound is nil")
	}
}
