package wiki

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// AfterCommitFunc receives the wiki ID and sequence number of a committed change.
type AfterCommitFunc func(ctx context.Context, wikiID WikiID, seq int64) error

// Service holds the wiki's rules. Tools and hosts call it, and it calls the
// store. Every call names a wiki by slug, takes the caller from the context, and
// asks the Authorizer before it does anything.
//
// A Service is safe for concurrent use.
type Service struct {
	store       Store
	authorizer  Authorizer
	resolver    SourceResolver
	search      SearchProvider
	afterCommit AfterCommitFunc
	conventions string
	home        string
	limits      Limits
	schemas     schemas
}

// Options configures a Service.
type Options struct {
	// Authorizer decides what each caller may do. It is required. A host with one
	// trusted caller can pass AllowAll.
	Authorizer Authorizer
	// Resolver connects sources to a system the host owns. It is optional.
	Resolver SourceResolver
	// AfterCommit runs synchronously after Apply commits a new change, once for
	// the whole change. Concurrent calls may arrive out of sequence. Use Changes
	// to catch up after an interruption. The context is the caller's context.
	// A hook error adds an after_commit_failed warning to this response only.
	AfterCommit AfterCommitFunc
	// Conventions is the host's own guidance for agents, shown beside the
	// built-in guide. It is never read from wiki pages.
	Conventions string
	// Home is the slug of each wiki's home page: the short page of links that
	// Overview returns, so an agent has a way in before it searches. It is an
	// ordinary page that agents write and keep up. A wiki without one works
	// the same, and Overview says the page is missing. The default is
	// DefaultHome.
	Home string
	// Limits bound the size of a change and of what a read returns. Zero
	// fields take the defaults.
	Limits Limits
	// SearchProvider handles full-text page searches. If nil, the service
	// uses the wiki store's search. Writes always update the store's index.
	SearchProvider SearchProvider
}

// Limits bound what one change may hold and how much one read returns. A host
// sets them in Options. A zero field takes its default.
type Limits struct {
	// MaxOperations is the most operations in one change.
	MaxOperations int `json:"max_operations"`
	// MaxBodyBytes is the largest page body a change may write.
	MaxBodyBytes int `json:"max_body_bytes"`
	// ReadBodyBytes is the largest body Read returns whole. A larger one comes
	// back as the text before its first heading and an outline that gives the
	// size of each section, so an agent reads the sections it needs. A request
	// can still ask for the whole body.
	//
	// The default is DefaultReadBodyBytes. Set it to suit the agents that read
	// the wiki: lower for small context windows, higher when whole pages are
	// wanted. A negative value turns outlines off, so Read always returns the
	// whole body.
	ReadBodyBytes int `json:"read_body_bytes"`
	// HomeBodyBytes is the largest home page Overview returns whole. A larger
	// one is cut the way Read cuts a large page, and writing one brings a
	// warning. An agent reads the home page at the start of every session, so
	// the limit is low: the default is DefaultHomeBodyBytes. A negative value
	// means Overview always returns the whole home page.
	HomeBodyBytes int `json:"home_body_bytes"`
}

const (
	DefaultMaxOperations = 100
	DefaultMaxBodyBytes  = 256 << 10
	// DefaultHome is the slug of the home page unless a host sets Options.Home.
	DefaultHome = "home"
	// DefaultHomeBodyBytes is the largest home page Overview returns whole
	// unless a host sets Limits.HomeBodyBytes.
	DefaultHomeBodyBytes = 8 << 10

	maxTitleRunes       = 200
	maxSummaryRunes     = 500
	maxReasonRunes      = 1000
	maxNoteRunes        = 2000
	maxQuoteRunes       = 4000
	maxDescriptionRunes = 2000
	maxNameRunes        = 64
	maxListed           = 50
	maxKeyBytes         = 200
)

// AllowAll lets every authenticated caller do everything. It is for a host that
// has one trusted caller, such as a local runner. A call with no caller in its
// context is still refused.
var AllowAll Authorizer = AuthorizerFunc(func(context.Context, Principal, Wiki, Permission) error { return nil })

