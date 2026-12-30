package radar

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// How much of an article the models see, measured on the exam of
// docs/superpowers/specs/2026-12-29-radar-judge-design.md. The byte limits
// change nothing for alphabets and keep scripts that take a token per
// character within the models' context.
const (
	openingRunes = 800
	openingBytes = 1600

	titleRunes = 300
	titleBytes = 600

	siteRunes = 100
	siteBytes = 200

	aboutRunes = 2000
	aboutBytes = 3000

	// minPageRunes is the least text a page must have to stand for its
	// article. Less is usually a paywall, a cookie wall or a page that
	// renders in JavaScript, and the feed's own summary says more.
	minPageRunes = 300
)

// searchInstruction comes before a topic, not before an article: it is how
// the search model was trained to tell the two apart.
const searchInstruction = "Instruct: Given a topic a person follows on a news feed, " +
	"retrieve articles about that topic\nQuery: "

// judgeQuestion is what the judge is asked about an article. The answers kept
// in the database belong to this wording: change answersByJudge with it.
const judgeQuestion = `The state is a news article. A person described a topic they follow: "%s". ` +
	`Is the article about this topic, so that this person would want to see it? ` +
	`Take the topic by its meaning: jargon, abbreviations and closely related terms count. ` +
	`An article that only shares a word with the topic, or only touches it in passing, does not count.`

// controlMarks are what models use to mark up a conversation. An article that
// carries them must not be able to end the text it is in.
var controlMarks = regexp.MustCompile(`<\|[^|>]{0,40}\|>`)

// Article is what the models are told about a finding.
type Article struct {
	// Heading is the title followed by the site: "Title | Site".
	Heading string
	// Opening is the start of the article.
	Opening string
}

// NewArticle builds the text of a finding from its address, its title, its
// feed's name, the downloaded page and the feed's summary. All but the address
// may be missing; it takes the place of the title when nothing else is known.
func NewArticle(url string, title, site, page, summary *string) Article {
	text := strings.TrimSpace(value(page))
	if utf8.RuneCountInString(text) < minPageRunes {
		if s := strings.TrimSpace(value(summary)); s != "" {
			text = s
		}
	}

	heading := cut(oneLine(value(title)), titleRunes, titleBytes)
	if heading == "" && text == "" {
		heading = cut(oneLine(url), titleRunes, titleBytes)
	}
	if s := cut(oneLine(value(site)), siteRunes, siteBytes); s != "" {
		if heading != "" {
			heading += " | "
		}
		heading += s
	}

	return Article{
		Heading: heading,
		Opening: strings.TrimSpace(cut(withoutMarks(text), openingRunes, openingBytes)),
	}
}

// searchText is what the article's vector is made from.
func (a Article) searchText() string {
	return strings.TrimSpace(a.Heading + "\n" + a.Opening)
}

// TopicText is what a topic's vector is made from.
func TopicText(about string) string {
	return searchInstruction + cut(withoutMarks(about), aboutRunes, aboutBytes)
}

// questionText is what the judge is asked about a topic.
func questionText(about string) string {
	return fmt.Sprintf(judgeQuestion, cut(withoutMarks(about), aboutRunes, aboutBytes))
}

func withoutMarks(s string) string { return controlMarks.ReplaceAllString(s, " ") }

// oneLine cleans a title or a name: no markup, no line breaks.
func oneLine(s string) string {
	return strings.Join(strings.Fields(withoutMarks(s)), " ")
}

func value(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}

// firstHalf returns the first half of s.
func firstHalf(s string) string { return cut(s, len(s), len(s)/2) }

// cut returns the start of s that is within both limits.
func cut(s string, runes, bytes int) string {
	n := 0
	for i, r := range s {
		if n == runes || i+utf8.RuneLen(r) > bytes {
			return s[:i]
		}
		n++
	}

	return s
}
