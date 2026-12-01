package manager

import (
	"cmp"
	"slices"

	"omai/internal/manifest"
)

// ResolveOutcome describes how confidently a user query identified an app.
type ResolveOutcome uint8

const (
	// ResolveNoMatch means no managed app is similar enough to the query.
	ResolveNoMatch ResolveOutcome = iota
	// ResolveExact means the query is an exact ID, command name, display name,
	// or meaningful ID segment.
	ResolveExact
	// ResolveFuzzy means one app is the clear best match, but the query is not
	// an exact name and should be confirmed.
	ResolveFuzzy
	// ResolveAmbiguous means several apps are similarly plausible.
	ResolveAmbiguous
)

// AppCandidate is a managed app that may be what the user meant.
type AppCandidate struct {
	ID          string
	DisplayName string
	CommandName string
	Score       float64
}

// AppResolution is the result of resolving a user-supplied name. Fuzzy and
// ambiguous results include candidates ordered by descending score so the CLI
// can ask for confirmation. No-match results may include weaker suggestions.
type AppResolution struct {
	Outcome    ResolveOutcome
	ID         string
	Candidates []AppCandidate
}

// Best returns the highest-scoring candidate, if any.
func (resolution AppResolution) Best() (AppCandidate, bool) {
	if len(resolution.Candidates) == 0 {
		return AppCandidate{}, false
	}
	return resolution.Candidates[0], true
}

// ResolveApp identifies a managed app from an ID, command name, display name,
// ID segment, acronym, or a close misspelling of one of those. It never
// prompts; callers decide whether a fuzzy result needs confirmation.
func (manager *Manager) ResolveApp(query string) (AppResolution, error) {
	normalizedQuery := normalizeAppName(query)
	if normalizedQuery == "" {
		return AppResolution{}, nil
	}
	values, err := manager.store.List()
	if err != nil {
		return AppResolution{}, err
	}

	var strong, weak []AppCandidate
	for _, value := range values {
		switch appIdentityStrength(value, normalizedQuery) {
		case 2:
			strong = append(strong, newAppCandidate(value, 1))
		case 1:
			weak = append(weak, newAppCandidate(value, 1))
		}
	}
	exact := strong
	if len(exact) == 0 {
		exact = weak
	}
	if len(exact) == 1 {
		return AppResolution{Outcome: ResolveExact, ID: exact[0].ID, Candidates: exact}, nil
	}
	if len(exact) > 1 {
		return AppResolution{Outcome: ResolveAmbiguous, Candidates: exact}, nil
	}

	queryName := newNameQuery(query)
	scored := make([]scoredApp, 0, len(values))
	for _, value := range values {
		score := queryName.score(appFuzzyKeys(value))
		if score > 0 {
			scored = append(scored, scoredApp{value: value, score: score})
		}
	}
	slices.SortStableFunc(scored, func(left, right scoredApp) int {
		return cmp.Compare(right.score, left.score)
	})
	if len(scored) == 0 || scored[0].score < nameScoreThreshold {
		return AppResolution{
			Outcome:    ResolveNoMatch,
			Candidates: rankedCandidates(scored, nameSuggestionThreshold, maxNameSuggestions),
		}, nil
	}

	candidates := rankedCandidates(scored, nameScoreThreshold, maxNameCandidates)
	result := AppResolution{Outcome: ResolveFuzzy, ID: candidates[0].ID, Candidates: candidates}
	if len(candidates) > 1 && candidates[0].Score-candidates[1].Score < nameScoreAmbiguity {
		result.Outcome = ResolveAmbiguous
		result.ID = ""
	}
	return result, nil
}

// appIdentityStrength ranks exact identities so a display name or command
// always beats a bare ID segment. It returns 2 for strong identities, 1 for a
// generated slug or final ID segment, and 0 for no exact match.
func appIdentityStrength(value manifest.Manifest, normalizedQuery string) int {
	for _, name := range []string{value.ID, value.DisplayName, value.CommandName} {
		if normalizeAppName(name) == normalizedQuery {
			return 2
		}
	}
	if slug := generatedIDSlug(value.ID); slug != "" {
		if normalizeAppName(slug) == normalizedQuery {
			return 1
		}
		return 0
	}
	if segment := idLastSegment(value.ID); segment != "" && normalizeAppName(segment) == normalizedQuery {
		return 1
	}
	return 0
}

// appFuzzyKeys intentionally excludes generated IDs: their final hash segment
// is noise, while the readable slug is already included.
func appFuzzyKeys(value manifest.Manifest) []nameKey {
	keys := candidateNameKeys(value.DisplayName)
	keys = append(keys, candidateNameKeys(value.CommandName)...)
	if slug := generatedIDSlug(value.ID); slug != "" {
		keys = append(keys, candidateNameKeys(slug)...)
	} else {
		keys = append(keys, candidateNameKeys(value.ID)...)
		if segment := idLastSegment(value.ID); segment != "" {
			keys = append(keys, candidateNameKeys(segment)...)
		}
	}
	return uniqueNameKeys(keys)
}

type scoredApp struct {
	value manifest.Manifest
	score float64
}

func rankedCandidates(scored []scoredApp, minimum float64, limit int) []AppCandidate {
	candidates := make([]AppCandidate, 0, min(limit, len(scored)))
	for _, item := range scored {
		if len(candidates) == limit || item.score < minimum {
			break
		}
		candidates = append(candidates, newAppCandidate(item.value, item.score))
	}
	return candidates
}

func newAppCandidate(value manifest.Manifest, score float64) AppCandidate {
	return AppCandidate{
		ID:          value.ID,
		DisplayName: value.DisplayName,
		CommandName: value.CommandName,
		Score:       score,
	}
}
