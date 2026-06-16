package ssrn

import (
	"testing"

	"github.com/tamnd/any-cli/kit"
)

// These tests are offline: they exercise the URI driver's pure string functions
// and the host wiring (mint, body, resolve), which need no network. The client's
// HTTP behaviour is covered in ssrn_test.go.

func TestDomainInfo(t *testing.T) {
	info := Domain{}.Info()
	if info.Scheme != "ssrn" {
		t.Errorf("Scheme = %q, want ssrn", info.Scheme)
	}
	if len(info.Hosts) == 0 || info.Hosts[0] != Host {
		t.Errorf("Hosts = %v, want [%s]", info.Hosts, Host)
	}
	if info.Identity.Binary != "ssrn" {
		t.Errorf("Identity.Binary = %q, want ssrn", info.Identity.Binary)
	}
	if Host != "ssrn.com" {
		t.Errorf("Host = %q, want ssrn.com", Host)
	}
}

func TestClassify(t *testing.T) {
	cases := []struct{ in, typ, id string }{
		{"4444444", "paper", "4444444"},
		{"https://papers.ssrn.com/sol3/papers.cfm?abstract_id=4444444", "paper", "4444444"},
		{"/about/", "page", "about"},
		{"https://ssrn.com/team/contact", "page", "team/contact"},
	}
	for _, tc := range cases {
		typ, id, err := Domain{}.Classify(tc.in)
		if err != nil || typ != tc.typ || id != tc.id {
			t.Errorf("Classify(%q) = (%q, %q, %v), want (%q, %q, nil)",
				tc.in, typ, id, err, tc.typ, tc.id)
		}
	}
}

func TestLocate(t *testing.T) {
	got, err := Domain{}.Locate("paper", "4444444")
	want := "https://papers.ssrn.com/sol3/papers.cfm?abstract_id=4444444"
	if err != nil || got != want {
		t.Errorf("Locate(paper) = (%q, %v), want (%q, nil)", got, err, want)
	}

	got, err = Domain{}.Locate("page", "about")
	want = "https://ssrn.com/about"
	if err != nil || got != want {
		t.Errorf("Locate(page) = (%q, %v), want (%q, nil)", got, err, want)
	}
}

func TestHostWiring(t *testing.T) {
	h, err := kit.Open()
	if err != nil {
		t.Fatal(err)
	}

	p := &Page{ID: "sol3/about", URL: "https://" + Host + "/sol3/about", Title: "About", Body: "SSRN about page."}
	u, err := h.Mint(p)
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}
	if want := "ssrn://page/sol3/about"; u.String() != want {
		t.Errorf("Mint = %q, want %q", u.String(), want)
	}

	if body, ok := h.Body(p); !ok || body == "" {
		t.Errorf("Body = (%q, %v), want non-empty", body, ok)
	}

	got, err := h.ResolveOn("ssrn", "4444444")
	if err != nil || got.String() != "ssrn://paper/4444444" {
		t.Errorf("ResolveOn(ssrn, 4444444) = (%q, %v), want ssrn://paper/4444444", got.String(), err)
	}
}
