package legal

import (
	"regexp"
	"strconv"
	"strings"
)

// ChangeKind says what happened to a block of text or to a run of words.
type ChangeKind string

const (
	Equal   ChangeKind = "equal"
	Added   ChangeKind = "added"
	Removed ChangeKind = "removed"
	Changed ChangeKind = "changed"
)

// Segment is a run of words that is equal, added or removed.
type Segment struct {
	Kind ChangeKind
	Text string
}

// Change is one added, removed or reworded block (heading, paragraph, list
// item or table row).
type Change struct {
	Kind ChangeKind
	// Section is the heading the block stands under.
	Section  string
	Segments []Segment
}

// minSimilarity is the word overlap from which two blocks count as one
// reworded block.
const minSimilarity = 0.4

type block struct {
	text    string
	section string
	words   []string
}

var (
	headingRe  = regexp.MustCompile(`^#{1,6}\s+(.*)$`)
	bulletRe   = regexp.MustCompile(`^\s*[-*+]\s+(.*)$`)
	orderedRe  = regexp.MustCompile(`^\s*(\d{1,9})[.)]\s+(.*)$`)
	tableRowRe = regexp.MustCompile(`^\s*\|(.*)\|\s*$`)
	tableSepRe = regexp.MustCompile(`^[\s|:-]+$`)
	linkRe     = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)\)`)
	emphasisRe = regexp.MustCompile("\\*\\*|\\*|`")
	wordRe     = regexp.MustCompile(`\s*\S+`)
)

// plainText strips inline Markdown. A link keeps its target when the text does
// not already show it.
func plainText(s string) string {
	s = linkRe.ReplaceAllStringFunc(s, func(m string) string {
		parts := linkRe.FindStringSubmatch(m)
		text, target := parts[1], strings.TrimPrefix(parts[2], "mailto:")
		if text == target || strings.TrimPrefix(target, "https://") == text {
			return text
		}
		return text + " (" + target + ")"
	})
	return strings.Join(strings.Fields(emphasisRe.ReplaceAllString(s, "")), " ")
}

// blocks splits Markdown into headings, paragraphs, list items and table rows.
// A number counts as text where it does not continue its list, and only "1."
// starts a list inside a paragraph, as in CommonMark.
func blocks(markdown string) []block {
	var out []block
	var pending []string
	inItem, nextNumber := false, 1
	section := ""
	flush := func() {
		if text := plainText(strings.Join(pending, " ")); text != "" {
			out = append(out, block{text: text, section: section, words: wordRe.FindAllString(text, -1)})
		}
		pending, inItem = nil, false
	}
	ordered := func(line string) (int, string, bool) {
		m := orderedRe.FindStringSubmatch(line)
		if m == nil {
			return 0, "", false
		}
		number, err := strconv.Atoi(m[1])
		if err != nil || (len(pending) > 0 && !inItem && number != 1) {
			return 0, "", false
		}
		return number, m[2], true
	}
	for line := range strings.SplitSeq(markdown, "\n") {
		switch {
		case strings.TrimSpace(line) == "":
			flush()
		case headingRe.MatchString(line):
			flush()
			nextNumber = 1
			section = plainText(headingRe.FindStringSubmatch(line)[1])
			pending = []string{section}
			flush()
		case tableRowRe.MatchString(line):
			flush()
			if !tableSepRe.MatchString(line) {
				cells := strings.Split(tableRowRe.FindStringSubmatch(line)[1], "|")
				for i := range cells {
					cells[i] = strings.TrimSpace(cells[i])
				}
				pending = []string{strings.Join(cells, " – ")}
				flush()
			}
		case bulletRe.MatchString(line):
			flush()
			pending, inItem = []string{bulletRe.FindStringSubmatch(line)[1]}, true
		default:
			number, text, ok := ordered(line)
			if !ok {
				if len(pending) == 0 && line == strings.TrimLeft(line, " \t") {
					nextNumber = 1
				}
				pending = append(pending, line)
				continue
			}
			flush()
			if number != 1 && number != nextNumber {
				text = strings.TrimSpace(line)
			}
			pending, inItem, nextNumber = []string{text}, true, number+1
		}
	}
	flush()
	return out
}

// Diff lists every block that differs between two Markdown texts, in the order
// of the newer text.
func Diff(older, newer string) []Change {
	a, b := blocks(older), blocks(newer)

	// score[i][j] is the best alignment of a[i:] with b[j:].
	score := make([][]float64, len(a)+1)
	for i := range score {
		score[i] = make([]float64, len(b)+1)
	}
	pair := make([][]float64, len(a))
	for i := len(a) - 1; i >= 0; i-- {
		pair[i] = make([]float64, len(b))
		for j := len(b) - 1; j >= 0; j-- {
			pair[i][j] = similarity(a[i], b[j])
			score[i][j] = max(score[i+1][j], score[i][j+1])
			if pair[i][j] >= minSimilarity {
				score[i][j] = max(score[i][j], pair[i][j]+score[i+1][j+1])
			}
		}
	}

	changes := []Change{}
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && pair[i][j] >= minSimilarity &&
			score[i][j] == pair[i][j]+score[i+1][j+1]:
			if a[i].text != b[j].text {
				changes = append(changes, Change{Changed, b[j].section, diffWords(a[i].words, b[j].words)})
			}
			i, j = i+1, j+1
		case j == len(b) || (i < len(a) && score[i][j] == score[i+1][j]):
			changes = append(changes, Change{Removed, a[i].section, []Segment{{Removed, a[i].text}}})
			i++
		default:
			changes = append(changes, Change{Added, b[j].section, []Segment{{Added, b[j].text}}})
			j++
		}
	}
	return changes
}

// similarity is the share of words two blocks have in common, above 1 for
// identical blocks.
func similarity(a, b block) float64 {
	if a.text == b.text {
		return 2
	}
	counts := make(map[string]int, len(a.words))
	for _, w := range a.words {
		counts[strings.TrimSpace(w)]++
	}
	common := 0
	for _, w := range b.words {
		if key := strings.TrimSpace(w); counts[key] > 0 {
			counts[key]--
			common++
		}
	}
	return 2 * float64(common) / float64(len(a.words)+len(b.words))
}

// diffWords merges the longest common word sequence into segments.
func diffWords(a, b []string) []Segment {
	same := func(i, j int) bool { return strings.TrimSpace(a[i]) == strings.TrimSpace(b[j]) }
	length := make([][]int, len(a)+1)
	for i := range length {
		length[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if same(i, j) {
				length[i][j] = length[i+1][j+1] + 1
			} else {
				length[i][j] = max(length[i+1][j], length[i][j+1])
			}
		}
	}

	var segments []Segment
	add := func(kind ChangeKind, word string) {
		if n := len(segments); n > 0 && segments[n-1].Kind == kind {
			segments[n-1].Text += word
			return
		}
		segments = append(segments, Segment{kind, word})
	}
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && same(i, j):
			add(Equal, b[j])
			i, j = i+1, j+1
		case j == len(b) || (i < len(a) && length[i+1][j] >= length[i][j+1]):
			add(Removed, a[i])
			i++
		default:
			add(Added, b[j])
			j++
		}
	}
	return segments
}
