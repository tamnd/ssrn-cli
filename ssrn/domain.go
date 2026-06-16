package ssrn

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/tamnd/any-cli/kit"
	"github.com/tamnd/any-cli/kit/errs"
)

// domain.go exposes ssrn as a kit Domain: a driver that a multi-domain
// host (ant) enables with a single blank import,
//
//	import _ "github.com/tamnd/ssrn-cli/ssrn"
//
// The init below registers it; the host then dereferences ssrn:// URIs by
// routing to the operations Register installs. The same Domain also builds the
// standalone ssrn binary (see cli.NewApp).
func init() { kit.Register(Domain{}) }

// Domain is the ssrn driver. It carries no state; the per-run client is
// built by the factory Register hands kit.
type Domain struct{}

// Info describes the scheme, the hostnames a pasted link is matched against, and
// the identity reused for the binary's help and version.
func (Domain) Info() kit.DomainInfo {
	return kit.DomainInfo{
		Scheme: "ssrn",
		Hosts:  []string{Host, "papers.ssrn.com"},
		Identity: kit.Identity{
			Binary: "ssrn",
			Short:  "Search SSRN preprints and working papers",
			Long: `ssrn reads SSRN preprint metadata and returns structured records.

SSRN (ssrn.com) is a repository for preprints in economics, law, finance, and
social science. This client scrapes public paper pages and search results.
No API key required.

Quick start:
  ssrn search "machine learning"       search papers
  ssrn paper 4444444                   show paper by ID
  ssrn recent                          recently posted papers
  ssrn recent --subject finance        recent finance papers`,
			Site: Host,
			Repo: "https://github.com/tamnd/ssrn-cli",
		},
	}
}

// Register installs the client factory and every operation onto app.
func (Domain) Register(app *kit.App) {
	app.SetClient(newClient)

	kit.Handle(app, kit.OpMeta{
		Name:    "search",
		Group:   "discover",
		Summary: "Search SSRN for papers matching a query",
		Args:    []kit.Arg{{Name: "query", Help: "search query"}},
	}, searchPapers)

	kit.Handle(app, kit.OpMeta{
		Name:     "paper",
		Group:    "read",
		Single:   true,
		Resolver: true,
		URIType:  "paper",
		Summary:  "Show a paper by its SSRN abstract ID",
		Args:     []kit.Arg{{Name: "id", Help: "SSRN abstract ID"}},
	}, getPaper)

	kit.Handle(app, kit.OpMeta{
		Name:    "recent",
		Group:   "discover",
		Summary: "List recently posted papers",
		Args:    []kit.Arg{{Name: "limit", Help: "max papers", Optional: true}},
	}, recentPapers)

	// Fallback scaffold op: raw page navigation
	kit.Handle(app, kit.OpMeta{
		Name:     "page",
		Group:    "read",
		Single:   true,
		Resolver: true,
		URIType:  "page",
		Summary:  "Fetch a raw page by path",
		Args:     []kit.Arg{{Name: "ref", Help: "page path or URL"}},
	}, getPage)
}

// newClient builds the client from the host-resolved config.
func newClient(_ context.Context, cfg kit.Config) (any, error) {
	c := NewClient()
	if cfg.UserAgent != "" {
		c.UserAgent = cfg.UserAgent
	}
	if cfg.Rate > 0 {
		c.Rate = cfg.Rate
	}
	if cfg.Retries > 0 {
		c.Retries = cfg.Retries
	}
	if cfg.Timeout > 0 {
		c.HTTP.Timeout = cfg.Timeout
	}
	return c, nil
}

// --- input structs ---

type searchInput struct {
	Query  string  `kit:"arg" help:"search query"`
	Limit  int     `kit:"flag,inherit" help:"max results" default:"25"`
	Client *Client `kit:"inject"`
}

type paperInput struct {
	ID     string  `kit:"arg" help:"SSRN abstract ID"`
	Client *Client `kit:"inject"`
}

type recentInput struct {
	Subject string  `kit:"flag" help:"subject area filter"`
	Limit   int     `kit:"flag,inherit" help:"max papers" default:"25"`
	Client  *Client `kit:"inject"`
}

type pageRef struct {
	Ref    string  `kit:"arg" help:"page path or URL"`
	Client *Client `kit:"inject"`
}

// --- handlers ---

func searchPapers(ctx context.Context, in searchInput, emit func(Paper) error) error {
	papers, err := in.Client.Search(ctx, in.Query, in.Limit)
	if err != nil {
		return mapErr(err)
	}
	for _, p := range papers {
		if err := emit(p); err != nil {
			return err
		}
	}
	return nil
}

func getPaper(ctx context.Context, in paperInput, emit func(*Paper) error) error {
	p, err := in.Client.GetPaper(ctx, in.ID)
	if err != nil {
		return mapErr(err)
	}
	return emit(p)
}

func recentPapers(ctx context.Context, in recentInput, emit func(Paper) error) error {
	papers, err := in.Client.RecentPapers(ctx, in.Subject, in.Limit)
	if err != nil {
		return mapErr(err)
	}
	for _, p := range papers {
		if err := emit(p); err != nil {
			return err
		}
	}
	return nil
}

func getPage(ctx context.Context, in pageRef, emit func(*Page) error) error {
	p, err := in.Client.GetPage(ctx, pagePath(in.Ref))
	if err != nil {
		return mapErr(err)
	}
	return emit(p)
}

// --- Resolver ---

var paperIDRE = regexp.MustCompile(`^\d+$`)

// Classify turns any accepted input into the canonical (type, id).
func (Domain) Classify(input string) (uriType, id string, err error) {
	input = strings.TrimSpace(input)
	// Numeric input is an abstract ID
	if paperIDRE.MatchString(input) {
		return "paper", input, nil
	}
	// URL: extract abstract_id query parameter if present
	if u, err := url.Parse(input); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		if aid := u.Query().Get("abstract_id"); aid != "" && paperIDRE.MatchString(aid) {
			return "paper", aid, nil
		}
		return "page", strings.Trim(u.Path, "/"), nil
	}
	id = strings.Trim(input, "/")
	if id == "" {
		return "", "", errs.Usage("unrecognized ssrn reference: %q", input)
	}
	return "page", id, nil
}

// Locate returns the live https URL for a (type, id).
func (Domain) Locate(uriType, id string) (string, error) {
	switch uriType {
	case "paper":
		return PapersURL + "/sol3/papers.cfm?abstract_id=" + id, nil
	case "page":
		return BaseURL + "/" + strings.Trim(id, "/"), nil
	}
	return "", errs.Usage("ssrn has no resource type %q", uriType)
}

// --- helpers ---

func pagePath(input string) string {
	input = strings.TrimSpace(input)
	if u, err := url.Parse(input); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		return strings.Trim(u.Path, "/")
	}
	return strings.Trim(input, "/")
}

func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrNotFound) {
		return errs.NotFound("%s", err.Error())
	}
	return err
}
