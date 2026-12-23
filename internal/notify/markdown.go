package notify

import (
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The Markdown Flowmon writes is small: paragraphs, lists, **bold**, *italic*, `code` and
// [links](https://…). This converts that to the HTML subset email and Telegram both
// accept. Everything else is escaped, never passed through.

// mdBlock is a paragraph or a list.
type mdBlock struct {
	// items holds the raw Markdown of each list item; a paragraph has one item whose
	// lines are joined by "\n".
	items   []string
	list    bool
	ordered bool
	// image is a picture sent with the message, written ![alt](cid:name); the block's
	// items are its alt text and name.
	image bool
}

var (
	mdBullet  = regexp.MustCompile(`^\s{0,3}[-*+]\s+(.*)$`)
	mdNumber  = regexp.MustCompile(`^\s{0,3}\d{1,3}[.)]\s+(.*)$`)
	mdHeading = regexp.MustCompile(`^#{1,6}\s+(.*?)\s*#*$`)
	mdImage   = regexp.MustCompile(`^!\[([^\]\n]*)\]\(cid:([a-z0-9-]+)\)$`)
)

func parseMarkdown(src string) []mdBlock {
	var blocks []mdBlock
	var para []string
	flush := func() {
		if len(para) > 0 {
			blocks = append(blocks, mdBlock{items: []string{strings.Join(para, "\n")}})
			para = nil
		}
	}
	for _, line := range strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n") {
		line = strings.TrimRight(line, " \t")
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		var item string
		ordered := false
		if m := mdImage.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			flush()
			blocks = append(blocks, mdBlock{items: []string{m[1], m[2]}, image: true})
			continue
		}
		if m := mdBullet.FindStringSubmatch(line); m != nil {
			item = m[1]
		} else if m := mdNumber.FindStringSubmatch(line); m != nil {
			item, ordered = m[1], true
		} else if m := mdHeading.FindStringSubmatch(line); m != nil {
			flush()
			blocks = append(blocks, mdBlock{items: []string{"**" + m[1] + "**"}})
			continue
		} else {
			para = append(para, strings.TrimSpace(line))
			continue
		}
		flush()
		if n := len(blocks); n > 0 && blocks[n-1].list && blocks[n-1].ordered == ordered {
			blocks[n-1].items = append(blocks[n-1].items, item)
		} else {
			blocks = append(blocks, mdBlock{items: []string{item}, list: true, ordered: ordered})
		}
	}
	flush()
	return blocks
}

var (
	mdCode   = regexp.MustCompile("^`([^`\n]+)`")
	mdBold   = regexp.MustCompile(`^\*\*([^*\n]+)\*\*`)
	mdItalic = regexp.MustCompile(`^\*([^*\s][^*\n]*)\*`)
	mdLink   = regexp.MustCompile(`^\[([^\]\n]+)\]\((https?://[^)\s]+)\)`)
)

// inlineHTML converts one run of inline Markdown. link renders a link whose address was
// already checked to be http or https; tag-less text is escaped.
func inlineHTML(s string, link func(text, href string) string) string {
	var b strings.Builder
	for len(s) > 0 {
		if m := mdCode.FindStringSubmatch(s); m != nil {
			b.WriteString("<code>" + html.EscapeString(m[1]) + "</code>")
			s = s[len(m[0]):]
		} else if m := mdBold.FindStringSubmatch(s); m != nil {
			b.WriteString("<b>" + inlineHTML(m[1], link) + "</b>")
			s = s[len(m[0]):]
		} else if m := mdItalic.FindStringSubmatch(s); m != nil {
			b.WriteString("<i>" + inlineHTML(m[1], link) + "</i>")
			s = s[len(m[0]):]
		} else if m := mdLink.FindStringSubmatch(s); m != nil && validHref(m[2]) {
			b.WriteString(link(inlineHTML(m[1], func(t, _ string) string { return t }), m[2]))
			s = s[len(m[0]):]
		} else {
			// A backslash escapes the next character.
			if escaped(s) {
				s = s[1:]
			}
			r := []rune(s)[0]
			b.WriteString(html.EscapeString(string(r)))
			s = s[len(string(r)):]
		}
	}
	return b.String()
}