// New builds a Service on a store.
func New(store Store, options Options) (*Service, error) {
	if store == nil {
		return nil, errors.New("wiki: a service needs a store")
	}
	if options.Authorizer == nil {
		return nil, errors.New("wiki: a service needs an Authorizer; pass wiki.AllowAll when every caller is trusted")
	}
	if options.Limits.MaxOperations <= 0 {
		options.Limits.MaxOperations = DefaultMaxOperations
	}
	if options.Limits.MaxBodyBytes <= 0 {
		options.Limits.MaxBodyBytes = DefaultMaxBodyBytes
	}
	if options.Limits.ReadBodyBytes == 0 {
		options.Limits.ReadBodyBytes = DefaultReadBodyBytes
	}
	if options.Limits.HomeBodyBytes == 0 {
		options.Limits.HomeBodyBytes = DefaultHomeBodyBytes
	}
	home := strings.TrimSpace(options.Home)
	if home == "" {
		home = DefaultHome
	}
	if !ValidSlug(home) {
		return nil, fmt.Errorf("wiki: the home page %q is not a valid slug", home)
	}
	return &Service{
		home:        home,
		store:       store,
		authorizer:  options.Authorizer,
		resolver:    options.Resolver,
		search:      options.SearchProvider,
		afterCommit: options.AfterCommit,
		conventions: strings.TrimSpace(options.Conventions),
		limits:      options.Limits,
	}, nil
}

// Conventions returns the host's guidance for agents.
func (s *Service) Conventions() string { return s.conventions }

// Limits returns the limits in force, with defaults filled in.
func (s *Service) Limits() Limits { return s.limits }

// Authorize checks that the caller in ctx is authenticated and allowed to
// perform permission on the named wiki, without reading wiki content.
func (s *Service) Authorize(ctx context.Context, wiki string, permission Permission) error {
	_, err := s.open(ctx, wiki, permission)
	return err
}

// access is one authorized call: who is calling, and the wiki they may use.
type access struct {
	principal Principal
	wiki      Wiki
	store     WikiStore
	provider  SearchProvider
}

// open authenticates the caller, finds the wiki, and asks the Authorizer.
func (s *Service) open(ctx context.Context, wiki string, permission Permission) (access, error) {
	principal, err := PrincipalFrom(ctx)
	if err != nil {
		return access{}, err
	}
	if err := checkText("the actor", principal.Actor, 0); err != nil {
		return access{}, err
	}
	if err := checkText("the agent", principal.Agent, 0); err != nil {
		return access{}, err
	}
	wiki = strings.TrimSpace(wiki)
	if wiki == "" {
		return access{}, invalid("name the wiki to use")
	}
	if err := checkText("the wiki", wiki, 0); err != nil {
		return access{}, err
	}
	found, err := s.store.WikiBySlug(ctx, wiki)
	if HasCode(err, CodeNotFound) {
		return access{}, &Error{Code: CodeNotFound, Message: fmt.Sprintf("no wiki is named %q", wiki), Details: map[string]any{"wiki": wiki}}
	}
	if err != nil {
		return access{}, err
	}
	if err := s.authorizer.Authorize(ctx, principal, found, permission); err != nil {
		return access{}, err
	}
	return access{principal: principal, wiki: found, store: s.store.InWiki(found.ID), provider: s.search}, nil
}

// DefinePageKind adds a page kind to a wiki, or replaces the kind with the same
// name. It needs PermissionAdmin.
//
// Replacing a kind's schema does not touch existing pages. A page whose
// properties no longer fit is reported with a warning the next time it is
// edited, and must be fixed only when the edit changes its properties.
func (s *Service) DefinePageKind(ctx context.Context, wiki string, kind PageKind) error {
	in, err := s.open(ctx, wiki, PermissionAdmin)
	if err != nil {
		return err
	}
	kind.Name = strings.TrimSpace(kind.Name)
	if err := checkName("a page kind", kind.Name); err != nil {
		return err
	}
	kind.Description = strings.TrimSpace(kind.Description)
	if err := checkText("the description", kind.Description, maxDescriptionRunes); err != nil {
		return err
	}
	if kind.PropertiesSchema, err = cleanSchema("the properties schema", kind.PropertiesSchema); err != nil {
		return err
	}
	return in.store.PutPageKind(ctx, kind)
}

// DefineRelationType adds a relation type to a wiki, or replaces the type with
// the same name. It needs PermissionAdmin. The page kinds it names must already
// be defined.
func (s *Service) DefineRelationType(ctx context.Context, wiki string, relationType RelationType) error {
	in, err := s.open(ctx, wiki, PermissionAdmin)
	if err != nil {
		return err
	}
	relationType.Name = strings.TrimSpace(relationType.Name)
	if err := checkName("a relation type", relationType.Name); err != nil {
		return err
	}
	relationType.Description = strings.TrimSpace(relationType.Description)
	if err := checkText("the description", relationType.Description, maxDescriptionRunes); err != nil {
		return err
	}
	relationType.InverseLabel = strings.TrimSpace(relationType.InverseLabel)
	if relationType.InverseLabel != "" {
		if relationType.Symmetric {
			return invalid("a symmetric relation reads the same from both ends, so it has no inverse label")
		}
		if err := checkName("an inverse label", relationType.InverseLabel); err != nil {
			return err
		}
	}
	kinds, err := in.store.PageKinds(ctx)
	if err != nil {
		return err
	}
	known := make([]string, len(kinds))
	for i, kind := range kinds {
		known[i] = kind.Name
	}
	for _, list := range []*[]string{&relationType.FromKinds, &relationType.ToKinds} {
		var named []string
		for _, kind := range *list {
			kind = strings.TrimSpace(kind)
			if !slices.Contains(known, kind) {
				return &Error{
					Code:    CodeValidationFailed,
					Message: fmt.Sprintf("relation type %q names the page kind %q, which this wiki has not defined", relationType.Name, kind),
					Details: map[string]any{"kind": kind, "kinds": known},
				}
			}
			if !slices.Contains(named, kind) {
				named = append(named, kind)
			}
		}
		*list = named
	}
	if relationType.PropertiesSchema, err = cleanSchema("the properties schema", relationType.PropertiesSchema); err != nil {
		return err
	}
	return in.store.PutRelationType(ctx, relationType)
}

