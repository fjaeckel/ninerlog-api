package service

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"golang.org/x/text/unicode/norm"
)

const (
	// maxMergeSuggestions is the most pairs suggestMerges returns.
	maxMergeSuggestions = 500
	// maxMergeComparisons bounds the pairs suggestMerges compares.
	maxMergeComparisons = 500_000
	// maxNameTokens is the most words of a name that are compared.
	maxNameTokens = 6
	// minTypoLength is the shortest word a typing error is accepted in.
	minTypoLength = 4
)

// nameTitles are words that do not identify a person.
var nameTitles = map[string]bool{"dr": true, "prof": true, "dipl": true, "ing": true, "capt": true, "cpt": true}

var foldGerman = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss")

// matchRank orders the reasons from the most to the least certain.
var matchRank = map[models.ContactMatchReason]int{
	models.ContactMatchSameName:        0,
	models.ContactMatchInitial:         1,
	models.ContactMatchPartialName:     2,
	models.ContactMatchSimilarSpelling: 3,
}

// suggestMerges pairs contacts whose names look like one person's, skipping
// the pairs in apart.
func suggestMerges(contacts []*models.Contact, apart map[repository.ContactPair]bool) []models.ContactMergeSuggestion {
	tokens := make([][]string, len(contacts))
	byToken := make(map[string][]int)
	for i, c := range contacts {
		tokens[i] = nameTokens(c.Name)
		for _, t := range tokens[i] {
			if list := byToken[t]; utf8.RuneCountInString(t) > 1 && (len(list) == 0 || list[len(list)-1] != i) {
				byToken[t] = append(list, i)
			}
		}
	}

	out := []models.ContactMergeSuggestion{}
	seen := make(map[repository.ContactPair]bool)
	comparisons := 0
	// Every match shares at least one whole word.
	for i := range contacts {
		for _, t := range tokens[i] {
			for _, j := range byToken[t] {
				if j <= i {
					continue
				}
				if comparisons++; comparisons > maxMergeComparisons {
					return rankSuggestions(out)
				}
				reason, ok := matchNames(tokens[i], tokens[j])
				pair := repository.NewContactPair(contacts[i].ID, contacts[j].ID)
				if !ok || seen[pair] || apart[pair] {
					continue
				}
				seen[pair] = true
				target, source := contacts[i], contacts[j]
				if fullness(tokens[j], source.Name) > fullness(tokens[i], target.Name) {
					target, source = source, target
				}
				out = append(out, models.ContactMergeSuggestion{Target: target, Source: source, Reason: reason})
			}
		}
	}
	return rankSuggestions(out)
}

func rankSuggestions(s []models.ContactMergeSuggestion) []models.ContactMergeSuggestion {
	slices.SortStableFunc(s, func(a, b models.ContactMergeSuggestion) int {
		return cmp.Or(
			cmp.Compare(matchRank[a.Reason], matchRank[b.Reason]),
			cmp.Compare(strings.ToLower(a.Target.Name), strings.ToLower(b.Target.Name)),
			cmp.Compare(strings.ToLower(a.Source.Name), strings.ToLower(b.Source.Name)),
		)
	})
	return s[:min(len(s), maxMergeSuggestions)]
}

// nameTokens splits a name into its lower-cased words without accents,
// punctuation and titles, sorted.
func nameTokens(name string) []string {
	folded := foldGerman.Replace(norm.NFC.String(strings.ToLower(name)))
	folded = strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Mn, r) || r == '\'' || r == '’':
			return -1
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			return r
		}
		return ' '
	}, norm.NFD.String(folded))

	words := strings.Fields(folded)
	words = slices.DeleteFunc(words, func(w string) bool { return nameTitles[w] })
	words = words[:min(len(words), maxNameTokens)]
	slices.Sort(words)
	return words
}

// matchNames reports whether two token lists may name one person, and why.
func matchNames(a, b []string) (models.ContactMatchReason, bool) {
	if slices.Equal(a, b) {
		return models.ContactMatchSameName, true
	}
	restA, restB := withoutCommon(a, b), withoutCommon(b, a)

	// Initials pair off with the words they abbreviate.
	initials := false
	for i := 0; i < len(restA); i++ {
		j := slices.IndexFunc(restB, func(w string) bool { return isInitialOf(restA[i], w) || isInitialOf(w, restA[i]) })
		if j >= 0 {
			initials = true
			restA = slices.Delete(restA, i, i+1)
			restB = slices.Delete(restB, j, j+1)
			i--
		}
	}

	switch {
	case len(restA) == 0 && len(restB) == 0:
		return models.ContactMatchInitial, initials
	case len(restA) == 0 || len(restB) == 0:
		return models.ContactMatchPartialName, true
	case !initials && len(restA) == 1 && len(restB) == 1 && oneTypo(restA[0], restB[0]):
		return models.ContactMatchSimilarSpelling, true
	}
	return "", false
}

// withoutCommon returns the words of a left after removing those of b.
func withoutCommon(a, b []string) []string {
	rest := slices.Clone(a)
	for _, w := range b {
		if i := slices.Index(rest, w); i >= 0 {
			rest = slices.Delete(rest, i, i+1)
		}
	}
	return rest
}

func isInitialOf(initial, word string) bool {
	return utf8.RuneCountInString(initial) == 1 && utf8.RuneCountInString(word) > 1 && strings.HasPrefix(word, initial)
}

// oneTypo reports whether a and b differ by one inserted, missing, replaced
// or swapped letter.
func oneTypo(a, b string) bool {
	x, y := []rune(a), []rune(b)
	if len(x) > len(y) {
		x, y = y, x
	}
	if len(x) < minTypoLength || len(y)-len(x) > 1 {
		return false
	}
	i := 0
	for i < len(x) && x[i] == y[i] {
		i++
	}
	if len(x) < len(y) {
		return slices.Equal(x[i:], y[i+1:])
	}
	if i == len(x) {
		return false
	}
	if slices.Equal(x[i+1:], y[i+1:]) {
		return true
	}
	return i+1 < len(x) && x[i] == y[i+1] && x[i+1] == y[i] && slices.Equal(x[i+2:], y[i+2:])
}

// fullness ranks a name by its written-out words, then "First Last" over
// "Last, First", then its length.
func fullness(tokens []string, name string) int {
	n := 0
	for _, t := range tokens {
		if utf8.RuneCountInString(t) > 1 {
			n++
		}
	}
	rank := n*1000 + utf8.RuneCountInString(name)
	if strings.Contains(name, ",") {
		rank -= 500
	}
	return rank
}
