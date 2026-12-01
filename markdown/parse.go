// Package markdown reads the parts of a page body the wiki acts on: links to
// other pages, citations of sources, and the sections that headings make. It also
// makes the three edits an agent can ask for without resending a whole page.
//
// It reads a small, predictable part of Markdown, so an agent can tell what the
// wiki will see by looking at the raw text:
//
//   - A heading starts with up to three spaces and one to six # marks,
//     followed by a space, a tab, or the end of the line.
//     Underlined headings are not headings here.
//   - A link is [[slug]], [[slug|label]] or [[slug#heading]].
//   - A citation is [@key], [@key, locator] or several joined with semicolons:
//     [@a, p. 3; @b].
//   - Nothing inside a fenced code block or a `code span` is a heading, a link or
//     a citation. A backslash before a bracket also stops one: \[[not a link]].
//
// The package knows nothing about pages or sources. It reports what is written,
// and the wiki decides what it means.
package markdown

import "strings"

// Link is a [[slug]] written in a body.
type Link struct {
	// Target is the slug as written, with surrounding space removed.
	Target string
	// Fragment is the heading named after a #, if any.
	Fragment string
	// Label is the text after a |, if any.
	Label string
}

// Citation is one source cited in a body, or one part of a source that has a
// key of its own. Such a key is usually spelled with a slash, as in
// [@acme-10k-2025/debt-maturities], and is read like any other key.
type Citation struct {
	Key string
	// Locator says where in the source, such as "p. 34". It can be empty.
	Locator string
}

// Heading is a heading and the size of its section.
type Heading struct {
	// Level is the number of # marks, from 1 to 6.
	Level int
	// Text is the heading as written, without its # marks.
	Text string
	// Line is the heading's line number, starting at 1.
	Line int
	// Size is the length in bytes of the whole section: the heading line and
	// everything up to the next heading of the same or a higher level.
	Size int
}

// Document is a body that has been read.
type Document struct {
	source    string
	sections  []section
	links     []Link
	citations []Citation
}

// section is a heading with the offsets that edits need.
type section struct {
	Heading
	start int // where the heading line starts
	body  int // just past the heading line
	own   int // where the section's own text ends: the next heading of any level
	end   int // where the section ends: the next heading of the same or a higher level
}

// Parse reads a body. It never fails: text it does not recognize is just text.
func Parse(body string) *Document {
	d := &Document{source: body}
	var (
		fenceChar byte
		fenceLen  int  // above zero inside a fenced code block
		runStart  = -1 // where the current run of ordinary lines starts
		runEnd    int  // where it ends
		number    int  // the current line number
	)
	// A run is a paragraph's worth of lines. Code spans are matched within one, so
	// a stray backtick cannot swallow the rest of the page.
	flush := func() {
		if runStart >= 0 {
			d.scanInline(body[runStart:runEnd])
			runStart = -1
		}
	}
	for pos := 0; pos < len(body); {
		lineEnd, next := len(body), len(body)
		if i := strings.IndexByte(body[pos:], '\n'); i >= 0 {
			lineEnd, next = pos+i, pos+i+1
		}
		text := strings.TrimSuffix(body[pos:lineEnd], "\r")
		number++
		if fenceLen > 0 {
			if closesFence(text, fenceChar, fenceLen) {
				fenceLen = 0
			}
		} else if char, n := opensFence(text); n > 0 {
			flush()
			fenceChar, fenceLen = char, n
		} else if level, title, ok := parseHeading(text); ok {
			flush()
			d.sections = append(d.sections, section{Heading: Heading{Level: level, Text: title, Line: number}, start: pos, body: next})
			d.scanInline(text)
		} else if strings.TrimSpace(text) == "" {
			flush()
		} else {
			if runStart < 0 {
				runStart = pos
			}
			runEnd = lineEnd
		}
		pos = next
	}
	flush()

	for i := range d.sections {
		s := &d.sections[i]
		s.own, s.end = len(body), len(body)
		if i+1 < len(d.sections) {
			s.own = d.sections[i+1].start
		}
		for _, later := range d.sections[i+1:] {
			if later.Level <= s.Level {
				s.end = later.start
				break
			}
		}
		s.Size = s.end - s.start
	}
	return d
}

// Links returns every link in the body, in the order written. A slug linked
// twice appears twice.
func (d *Document) Links() []Link { return d.links }

// Citations returns every citation in the body, in the order written.
func (d *Document) Citations() []Citation { return d.citations }

// opensFence reports the character and length of a code fence that a line opens.
// Any indentation is allowed, so a fence inside a list item counts.
func opensFence(line string) (char byte, length int) {
	rest := strings.TrimLeft(line, " \t")
	if rest == "" || (rest[0] != '`' && rest[0] != '~') {
		return 0, 0
	}
	char = rest[0]
	for length < len(rest) && rest[length] == char {
		length++
	}
	// A backtick fence cannot have backticks after it, or `code` could open one.
	if length < 3 || (char == '`' && strings.IndexByte(rest[length:], '`') >= 0) {
		return 0, 0
	}
	return char, length
}

func closesFence(line string, char byte, length int) bool {
	rest := strings.TrimSpace(line)
	if len(rest) < length {
		return false
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] != char {
			return false
		}
	}
	return true
}

