package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/user"
	"slices"
	"strings"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mhpenta/wikidb/jsonobj"
	"github.com/mhpenta/wikidb/store/postgres"
	"github.com/mhpenta/wikidb/store/sqlite"
	"github.com/mhpenta/wikidb/wiki"
	"github.com/mhpenta/wikidb/wikimcp"
	"github.com/mhpenta/wikidb/wikitools"
)

const (
	serverName    = "wikidb"
	serverVersion = "0.1.0"

	// The environment variables that stand in for flags whose values should
	// not appear in a process list.
	databaseVariable = "WIKIDB_DB"
	tokenVariable    = "WIKIDB_TOKEN"

	defaultWiki    = "wiki"
	defaultAddress = "127.0.0.1:8080"

	usage = `usage: wikidb <command> [flags]

  migrate   bring the database up to date. define, serve and stdio do this
            themselves unless --no-migrate is given
  define    set the wiki's page kinds and relation types from a JSON file
  serve     serve the wiki's tools over HTTP, at /mcp, behind a bearer token
  stdio     serve the wiki's tools over stdin and stdout, for an MCP client
            that starts this program itself
  view      browse an existing wiki in a local, read-only web viewer

Every command takes:
  --db DATABASE        a SQLite file, or a postgres:// URL. Defaults to
                       $WIKIDB_DB
  --schema NAME        the Postgres schema to keep the tables in

define, serve and stdio take:
  --wiki SLUG          the wiki to use, made if it does not exist (default "wiki")
  --wiki-name NAME     the name to give the wiki when it is made
  --actor NAME         who the caller is recorded as (default: your user name)
  --no-migrate         fail on a database that is not up to date

view takes:
  --wiki SLUG          the existing wiki to show (default "wiki")
  --actor NAME         the local reader (default: your user name)
  --addr ADDRESS       loopback address (default 127.0.0.1:8081)

define takes:
  --file FILE          {"page_kinds": [...], "relation_types": [...]}, as
                       the wiki_define tool takes them

serve and stdio take:
  --groups LIST        the tools to offer: read, write, admin (default read,write).
                       admin lets an agent change the vocabulary
  --conventions FILE   your own guidance for agents, shown by wiki_overview

serve takes:
  --addr ADDRESS       where to listen (default 127.0.0.1:8080)
  --token-file FILE    the bearer token a client must send. A file that does
                       not exist is made with a new token. Without the flag,
                       the token is read from $WIKIDB_TOKEN
`
)

// Run executes one command and returns the process's exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	err := run(ctx, args, stdout, stderr)
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return 0
	}
	fmt.Fprintln(stderr, "wikidb:", err)
	return 1
}

// options are the flags of every command. Each command reads the ones it uses.
type options struct {
	database, schema      string
	wiki, wikiName, actor string
	noMigrate             bool
	file                  string
	groups, conventions   string
	address, tokenFile    string
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return errors.New("a command is required")
	}
	command, rest := args[0], args[1:]
	switch command {
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return nil
	case "version", "--version":
		fmt.Fprintln(stdout, serverName, serverVersion)
		return nil
	case "migrate", "define", "serve", "stdio", "view":
	default:
		fmt.Fprint(stderr, usage)
		return fmt.Errorf("unknown command %q", command)
	}

	var o options
	flags := flag.NewFlagSet(serverName+" "+command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprint(stderr, usage) }
	flags.StringVar(&o.database, "db", os.Getenv(databaseVariable), "")
	flags.StringVar(&o.schema, "schema", "", "")
	if command != "migrate" {
		flags.StringVar(&o.wiki, "wiki", defaultWiki, "")
		flags.StringVar(&o.actor, "actor", "", "")
	}
	if command != "migrate" && command != "view" {
		flags.StringVar(&o.wikiName, "wiki-name", "", "")
		flags.BoolVar(&o.noMigrate, "no-migrate", false, "")
	}
	if command == "define" {
		flags.StringVar(&o.file, "file", "", "")
	}
	if command == "serve" || command == "stdio" {
		flags.StringVar(&o.groups, "groups", "read,write", "")
		flags.StringVar(&o.conventions, "conventions", "", "")
	}
	if command == "serve" {
		flags.StringVar(&o.address, "addr", defaultAddress, "")
		flags.StringVar(&o.tokenFile, "token-file", "", "")
	}
	if command == "view" {
		flags.StringVar(&o.address, "addr", "127.0.0.1:8081", "")
	}
	if err := flags.Parse(rest); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("%s takes flags only, and was given %q", command, flags.Arg(0))
	}
	if strings.TrimSpace(o.database) == "" {
		return fmt.Errorf("name the database with --db or $%s: a SQLite file, or a postgres:// URL", databaseVariable)
	}
	if o.schema != "" && !isPostgresURL(o.database) {
		return errors.New("--schema is for a Postgres database")
	}
	if o.wiki = strings.TrimSpace(o.wiki); command != "migrate" && !wiki.ValidSlug(o.wiki) {
		return fmt.Errorf("--wiki: %q cannot be a wiki's slug. Use lower-case letters, digits and hyphens, such as research", o.wiki)
	}

	// Logs go to stderr, because stdio serving keeps stdout for the protocol.
	logger := slog.New(slog.NewTextHandler(stderr, nil))

	// Everything that can be wrong with the flags is found before the
	// database is opened, so a mistyped command changes nothing.
	var prepared func(context.Context, wiki.Store) error
	var err error
	switch command {
	case "migrate":
		prepared = func(ctx context.Context, store wiki.Store) error {
			fmt.Fprintln(stdout, "the database is up to date")
			return nil
		}
	case "define":
		prepared, err = prepareDefine(o, stdout)
	case "serve":
		prepared, err = prepareServe(o, stdout, logger)
	case "stdio":
		prepared, err = prepareStdio(o, logger)
	case "view":
		prepared, err = prepareView(o, stdout, logger)
	}
	if err != nil {
		return err
	}

	store, err := openStore(ctx, o, command == "view")
	if err != nil {
		return err
	}
	defer store.Close()
	if command == "view" || o.noMigrate {
		if err := store.CheckSchema(ctx); err != nil {
			return fmt.Errorf("check database schema: %w. Run wikidb migrate to apply pending migrations", err)
		}
	} else if err := store.Migrate(ctx); err != nil {
		return err
	}
	return prepared(ctx, store)
}