// escaped says s starts with a backslash that makes the next character text. As in
// CommonMark, that is any ASCII punctuation.
func escaped(s string) bool {
	return len(s) > 1 && s[0] == '\\' && strings.IndexByte("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", s[1]) >= 0
}

var (
	// mdSpecial are the characters that mean something anywhere in a line, in the Markdown
	// of any Channel: Discord has <@mentions> and ||spoilers||, others <https://links>,
	// tables and &entities;.
	mdSpecial = regexp.MustCompile("[\\\\`*_\\[\\]<>~|]|&#?[0-9A-Za-z]+;")
	// mdStart is what makes a heading, a list item, a rule or small text at the start of a line.
	mdStart = regexp.MustCompile(`^(?:[-+#=]|\d+[.)](?:\s|$))`)
)

// md writes text that isn't Markdown, such as a name a device gave itself or a value from a
// Log Line, so that Markdown shows it as it is, on one line.
func md(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	start := ""
	if m := mdStart.FindString(s); m != "" {
		at := strings.IndexAny(m, "-+#=.)")
		start, s = s[:at]+`\`+s[at:at+1], s[at+1:]
	}
	var b strings.Builder
	b.WriteString(start)
	last := 0
	for _, at := range mdSpecial.FindAllStringIndex(s, -1) {
		b.WriteString(s[last:at[0]])
		if !insideWord(s, at[0]) {
			b.WriteByte('\\')
		}
		last = at[0]
	}
	return b.String() + s[last:]
}

// insideWord says the character at i of s is a _ with a letter or digit on either side, as in
// my_phone. It is text in every Channel's Markdown, and an app that shows the message as it is
// would show the backslash.
func insideWord(s string, i int) bool {
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	before, _ := utf8.DecodeLastRuneInString(s[:i])
	after, _ := utf8.DecodeRuneInString(s[i+1:])
	return s[i] == '_' && word(before) && word(after)
}

// mdCut is md of s cut to at most n characters, the backslashes included.
func mdCut(s string, n int) string {
	for keep := n; ; keep-- {
		if out := md(cut(s, keep)); utf8.RuneCountInString(out) <= n {
			return out
		}
	}
}

// unescaped is Markdown shown as plain text: the marks stay, and the backslashes that
// escape a character go.
func unescaped(src string) string {
	var b strings.Builder
	for len(src) > 0 {
		if m := mdCode.FindString(src); m != "" {
			b.WriteString(m)
			src = src[len(m):]
			continue
		}
		if escaped(src) {
			src = src[1:]
		}
		_, n := utf8.DecodeRuneInString(src)
		b.WriteString(src[:n])
		src = src[n:]
	}
	return b.String()
}

func validHref(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// plainLink is a link as an element Telegram and email both know.
func plainLink(text, href string) string {
	return `<a href="` + html.EscapeString(href) + `">` + text + `</a>`
}

// telegramHTML renders Markdown in the subset Telegram's HTML parse mode allows: no
// paragraph or list tags, so blocks are separated by blank lines and items start with a
// bullet or number. https://core.telegram.org/bots/api#html-style
func telegramHTML(src string) string {
	var parts []string
	for _, bl := range parseMarkdown(src) {
		if bl.image {
			continue
		}
		var lines []string
		for i, it := range bl.items {
			text := inlineHTML(it, plainLink)
			switch {
			case bl.list && bl.ordered:
				text = strconv.Itoa(i+1) + ". " + text
			case bl.list:
				text = "• " + text
			}
			lines = append(lines, text)
		}
		parts = append(parts, strings.Join(lines, "\n"))
	}
	return strings.Join(parts, "\n\n")
}