// parseHeading reads a line such as "## Assets" or "## Assets ##".
func parseHeading(line string) (level int, text string, ok bool) {
	rest := strings.TrimLeft(line, " ")
	if len(line)-len(rest) > 3 {
		return 0, "", false
	}
	for level < len(rest) && rest[level] == '#' {
		level++
	}
	if level < 1 || level > 6 {
		return 0, "", false
	}
	rest = rest[level:]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return 0, "", false
	}
	text = strings.TrimSpace(rest)
	// Closing # marks are decoration: "## Assets ##".
	if closed := strings.TrimRight(text, "#"); closed == "" || strings.HasSuffix(closed, " ") || strings.HasSuffix(closed, "\t") {
		text = strings.TrimSpace(closed)
	}
	return level, text, true
}

// scanInline finds the links and citations in a run of text.
func (d *Document) scanInline(s string) {
	for i := 0; i < len(s); {
		switch {
		case s[i] == '\\' && i+1 < len(s) && isPunctuation(s[i+1]):
			i += 2
		case s[i] == '`':
			n := 1
			for i+n < len(s) && s[i+n] == '`' {
				n++
			}
			if closing := closingRun(s[i+n:], n); closing >= 0 {
				i += n + closing + n
			} else {
				i += n
			}
		case strings.HasPrefix(s[i:], "[["):
			if link, size, ok := ParseLink(s[i:]); ok {
				d.links = append(d.links, link)
				i += size
			} else {
				i++
			}
		case strings.HasPrefix(s[i:], "[@"):
			if cited, size, ok := ParseCitations(s[i:]); ok {
				d.citations = append(d.citations, cited...)
				i += size
			} else {
				i++
			}
		default:
			i++
		}
	}
}

func isPunctuation(c byte) bool {
	return (c >= '!' && c <= '/') || (c >= ':' && c <= '@') || (c >= '[' && c <= '`') || (c >= '{' && c <= '~')
}

// closingRun finds a run of exactly n backticks, which is what closes a code
// span opened by n backticks. It returns where the run starts, or -1.
func closingRun(s string, n int) int {
	for i := 0; i < len(s); {
		if s[i] != '`' {
			i++
			continue
		}
		start := i
		for i < len(s) && s[i] == '`' {
			i++
		}
		if i-start == n {
			return start
		}
	}
	return -1
}

// ParseLink reads a wiki link at the start of s. Size is its length in bytes.
func ParseLink(s string) (link Link, size int, ok bool) {
	if !strings.HasPrefix(s, "[[") {
		return Link{}, 0, false
	}
	end := strings.Index(s[2:], "]]")
	if end < 0 {
		return Link{}, 0, false
	}
	inner := s[2 : 2+end]
	if strings.ContainsAny(inner, "[\n") {
		return Link{}, 0, false
	}
	target, label, _ := strings.Cut(inner, "|")
	target, fragment, _ := strings.Cut(target, "#")
	link = Link{Target: strings.TrimSpace(target), Fragment: strings.TrimSpace(fragment), Label: strings.TrimSpace(label)}
	// [[#heading]] points within the same page, so it is not a link to a page.
	if link.Target == "" {
		return Link{}, 0, false
	}
	return link, end + 4, true
}

// ParseCitations reads a bracket of citations at the start of s.
// Size is its length in bytes. Every entry in the bracket must be a citation.
func ParseCitations(s string) (cited []Citation, size int, ok bool) {
	if !strings.HasPrefix(s, "[@") {
		return nil, 0, false
	}
	end := strings.IndexByte(s, ']')
	if end < 0 {
		return nil, 0, false
	}
	inner := s[1:end]
	if strings.ContainsAny(inner, "[\n") {
		return nil, 0, false
	}
	for _, part := range strings.Split(inner, ";") {
		part = strings.TrimSpace(part)
		if part == "" || part[0] != '@' {
			return nil, 0, false
		}
		n := 0
		for n < len(part)-1 && isKeyChar(part[1+n]) {
			n++
		}
		// A key does not end in punctuation, so "[@key.]" keeps its full stop out.
		for n > 0 && !isWordChar(part[n]) {
			n--
		}
		key, rest := part[1:1+n], part[1+n:]
		if !ValidKey(key) || (rest != "" && rest[0] != ',' && rest[0] != ' ' && rest[0] != '\t') {
			return nil, 0, false
		}
		cited = append(cited, Citation{Key: key, Locator: strings.TrimSpace(strings.TrimLeft(rest, ", \t"))})
	}
	return cited, end + 1, true
}

func isWordChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func isKeyChar(c byte) bool {
	return isWordChar(c) || c == '-' || c == '.' || c == ':' || c == '/'
}

// ValidKey reports whether a source key can be cited. A key is made of letters,
// digits and _ - . : / and begins and ends with a letter, a digit or _.
func ValidKey(key string) bool {
	if key == "" || !isWordChar(key[0]) || !isWordChar(key[len(key)-1]) {
		return false
	}
	for i := 0; i < len(key); i++ {
		if !isKeyChar(key[i]) {
			return false
		}
	}
	return true
}
