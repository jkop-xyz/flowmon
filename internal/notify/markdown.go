package notify

import (
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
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
			if s[0] == '\\' && len(s) > 1 && strings.ContainsRune("\\`*_[]()#-+.!", rune(s[1])) {
				s = s[1:]
			}
			r := []rune(s)[0]
			b.WriteString(html.EscapeString(string(r)))
			s = s[len(string(r)):]
		}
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
