//go:build !wikidb_nohighlight

package wikiui

import (
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

// Use Chroma's shared lexer registry and our own small CSS palette. Avoid
// running regex lexers on unusually large snippets. The text always survives.
func highlight(language, code string) (label, markup string) {
	lexer := lexers.Get(strings.ToLower(language))
	if lexer == nil {
		return language, ""
	}
	label = lexer.Config().Name
	if len(code) > 64<<10 {
		return label, ""
	}
	// Chroma documents that iterators can propagate lexer failures by panic.
	defer func() {
		if recover() != nil {
			markup = ""
		}
	}()
	tokens, err := chroma.Coalesce(lexer).Tokenise(&chroma.TokeniseOptions{State: "root"}, code)
	if err != nil {
		return label, ""
	}
	var out strings.Builder
	out.Grow(len(code))
	remaining := code
	for token := tokens(); token != chroma.EOF; token = tokens() {
		// A lexer can normalize whitespace or add a final newline. Only use
		// highlighting if the token stream reproduces the input exactly.
		tail, ok := strings.CutPrefix(remaining, token.Value)
		if !ok {
			return label, ""
		}
		remaining = tail
		class := tokenClass(token.Type)
		if class != "" {
			out.WriteString(`<span class="kb-tok-` + class + `">`)
		}
		out.WriteString(escapeText(token.Value))
		if class != "" {
			out.WriteString("</span>")
		}
	}
	if remaining != "" {
		return label, ""
	}
	return label, out.String()
}

func tokenClass(kind chroma.TokenType) string {
	switch kind {
	case chroma.NameTag, chroma.NameKeyword, chroma.OperatorWord:
		return "keyword"
	case chroma.NameAttribute, chroma.NameProperty, chroma.NameClass, chroma.NameDecorator:
		return "name"
	case chroma.NameConstant, chroma.KeywordConstant:
		return "number"
	}
	switch kind.SubCategory() {
	case chroma.NameBuiltin, chroma.NameFunction, chroma.NameVariable:
		return "name"
	case chroma.LiteralString:
		return "string"
	case chroma.LiteralNumber:
		return "number"
	}
	switch kind.Category() {
	case chroma.Keyword:
		return "keyword"
	case chroma.Comment:
		return "comment"
	case chroma.Literal:
		return "string"
	}
	return ""
}
