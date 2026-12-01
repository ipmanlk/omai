package manager

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	// nameScoreThreshold is the minimum similarity for a fuzzy match.
	nameScoreThreshold = 0.82
	// nameScoreAmbiguity is the maximum gap between the two best fuzzy scores
	// before the match is treated as ambiguous.
	nameScoreAmbiguity = 0.05
	// nameSuggestionThreshold is the minimum similarity for a "closest match"
	// hint when nothing is confident enough to confirm.
	nameSuggestionThreshold = 0.60
	// maxNameCandidates bounds interactive confirmation lists.
	maxNameCandidates = 5
	// maxNameSuggestions bounds "closest match" hints.
	maxNameSuggestions = 3
	// nameShortcutScore caps acronym and initials-only matches so they never
	// outrank a real full-name or word match.
	nameShortcutScore = 0.95
	// nameWordCoverage is the minimum fraction of a query that a candidate
	// word must cover before it counts as a strong match. It stops a short
	// generic word such as "libre" from matching "libreoffice".
	nameWordCoverage = 0.6
)

// normalizeAppName reduces a user-supplied name to lowercase letters and
// digits, folding accents and discarding separators. AppImage suffixes are
// ignored, so "Text Editor.AppImage" and "text-editor" both become
// "texteditor". Letters from non-Latin scripts are preserved.
func normalizeAppName(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = trimAppImageSuffix(value)
	value = norm.NFD.String(value)
	var result strings.Builder
	result.Grow(len(value))
	for _, character := range value {
		if unicode.Is(unicode.Mn, character) {
			continue
		}
		if unicode.IsLetter(character) || unicode.IsDigit(character) {
			result.WriteRune(character)
		}
	}
	return result.String()
}

func trimAppImageSuffix(value string) string {
	value = strings.TrimSpace(value)
	lower := strings.ToLower(value)
	for _, suffix := range []string{".appimage", " appimage", "-appimage", "_appimage"} {
		if strings.HasSuffix(lower, suffix) {
			if trimmed := strings.TrimSpace(value[:len(value)-len(suffix)]); trimmed != "" {
				return trimmed
			}
		}
	}
	return value
}

// splitNameWords splits a name on separators and camel-case boundaries.
// "Visual Studio Code" and "LibreOffice Writer" both become multiple words.
func splitNameWords(value string) []string {
	runes := []rune(strings.TrimSpace(value))
	words := make([]string, 0, 4)
	current := make([]rune, 0, len(runes))
	flush := func() {
		if len(current) == 0 {
			return
		}
		words = append(words, string(current))
		current = current[:0]
	}
	for index, character := range runes {
		if !unicode.IsLetter(character) && !unicode.IsDigit(character) {
			flush()
			continue
		}
		if len(current) > 0 {
			previous := current[len(current)-1]
			var next rune
			if index+1 < len(runes) {
				next = runes[index+1]
			}
			if startsNewNameWord(previous, character, next) {
				flush()
			}
		}
		current = append(current, character)
	}
	flush()
	return words
}

func startsNewNameWord(previous, current, next rune) bool {
	if unicode.IsLower(previous) && unicode.IsUpper(current) {
		return true
	}
	return unicode.IsUpper(previous) && unicode.IsUpper(current) && unicode.IsLower(next)
}

func normalizedNameWords(value string) []string {
	value = trimAppImageSuffix(value)
	words := splitNameWords(value)
	result := make([]string, 0, len(words))
	for _, word := range words {
		normalized := normalizeAppName(word)
		if normalized == "" || normalized == "appimage" {
			continue
		}
		result = append(result, normalized)
	}
	return result
}

type nameKeyKind uint8

const (
	nameKeyFull nameKeyKind = iota
	nameKeyWord
	nameKeyShortcut
)

type nameKey struct {
	text string
	kind nameKeyKind
}

// nameQuery holds the spellings a user might mean: the full name plus its
// acronym and initials-plus-last-word ("vs code" for "Visual Studio Code").
// Individual query words are deliberately excluded so a full product name
// does not accidentally match an unrelated app that shares one generic word.
type nameQuery struct {
	full      string
	shortcuts []string
}

func newNameQuery(value string) nameQuery {
	query := nameQuery{full: normalizeAppName(value)}
	words := normalizedNameWords(value)
	if len(words) > 1 {
		query.shortcuts = append(query.shortcuts, nameAcronym(words))
	}
	if len(words) > 2 {
		query.shortcuts = append(query.shortcuts, nameInitialsAndLast(words))
	}
	query.shortcuts = uniqueStrings(query.shortcuts)
	return query
}