// checkName checks the name of a page kind or a relation type: lower-case
// letters, digits, _ and -, beginning with a letter, as in "jv_partner".
func checkName(what, name string) error {
	ok := name != "" && len(name) <= maxNameRunes && name[0] >= 'a' && name[0] <= 'z'
	for i := 0; ok && i < len(name); i++ {
		c := name[i]
		ok = (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
	}
	if !ok {
		return invalid(`%q cannot name %s. A name is made of lower-case letters, digits, _ and -, begins with a letter, and has at most %d characters, such as "jv_partner"`, name, what, maxNameRunes)
	}
	return nil
}

// checkText refuses text the databases cannot hold, and text that is too long.
// A maxRunes of zero means no limit on length.
func checkText(what, value string, maxRunes int) error {
	if !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
		return invalid("%s holds bytes that are not text", what)
	}
	if n := utf8.RuneCountInString(value); maxRunes > 0 && n > maxRunes {
		return &Error{
			Code:    CodeLimitExceeded,
			Message: fmt.Sprintf("%s is %d characters long, and the limit is %d", what, n, maxRunes),
			Details: map[string]any{"size": n, "limit": maxRunes},
		}
	}
	return nil
}

// oneLine trims text and turns every run of spaces and line breaks into one
// space.
func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// clean puts new page content into the form the wiki stores, and refuses
// content it cannot hold. Titles, summaries, aliases and tags become single
// lines. Tags become lower case. An alias that repeats the title or another
// alias is dropped, and so is a repeated tag. Callers clean incoming
// properties separately so stored properties do not incur an input limit.
func (s *Service) clean(content Content) (Content, error) {
	content.Title = oneLine(content.Title)
	if content.Title == "" {
		return Content{}, invalid("a page needs a title")
	}
	if err := checkText("the title", content.Title, maxTitleRunes); err != nil {
		return Content{}, err
	}
	content.Summary = oneLine(content.Summary)
	if err := checkText("the summary", content.Summary, maxSummaryRunes); err != nil {
		return Content{}, err
	}

	var aliases []string
	names := map[string]bool{NormalizeName(content.Title): true}
	for _, alias := range content.Aliases {
		alias = oneLine(alias)
		normalized := NormalizeName(alias)
		if normalized == "" || names[normalized] {
			continue
		}
		if err := checkText("an alias", alias, maxTitleRunes); err != nil {
			return Content{}, err
		}
		names[normalized] = true
		aliases = append(aliases, alias)
	}
	if len(aliases) > maxListed {
		return Content{}, tooMany("aliases", len(aliases))
	}
	content.Aliases = aliases

	var tags []string
	for _, tag := range content.Tags {
		tag = strings.ToLower(oneLine(tag))
		if tag == "" || slices.Contains(tags, tag) {
			continue
		}
		if err := checkText("a tag", tag, maxNameRunes); err != nil {
			return Content{}, err
		}
		tags = append(tags, tag)
	}
	if len(tags) > maxListed {
		return Content{}, tooMany("tags", len(tags))
	}
	content.Tags = tags

	if err := checkText("the body", content.Body, 0); err != nil {
		return Content{}, err
	}
	if len(content.Body) > s.limits.MaxBodyBytes {
		return Content{}, &Error{
			Code:    CodeLimitExceeded,
			Message: fmt.Sprintf("the body is %d bytes, and the limit is %d. Split the page into several pages that link to each other", len(content.Body), s.limits.MaxBodyBytes),
			Details: map[string]any{"size": len(content.Body), "limit": s.limits.MaxBodyBytes},
		}
	}
	return content, nil
}

func tooMany(what string, count int) error {
	return &Error{
		Code:    CodeLimitExceeded,
		Message: fmt.Sprintf("a page has at most %d %s, and this one has %d", maxListed, what, count),
		Details: map[string]any{"size": count, "limit": maxListed},
	}
}
