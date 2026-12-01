// Package wikimcp serves wiki tools over the Model Context Protocol.
// NewServer registers tools for use over stdio or stateless Streamable HTTP.
//
// For HTTP, NewHTTPHandler uses the host's Verify function to check each bearer
// token. For stdio, IdentifyAs binds calls to the local caller. The wiki
// service authorizes that caller's operations.
package wikimcp

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
	"unicode"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mhpenta/wikidb/guide"
	"github.com/mhpenta/wikidb/tools"
	"github.com/mhpenta/wikidb/wiki"
)

const (
	// EndpointPath is where the handler serves MCP.
	EndpointPath = "/mcp"
	// HealthPath says only that the process is up. It needs no token and looks
	// at nothing, so a database outage never gets a healthy process restarted.
	HealthPath = "/mcp/health"

	// maxRequestBytes leaves room for a change that writes several of the
	// largest pages, which take more bytes once they are written inside JSON.
	maxRequestBytes = 4 << 20
	principalExtra  = "wikidb_principal"
)

// Identify finds the caller of one tool call. It runs for every call, so a
// caller the host has turned away stops working at once. It returns a
// wiki.Error with CodeUnauthenticated when there is no caller.
type Identify func(ctx context.Context, req *sdkmcp.CallToolRequest) (wiki.Principal, error)

// NewServer registers each tool on an MCP server. The server's instructions
// mention only what the given tools can do.
//
// Every call is identified, run with the caller in its context, and logged in
// one line that holds no page text. A tool's error reaches the agent as a
// result marked as an error, with its code, message and details as JSON. A
// failure that has no code is logged and replaced by a generic message, so
// nothing internal reaches an agent.
func NewServer(name, version string, toolbox []tools.Tool, identify Identify, logger *slog.Logger) (*sdkmcp.Server, error) {
	if identify == nil {
		return nil, errors.New("wikimcp: a server needs an Identify, such as IdentifyFromHTTP or IdentifyAs")
	}
	if logger == nil {
		logger = slog.Default()
	}
	offered := make(map[string]bool, len(toolbox))
	for _, tool := range toolbox {
		if tool == nil {
			return nil, errors.New("wikimcp: a tool is nil")
		}
		if err := tools.Validate(tool); err != nil {
			return nil, fmt.Errorf("wikimcp: invalid tool %T: %w", tool, err)
		}
		name := tool.Spec().Name
		if offered[name] {
			return nil, fmt.Errorf("wikimcp: the tool %s is given twice", name)
		}
		offered[name] = true
	}
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: name, Version: version}, &sdkmcp.ServerOptions{
		Logger:       slog.New(quietHandler{logger.Handler()}),
		Instructions: guide.Instructions(func(tool string) bool { return offered[tool] }),
		Capabilities: &sdkmcp.ServerCapabilities{Tools: &sdkmcp.ToolCapabilities{}},
	})
	for _, tool := range toolbox {
		register(server, tool, identify, logger)
	}
	return server, nil
}

func register(server *sdkmcp.Server, tool tools.Tool, identify Identify, logger *slog.Logger) {
	spec := tool.Spec()
	mcpTool := &sdkmcp.Tool{Name: spec.Name, Description: spec.Description, InputSchema: spec.Parameters}
	if hints := spec.MCPAnnotations; hints != nil {
		destructive, openWorld := hints.DestructiveHint, hints.OpenWorldHint
		mcpTool.Title = hints.Title
		mcpTool.Annotations = &sdkmcp.ToolAnnotations{
			Title: hints.Title, ReadOnlyHint: hints.ReadOnlyHint, DestructiveHint: &destructive,
			OpenWorldHint: &openWorld, IdempotentHint: hints.IdempotentHint,
		}
	}
	server.AddTool(mcpTool, func(ctx context.Context, req *sdkmcp.CallToolRequest) (response *sdkmcp.CallToolResult, err error) {
		callLogger := logger.With("tool", spec.Name)
		started := time.Now()
		var caller wiki.Principal
		defer func() { logCall(ctx, logger, spec.Name, caller, req, response, started) }()
		defer func() {
			if recovered := recover(); recovered != nil {
				callLogger.Error("tool panicked", "panic", recovered, "stack", string(debug.Stack()))
				result, _ := tools.NewErrorResult(errors.New("panic"))
				response, err = convert(result), nil
			}
		}()
		principal, identifyErr := identify(ctx, req)
		if identifyErr != nil {
			result, internal := tools.NewErrorResult(identifyErr)
			if internal {
				callLogger.Error("could not identify caller", "error", identifyErr)
			}
			return convert(result), nil
		}
		if principal.Agent == "" {
			principal.Agent = clientName(req)
		}
		caller = principal
		var arguments json.RawMessage
		if req != nil && req.Params != nil {
			arguments = req.Params.Arguments
		}
		result, executeErr := tool.Execute(wiki.WithPrincipal(ctx, principal), tools.ToolCallRequest{Arguments: arguments, Logger: logger})
		if executeErr != nil {
			var internal bool
			result, internal = tools.NewErrorResult(executeErr)
			if internal && ctx.Err() == nil {
				callLogger.Error("tool failed", "error", executeErr)
			}
		}
		return convert(result), nil
	})
}

// maxClientName bounds a name the client chose, since it is stored with every
// change the client makes.
const maxClientName = 100