func isPostgresURL(database string) bool {
	database = strings.TrimSpace(database)
	return strings.HasPrefix(database, "postgres://") || strings.HasPrefix(database, "postgresql://")
}

// openStore opens Postgres for a postgres:// URL and a SQLite file for
// anything else.
func openStore(ctx context.Context, o options, readOnly bool) (wiki.SchemaStore, error) {
	database := strings.TrimSpace(o.database)
	if isPostgresURL(database) {
		return postgres.Open(ctx, database, postgres.Options{Schema: o.schema})
	}
	if o.schema != "" {
		return nil, errors.New("--schema is for a Postgres database")
	}
	return sqlite.Open(ctx, database, sqlite.Options{ReadOnly: readOnly})
}

// caller is who the runner's one caller is recorded as.
func caller(o options) (wiki.Principal, error) {
	actor := strings.TrimSpace(o.actor)
	if actor == "" {
		if current, err := user.Current(); err == nil {
			actor = current.Username
		}
	}
	if actor == "" {
		return wiki.Principal{}, errors.New("name the caller with --actor")
	}
	return wiki.Principal{Actor: actor}, nil
}

// ensureWiki finds the wiki, or makes it the first time it is asked for.
func ensureWiki(ctx context.Context, store wiki.Store, o options, logger *slog.Logger) error {
	slug := o.wiki
	_, err := store.WikiBySlug(ctx, slug)
	if !wiki.HasCode(err, wiki.CodeNotFound) {
		return err
	}
	name := strings.TrimSpace(o.wikiName)
	if name == "" {
		name = slug
	}
	_, err = store.CreateWiki(ctx, slug, name)
	if wiki.HasCode(err, wiki.CodeAlreadyExists) {
		// Another process made it between the two calls.
		return nil
	}
	if err != nil {
		return fmt.Errorf("make the wiki %q: %w", slug, err)
	}
	if logger != nil {
		logger.Info("made a new wiki", "wiki", slug)
	}
	return nil
}

// definitions is the file define reads. It has the shape of the wiki_define
// tool's input, so one file serves an operator and an agent.
type definitions struct {
	PageKinds     []wiki.PageKind     `json:"page_kinds"`
	RelationTypes []wiki.RelationType `json:"relation_types"`
}

func prepareDefine(o options, stdout io.Writer) (func(context.Context, wiki.Store) error, error) {
	if o.file == "" {
		return nil, errors.New("define needs --file")
	}
	content, err := os.ReadFile(o.file)
	if err != nil {
		return nil, err
	}
	defined, err := jsonobj.DecodeStrict[definitions](content)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", o.file, err)
	}
	if len(defined.PageKinds)+len(defined.RelationTypes) == 0 {
		return nil, fmt.Errorf("%s defines no page kinds and no relation types", o.file)
	}
	operator, err := caller(o)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, store wiki.Store) error {
		if err := ensureWiki(ctx, store, o, nil); err != nil {
			return err
		}
		service, err := wiki.New(store, wiki.Options{Authorizer: wiki.AllowAll})
		if err != nil {
			return err
		}
		ctx = wiki.WithPrincipal(ctx, operator)
		// Kinds come first, since a relation type can name one.
		for _, kind := range defined.PageKinds {
			if err := service.DefinePageKind(ctx, o.wiki, kind); err != nil {
				return fmt.Errorf("page kind %q: %w", kind.Name, err)
			}
			fmt.Fprintln(stdout, "defined the page kind", kind.Name)
		}
		for _, relationType := range defined.RelationTypes {
			if err := service.DefineRelationType(ctx, o.wiki, relationType); err != nil {
				return fmt.Errorf("relation type %q: %w", relationType.Name, err)
			}
			fmt.Fprintln(stdout, "defined the relation type", relationType.Name)
		}
		return nil
	}, nil
}