// score rates the query against candidate keys. Shortcut keys are capped so
// an acronym match cannot outrank a real full-name or word match.
func (query nameQuery) score(keys []nameKey) float64 {
	best := scoreNameKeys(query.full, keys)
	for _, shortcut := range query.shortcuts {
		best = max(best, min(nameShortcutScore, scoreNameKeys(shortcut, keys)))
	}
	return best
}

func scoreNameKeys(value string, keys []nameKey) float64 {
	valueLength := utf8.RuneCountInString(value)
	best := 0.0
	for _, key := range keys {
		score := nameScoreNormalized(value, key.text)
		switch key.kind {
		case nameKeyShortcut:
			// An exact acronym or initials match is as strong as an exact
			// word, but partial shortcut matches must not beat real names.
			if score < 1 {
				score = min(score, nameShortcutScore)
			}
		case nameKeyWord:
			keyLength := utf8.RuneCountInString(key.text)
			shorter, longer := min(valueLength, keyLength), max(valueLength, keyLength)
			if longer > 0 && float64(shorter)/float64(longer) < nameWordCoverage {
				score *= float64(shorter) / (nameWordCoverage * float64(longer))
			}
		}
		best = max(best, score)
	}
	return best
}

// candidateNameKeys returns the spellings a managed app can be recognized by:
// the full name, each meaningful word, its acronym, and its initials plus last
// word. Words let "edtor" find "Text Editor"; acronyms let "vsc" find
// "Visual Studio Code".
func candidateNameKeys(value string) []nameKey {
	keys := []nameKey{{text: normalizeAppName(value), kind: nameKeyFull}}
	words := normalizedNameWords(value)
	for _, word := range words {
		if utf8.RuneCountInString(word) >= 2 {
			keys = append(keys, nameKey{text: word, kind: nameKeyWord})
		}
	}
	if len(words) > 1 {
		keys = append(keys, nameKey{text: nameAcronym(words), kind: nameKeyShortcut})
	}
	if len(words) > 2 {
		keys = append(keys, nameKey{text: nameInitialsAndLast(words), kind: nameKeyShortcut})
	}
	return uniqueNameKeys(keys)
}

func uniqueNameKeys(keys []nameKey) []nameKey {
	seen := make(map[string]struct{}, len(keys))
	result := make([]nameKey, 0, len(keys))
	for _, key := range keys {
		if key.text == "" {
			continue
		}
		if _, exists := seen[key.text]; exists {
			continue
		}
		seen[key.text] = struct{}{}
		result = append(result, key)
	}
	return result
}

func nameAcronym(words []string) string {
	if len(words) < 2 {
		return ""
	}
	var result strings.Builder
	for _, word := range words {
		character, _ := utf8.DecodeRuneInString(word)
		result.WriteRune(character)
	}
	return result.String()
}