// clientName is what the MCP client called itself, such as "claude-code". It
// stands in for the agent when the host named none. Like any agent name it is
// self-reported, and nothing is decided by it. Over stateless HTTP only clients
// on the newer protocol versions send it.
func clientName(req *sdkmcp.CallToolRequest) string {
	if req == nil || req.Session == nil {
		return ""
	}
	params := req.Session.InitializeParams()
	if params == nil || params.ClientInfo == nil {
		return ""
	}
	cleaned := strings.ToValidUTF8(params.ClientInfo.Name, "")
	name := strings.Join(strings.FieldsFunc(cleaned, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if runes := []rune(name); len(runes) > maxClientName {
		name = string(runes[:maxClientName])
	}
	return name
}

// convert turns a tool's result into one block of JSON text, which every MCP
// client can show to its model.
func convert(result *tools.ToolResult) *sdkmcp.CallToolResult {
	text := func(value string, isError bool) *sdkmcp.CallToolResult {
		return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: value}}, IsError: isError}
	}
	if result == nil {
		return text("", false)
	}
	if result.Error != nil {
		return text(*result.Error, true)
	}
	encoded, err := json.Marshal(result.Output)
	if err != nil {
		return text(`{"code":"internal_error","message":"could not encode the result"}`, true)
	}
	return text(string(encoded), false)
}

// IdentifyFromHTTP reads the caller that NewHTTPHandler verified. It is the
// Identify for a server behind that handler.
func IdentifyFromHTTP(_ context.Context, req *sdkmcp.CallToolRequest) (wiki.Principal, error) {
	if req != nil && req.Extra != nil && req.Extra.TokenInfo != nil {
		if principal, ok := req.Extra.TokenInfo.Extra[principalExtra].(wiki.Principal); ok && principal.Actor != "" {
			return principal, nil
		}
	}
	return wiki.Principal{}, unauthenticated()
}

// IdentifyAs makes every call come from one caller. It is the Identify for
// stdio, where the MCP client starts the server as its own child process and no
// one else can reach it. Never use it for a server on a network.
func IdentifyAs(caller wiki.Principal) Identify {
	return func(context.Context, *sdkmcp.CallToolRequest) (wiki.Principal, error) {
		if caller.Actor == "" {
			return wiki.Principal{}, unauthenticated()
		}
		return caller, nil
	}
}

func unauthenticated() error {
	return &wiki.Error{Code: wiki.CodeUnauthenticated, Message: "no authenticated caller"}
}

// Verify checks a bearer token and names its caller. It runs for every HTTP
// request, so a token the host has revoked stops working at once. It returns a
// wiki.Error with CodeUnauthenticated for a token it does not know. Any other
// error means the check itself failed, and the request gets a server error.
type Verify func(ctx context.Context, token string) (wiki.Principal, error)

// StaticToken is a Verify for one token that stands for one caller, which is
// all a local runner needs. A host with users or keys of its own writes a
// Verify on top of them.
func StaticToken(token string, caller wiki.Principal) (Verify, error) {
	if token == "" {
		return nil, errors.New("wikimcp: the token is empty")
	}
	if caller.Actor == "" {
		return nil, errors.New("wikimcp: the token's caller needs an actor")
	}
	want := sha256.Sum256([]byte(token))
	return func(_ context.Context, given string) (wiki.Principal, error) {
		// Hashing first makes the comparison take the same time whatever the
		// length of what was given.
		got := sha256.Sum256([]byte(given))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			return wiki.Principal{}, unauthenticated()
		}
		return caller, nil
	}, nil
}

// NewHTTPHandler returns a handler a host can mount or serve on its own. It
// has the MCP endpoint at EndpointPath and a public health check at HealthPath.
//
// The endpoint is stateless Streamable HTTP: every request stands alone, so any
// number of processes can serve it and no session is lost on a restart. A
// request needs a bearer token that verify accepts, and one a browser sends
// from another site is refused even with a valid token. The server should have
// been built with IdentifyFromHTTP.
func NewHTTPHandler(server *sdkmcp.Server, verify Verify, logger *slog.Logger) (http.Handler, error) {
	if server == nil {
		return nil, errors.New("wikimcp: an HTTP handler needs a server")
	}
	if verify == nil {
		return nil, errors.New("wikimcp: an HTTP handler needs a Verify. An MCP endpoint is never served without authentication")
	}
	if logger == nil {
		logger = slog.Default()
	}
	streamable := sdkmcp.NewStreamableHTTPHandler(
		func(*http.Request) *sdkmcp.Server { return server },
		&sdkmcp.StreamableHTTPOptions{
			Stateless: true, Logger: slog.New(quietHandler{logger.Handler()}),
			MaxRequestBodyBytes: maxRequestBytes, PropagateRequestCancellation: true,
		},
	)
	check := func(ctx context.Context, token string, _ *http.Request) (*sdkauth.TokenInfo, error) {
		principal, err := verify(ctx, token)
		if wiki.HasCode(err, wiki.CodeUnauthenticated) || (err == nil && principal.Actor == "") {
			return nil, sdkauth.ErrInvalidToken
		}
		if err != nil {
			logger.Error("could not verify a token", "error", err)
			return nil, err
		}
		return &sdkauth.TokenInfo{UserID: principal.Actor, Extra: map[string]any{principalExtra: principal}}, nil
	}
	protected := sdkauth.RequireBearerToken(check, &sdkauth.RequireBearerTokenOptions{AllowMissingExpiration: true})(
		http.NewCrossOriginProtection().Handler(streamable),
	)
	mux := http.NewServeMux()
	mux.Handle(EndpointPath, protected)
	mux.HandleFunc("GET "+HealthPath, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"healthy"}`))
	})
	return mux, nil
}