// serving is what serve and stdio share: who calls, what they are offered, and
// the host's guidance.
type serving struct {
	caller      wiki.Principal
	groups      []wikitools.Group
	conventions string
}

func prepareServing(o options) (serving, error) {
	var s serving
	var err error
	if s.caller, err = caller(o); err != nil {
		return serving{}, err
	}
	for _, name := range strings.Split(o.groups, ",") {
		group := wikitools.Group(strings.ToLower(strings.TrimSpace(name)))
		if group == "" {
			continue
		}
		if !slices.Contains(wikitools.Groups, group) {
			return serving{}, fmt.Errorf("--groups: %q is not a tool group. The groups are read, write and admin", name)
		}
		s.groups = append(s.groups, group)
	}
	if len(s.groups) == 0 {
		return serving{}, errors.New("--groups names no tool group. The groups are read, write and admin")
	}
	if o.conventions != "" {
		content, err := os.ReadFile(o.conventions)
		if err != nil {
			return serving{}, err
		}
		s.conventions = string(content)
	}
	return s, nil
}

// server builds the MCP server over the one wiki.
func (s serving) server(ctx context.Context, store wiki.Store, o options, identify wikimcp.Identify, logger *slog.Logger) (*sdkmcp.Server, error) {
	if err := ensureWiki(ctx, store, o, logger); err != nil {
		return nil, err
	}
	// The runner has one caller, who is trusted with the whole wiki. What that
	// caller's agent can do is narrowed by the tools it is offered.
	service, err := wiki.New(store, wiki.Options{Authorizer: wiki.AllowAll, Conventions: s.conventions})
	if err != nil {
		return nil, err
	}
	toolbox, err := wikitools.New(service, wikitools.Options{Wiki: o.wiki, Groups: s.groups})
	if err != nil {
		return nil, err
	}
	return wikimcp.NewServer(serverName, serverVersion, toolbox, identify, logger)
}

func prepareStdio(o options, logger *slog.Logger) (func(context.Context, wiki.Store) error, error) {
	s, err := prepareServing(o)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, store wiki.Store) error {
		// The client started this process, so the client is the caller.
		server, err := s.server(ctx, store, o, wikimcp.IdentifyAs(s.caller), logger)
		if err != nil {
			return err
		}
		logger.Info("serving MCP over stdio", "wiki", o.wiki, "actor", s.caller.Actor)
		return wikimcp.RunStdio(ctx, server)
	}, nil
}

func prepareServe(o options, stdout io.Writer, logger *slog.Logger) (func(context.Context, wiki.Store) error, error) {
	s, err := prepareServing(o)
	if err != nil {
		return nil, err
	}
	host, _, err := net.SplitHostPort(o.address)
	if err != nil {
		return nil, fmt.Errorf("--addr: %w", err)
	}
	token, createToken, err := checkTokenSource(o.tokenFile, os.Getenv(tokenVariable), logger)
	if err != nil {
		return nil, err
	}
	if !loopback(host) {
		logger.Warn("the wiki can be reached from other machines, and this server does not encrypt. Put TLS in front of it", "address", o.address)
	}
	return func(ctx context.Context, store wiki.Store) error {
		if createToken {
			if token, err = newTokenFile(o.tokenFile, logger); err != nil {
				return err
			}
		}
		verify, err := wikimcp.StaticToken(token, s.caller)
		if err != nil {
			return err
		}
		server, err := s.server(ctx, store, o, wikimcp.IdentifyFromHTTP, logger)
		if err != nil {
			return err
		}
		handler, err := wikimcp.NewHTTPHandler(server, verify, logger)
		if err != nil {
			return err
		}
		return wikimcp.RunHTTP(ctx, o.address, handler, logger, wikimcp.HTTPOptions{Listening: func(address string) {
			fmt.Fprintf(stdout, "serving the wiki %q at http://%s%s\n", o.wiki, address, wikimcp.EndpointPath)
		}})
	}, nil
}

func loopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
