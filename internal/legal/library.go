// Package legal loads the operator's versioned legal documents and compares
// their versions.
package legal

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// DocumentType names one kind of legal document; it is also its folder name.
type DocumentType string

const (
	Terms   DocumentType = "terms"
	Privacy DocumentType = "privacy"
)

// Types lists every supported document type in display order.
var Types = []DocumentType{Terms, Privacy}

// DefaultLanguage is served when a version lacks the requested language.
const DefaultLanguage = "en"

// maxDocumentBytes bounds one document file.
const maxDocumentBytes = 512 << 10

var (
	// ErrNotFound marks a document type or version the library does not hold.
	ErrNotFound = errors.New("legal document not found")

	fileNameRe = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})\.([a-z]{2})\.md$`)
)

// Ref identifies one version of a document.
type Ref struct {
	Type    DocumentType
	Version string
}

// Document is one version of a document in one language.
type Document struct {
	Ref
	Language string
	Title    string
	Markdown string
}

// Library holds every published document version in memory.
type Library struct {
	// texts maps type, version and language to Markdown.
	texts map[DocumentType]map[string]map[string]string
	// versions lists each type's versions, oldest first.
	versions map[DocumentType][]string
	diffs    sync.Map
}

// Load reads <root>/<type>/<YYYY-MM-DD>.<language>.md. A missing type folder
// is an unpublished document; a Markdown file with any other name is an error.
func Load(root string) (*Library, error) {
	lib := &Library{
		texts:    map[DocumentType]map[string]map[string]string{},
		versions: map[DocumentType][]string{},
	}
	if info, err := os.Stat(root); err != nil {
		return nil, err
	} else if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", root)
	}
	for _, docType := range Types {
		dir := filepath.Join(root, string(docType))
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if entry.IsDir() || filepath.Ext(entry.Name()) != ".md" {
				continue
			}
			if err := lib.add(docType, dir, entry.Name()); err != nil {
				return nil, err
			}
		}
		if len(lib.texts[docType]) == 0 {
			continue
		}
		for version := range lib.texts[docType] {
			lib.versions[docType] = append(lib.versions[docType], version)
		}
		sort.Strings(lib.versions[docType])
	}
	return lib, nil
}

func (l *Library) add(docType DocumentType, dir, name string) error {
	path := filepath.Join(dir, name)
	m := fileNameRe.FindStringSubmatch(name)
	if m == nil {
		return fmt.Errorf("%s: expected a name like 2027-01-31.en.md", path)
	}
	version, language := m[1], m[2]
	if _, err := time.Parse(time.DateOnly, version); err != nil {
		return fmt.Errorf("%s: invalid date in name", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Size() > maxDocumentBytes {
		return fmt.Errorf("%s: larger than %d bytes", path, maxDocumentBytes)
	}
	body, err := os.ReadFile(path) // #nosec G304 -- operator-configured folder, fixed name pattern.
	if err != nil {
		return err
	}
	text := strings.ReplaceAll(string(body), "\r\n", "\n")
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("%s: empty document", path)
	}
	if l.texts[docType] == nil {
		l.texts[docType] = map[string]map[string]string{}
	}
	if l.texts[docType][version] == nil {
		l.texts[docType][version] = map[string]string{}
	}
	l.texts[docType][version][language] = text
	return nil
}

// Empty reports whether the library holds no document at all.
func (l *Library) Empty() bool { return len(l.versions) == 0 }

// Versions returns the versions of a document in effect at now, oldest first.
func (l *Library) Versions(docType DocumentType, now time.Time) []string {
	today := now.UTC().Format(time.DateOnly)
	all := l.versions[docType]
	return all[:sort.Search(len(all), func(i int) bool { return all[i] > today })]
}

// Current returns the version of each published document in effect at now.
func (l *Library) Current(now time.Time) []Ref {
	var refs []Ref
	for _, docType := range Types {
		if versions := l.Versions(docType, now); len(versions) > 0 {
			refs = append(refs, Ref{Type: docType, Version: versions[len(versions)-1]})
		}
	}
	return refs
}

// Document returns one version in the requested language, or in
// DefaultLanguage, or in the first language available.
func (l *Library) Document(ref Ref, language string) (*Document, error) {
	texts := l.texts[ref.Type][ref.Version]
	if len(texts) == 0 {
		return nil, ErrNotFound
	}
	if texts[language] == "" {
		language = DefaultLanguage
	}
	if texts[language] == "" {
		available := make([]string, 0, len(texts))
		for lang := range texts {
			available = append(available, lang)
		}
		sort.Strings(available)
		language = available[0]
	}
	text := texts[language]
	return &Document{Ref: ref, Language: language, Title: titleOf(text), Markdown: text}, nil
}

// Changes compares two versions of a document in the requested language, or in
// DefaultLanguage, or in the first language both have, and returns the language
// compared. Versions without a common language answer ErrNotFound.
func (l *Library) Changes(docType DocumentType, from, to, language string) ([]Change, string, error) {
	older, newer, err := l.sameLanguage(docType, from, to, language)
	if err != nil {
		return nil, "", err
	}
	key := [4]string{string(docType), from, to, newer.Language}
	if cached, ok := l.diffs.Load(key); ok {
		return cached.([]Change), newer.Language, nil
	}
	changes := Diff(older.Markdown, newer.Markdown)
	l.diffs.Store(key, changes)
	return changes, newer.Language, nil
}

func (l *Library) sameLanguage(docType DocumentType, from, to, language string) (older, newer *Document, err error) {
	olderTexts, newerTexts := l.texts[docType][from], l.texts[docType][to]
	shared := func(lang string) bool { return olderTexts[lang] != "" && newerTexts[lang] != "" }
	candidates := []string{language, DefaultLanguage}
	for _, lang := range append(candidates, slices.Sorted(maps.Keys(newerTexts))...) {
		if !shared(lang) {
			continue
		}
		if older, err = l.Document(Ref{docType, from}, lang); err != nil {
			return nil, nil, err
		}
		newer, err = l.Document(Ref{docType, to}, lang)
		return older, newer, err
	}
	return nil, nil, ErrNotFound
}

func titleOf(markdown string) string {
	for line := range strings.SplitSeq(markdown, "\n") {
		if title, ok := strings.CutPrefix(line, "# "); ok {
			return plainText(title)
		}
	}
	return ""
}
