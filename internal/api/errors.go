package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

type Issue struct {
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

// Error is a non-2xx answer from the API.
type Error struct {
	Status  int
	Message string
	Issues  []Issue
}

func (e *Error) Error() string { return e.Message }

func IsNotFound(err error) bool {
	var apiErr *Error
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound
}

var (
	htmlTitle = regexp.MustCompile(`(?is)<title>(.*?)</title>`)
	spaces    = regexp.MustCompile(`\s+`)
)

func newError(status int, header http.Header, body []byte) *Error {
	e := &Error{Status: status}

	var parsed struct {
		Error   string  `json:"error"`
		Message string  `json:"message"`
		Issues  []Issue `json:"issues"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		e.Message, e.Issues = parsed.Error, parsed.Issues
		if e.Message == "" {
			e.Message = parsed.Message
		}
	} else if m := htmlTitle.FindSubmatch(body); m != nil {
		// Proxies in front of the API answer with HTML pages.
		title := strings.TrimSpace(spaces.ReplaceAllString(string(m[1]), " "))
		e.Message = fmt.Sprintf("The API is unavailable (HTTP %d: %s).", status, title)
	}

	if e.Message == "" {
		e.Message = fmt.Sprintf("The API answered with HTTP %d %s.", status, http.StatusText(status))
	}
	if status == http.StatusTooManyRequests {
		e.Message += fmt.Sprintf(" (retry after %s)", retryAfter(header, 5*time.Second).Round(time.Second))
	}
	return e
}
