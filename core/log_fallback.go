package core

import (
	"log"
	"log/slog"
	"net/url"
	"regexp"
	"strings"

	"github.com/AbdullahZaher/ruxbase/tools/logger"
)

// ruxbase: the error entries of a log batch that can't be stored are printed to
// stderr, so that the failures during a database outage are not lost.

const (
	fallbackMaxEntries = 20
	fallbackMaxLength  = 500
)

var fallbackRedactions = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{regexp.MustCompile(`eyJ[\w-]*\.[\w-]*\.[\w-]*`), "***"},                                     // JWT
	{regexp.MustCompile(`rx_svc_\w+`), "***"},                                                    // service account key
	{regexp.MustCompile(`(?i)(bearer|basic)\s+\S+`), "***"},                                      // authorization credentials
	{regexp.MustCompile(`(?i)((authorization|cookie|signature)["']?\s*[=:]\s*)[^\n]+`), "$1***"}, // headers
	{regexp.MustCompile(`\?[^\s"']+`), "?***"},                                                   // query string
	// a quoted value is hidden as a whole, also when it has spaces or isn't closed
	{regexp.MustCompile(`(?i)(password|passwd|pwd|token|secret|key)(["']?\s*[=:]\s*)("(?:\\.|[^"\\])*"?|'(?:\\.|[^'\\])*'?|\S+)`), "$1$2***"},
	{regexp.MustCompile(`: "[^"]*"`), `: "***"`}, // values echoed by the database
}

var fallbackURLPattern = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s"'<>]+`)

// trimLogURL keeps only the scheme and host of an absolute URL, because its
// user info, path and query can hold secrets.
func trimLogURL(raw string) string {
	scheme, _, _ := strings.Cut(raw, "://")

	u, err := url.Parse(raw)
	// an "@" without user info means that the password wasn't recognized
	if err != nil || (u.User == nil && strings.Contains(raw, "@")) {
		return scheme + "://***"
	}

	trimmed := scheme + "://" + u.Host
	if u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		trimmed += "/***"
	}

	return trimmed
}

// printFailedLogs writes the error level entries to the standard logger.
//
// Only the message and the error are printed because the other attributes can
// hold request data.
func printFailedLogs(logs []*logger.Log) {
	printed, omitted := 0, 0

	for _, l := range logs {
		if l.Level < slog.LevelError {
			continue
		}
		if printed == fallbackMaxEntries {
			omitted++
			continue
		}
		printed++

		message := l.Message
		if l.Data["type"] == "request" {
			message, _, _ = strings.Cut(message, "?")
		}
		cause, _ := l.Data["error"].(string)

		log.Printf("Unsaved log entry: time=%s level=%s message=%q error=%q",
			l.Time.UTC().Format("2006-01-02T15:04:05.000Z"), l.Level, redactLogText(message), redactLogText(cause))
	}

	if omitted > 0 {
		log.Printf("Unsaved log entries: %d more errors omitted", omitted)
	}
}

func redactLogText(text string) string {
	// the failed query can have inline values
	text, _, _ = strings.Cut(text, "; failed query:")

	text = fallbackURLPattern.ReplaceAllStringFunc(text, trimLogURL)

	for _, r := range fallbackRedactions {
		text = r.pattern.ReplaceAllString(text, r.replacement)
	}

	return cutLogText(text)
}

func cutLogText(text string) string {
	if len(text) <= fallbackMaxLength {
		return text
	}
	return strings.ToValidUTF8(text[:fallbackMaxLength], "") + "..."
}