func nameInitialsAndLast(words []string) string {
	if len(words) < 2 {
		return ""
	}
	var result strings.Builder
	for _, word := range words[:len(words)-1] {
		character, _ := utf8.DecodeRuneInString(word)
		result.WriteRune(character)
	}
	result.WriteString(words[len(words)-1])
	return result.String()
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

// appNameScore compares a query with one app name, including word, acronym,
// and initials variants. It is the scoring entry point used by the resolver.
func appNameScore(query, candidate string) float64 {
	return newNameQuery(query).score(candidateNameKeys(candidate))
}

func nameScoreNormalized(query, candidate string) float64 {
	if query == "" || candidate == "" {
		return 0
	}
	if query == candidate {
		return 1
	}
	shorter, longer := query, candidate
	if utf8.RuneCountInString(longer) < utf8.RuneCountInString(shorter) {
		shorter, longer = longer, shorter
	}
	shorterLength := utf8.RuneCountInString(shorter)
	longerLength := utf8.RuneCountInString(longer)
	if shorterLength >= 2 && strings.HasPrefix(longer, shorter) {
		return 0.9 + 0.09*float64(shorterLength)/float64(longerLength)
	}
	if shorterLength >= 3 && strings.Contains(longer, shorter) {
		return 0.88
	}
	score := jaroWinkler(query, candidate)
	distance := osaDistance(query, candidate)
	// Jaro-Winkler's match window is zero for three-character names, so a
	// single transposition such as "vcl" for "vlc" scores far too low. Accept
	// one edit for names of at least three characters.
	if shorterLength >= 3 && distance <= 1 {
		score = max(score, 0.84)
	}
	// A shared prefix can make Jaro-Winkler overstate similarity: "libreoffice"
	// and "librewolf" share six characters but are different products. Keep
	// such distant names as suggestions, never as automatic fuzzy matches.
	if distance > nameEditLimit(shorterLength) {
		return min(score, nameScoreThreshold-0.01)
	}
	return score
}

// nameEditLimit is the number of typos tolerated for a name of the given
// length. It mirrors the common did-you-mean rule of one edit per four
// characters, with at least one edit for short names.
func nameEditLimit(length int) int {
	if length <= 3 {
		return 1
	}
	return (length + 3) / 4
}

// jaro returns the Jaro similarity of two strings. Inputs are normalized, so
// rune indexing keeps multi-byte scripts correct.
func jaro(first, second string) float64 {
	if first == second {
		return 1
	}
	firstRunes, secondRunes := []rune(first), []rune(second)
	if len(firstRunes) == 0 || len(secondRunes) == 0 {
		return 0
	}
	distance := max(len(firstRunes), len(secondRunes))/2 - 1
	if distance < 0 {
		distance = 0
	}
	firstMatched := make([]bool, len(firstRunes))
	secondMatched := make([]bool, len(secondRunes))
	matches := 0
	for index, character := range firstRunes {
		start := max(index-distance, 0)
		end := min(index+distance+1, len(secondRunes))
		for candidate := start; candidate < end; candidate++ {
			if secondMatched[candidate] || character != secondRunes[candidate] {
				continue
			}
			firstMatched[index] = true
			secondMatched[candidate] = true
			matches++
			break
		}
	}
	if matches == 0 {
		return 0
	}
	transpositions := 0
	next := 0
	for index, character := range firstRunes {
		if !firstMatched[index] {
			continue
		}
		for next < len(secondMatched) && !secondMatched[next] {
			next++
		}
		if next == len(secondMatched) {
			break
		}
		if character != secondRunes[next] {
			transpositions++
		}
		next++
	}
	matched := float64(matches)
	return (matched/float64(len(firstRunes)) + matched/float64(len(secondRunes)) +
		(matched-float64(transpositions)/2)/matched) / 3
}

// jaroWinkler boosts strings sharing a common prefix, which matters for names
// like "libre-office" typed as "libreofice".
func jaroWinkler(first, second string) float64 {
	score := jaro(first, second)
	if score <= 0.7 {
		return score
	}
	firstRunes, secondRunes := []rune(first), []rune(second)
	prefix := 0
	for prefix < len(firstRunes) && prefix < len(secondRunes) && prefix < 4 {
		if firstRunes[prefix] != secondRunes[prefix] {
			break
		}
		prefix++
	}
	return score + float64(prefix)*0.1*(1-score)
}

// osaDistance returns the optimal string alignment distance: Levenshtein
// distance with adjacent transpositions counted as one edit.
func osaDistance(first, second string) int {
	firstRunes, secondRunes := []rune(first), []rune(second)
	previousPrevious := make([]int, len(secondRunes)+1)
	previous := make([]int, len(secondRunes)+1)
	current := make([]int, len(secondRunes)+1)
	for index := range previous {
		previous[index] = index
	}
	for firstIndex := 1; firstIndex <= len(firstRunes); firstIndex++ {
		current[0] = firstIndex
		for secondIndex := 1; secondIndex <= len(secondRunes); secondIndex++ {
			cost := 1
			if firstRunes[firstIndex-1] == secondRunes[secondIndex-1] {
				cost = 0
			}
			current[secondIndex] = min(
				previous[secondIndex]+1,
				current[secondIndex-1]+1,
				previous[secondIndex-1]+cost,
			)
			if firstIndex > 1 && secondIndex > 1 &&
				firstRunes[firstIndex-1] == secondRunes[secondIndex-2] &&
				firstRunes[firstIndex-2] == secondRunes[secondIndex-1] {
				current[secondIndex] = min(current[secondIndex], previousPrevious[secondIndex-2]+1)
			}
		}
		previousPrevious, previous, current = previous, current, previousPrevious
	}
	return previous[len(secondRunes)]
}

func idLastSegment(id string) string {
	if index := strings.LastIndex(id, "."); index >= 0 && index < len(id)-1 {
		return id[index+1:]
	}
	return id
}
