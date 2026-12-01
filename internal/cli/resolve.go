package cli

import (
	"fmt"
	"io"

	"omai/internal/manager"
)

// resolveAppTarget turns a user-supplied ID, command name, display name or
// misspelling into a stable app ID. Exact matches are used without a prompt;
// uncertain matches are confirmed interactively. The boolean result reports
// whether the caller should continue (false with ExitSuccess means cancelled).
func resolveAppTarget(appManager *manager.Manager, query string, stdin io.Reader,
	stderr io.Writer, interactive bool) (string, bool, int) {
	resolution, err := appManager.ResolveApp(query)
	if err != nil {
		return "", false, runtimeError(stderr, "%v", err)
	}
	switch resolution.Outcome {
	case manager.ResolveExact:
		return resolution.ID, true, ExitSuccess
	case manager.ResolveFuzzy:
		candidate, ok := resolution.Best()
		if !ok {
			return "", false, runtimeError(stderr, "no managed app matches %q", query)
		}
		if !interactive {
			_, _ = fmt.Fprintf(stderr,
				"error: %q is not an exact app name; did you mean %s? Use an exact ID or command name in non-interactive use.\n",
				query, candidateLabel(candidate))
			return "", false, ExitFailure
		}
		confirmed, confirmErr := confirm(stdin, stderr,
			fmt.Sprintf("Did you mean %s? [y/N] ", candidateLabel(candidate)), false)
		if confirmErr != nil {
			return "", false, runtimeError(stderr, "%v", confirmErr)
		}
		if !confirmed {
			return "", false, ExitSuccess
		}
		return candidate.ID, true, ExitSuccess
	case manager.ResolveAmbiguous:
		_, _ = fmt.Fprintf(stderr, "error: %q matches multiple apps:\n", query)
		for _, candidate := range resolution.Candidates {
			_, _ = fmt.Fprintf(stderr, "  - %s\n", candidateLabel(candidate))
		}
		_, _ = io.WriteString(stderr, "Use an exact ID or command name to choose one.\n")
		return "", false, ExitFailure
	default:
		_, _ = fmt.Fprintf(stderr, "error: no managed app matches %q.\n", query)
		if len(resolution.Candidates) != 0 {
			_, _ = io.WriteString(stderr, "Closest matches:\n")
			for _, candidate := range resolution.Candidates {
				_, _ = fmt.Fprintf(stderr, "  - %s\n", candidateLabel(candidate))
			}
		}
		return "", false, ExitFailure
	}
}

func candidateLabel(candidate manager.AppCandidate) string {
	return fmt.Sprintf("%s (ID %s, command %s)",
		candidate.DisplayName, candidate.ID, candidate.CommandName)
}
