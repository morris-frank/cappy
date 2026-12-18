package httpx

import (
	"errors"
	"fmt"
	"net/url"
)

// RedactURL keeps a URL's scheme, host and path and drops its user info, query
// and fragment, for every URL quoted into an error, a log line or a run record.
//
// The path is what makes a failure diagnosable — it names the method, the
// thread, the user or the artifact. The rest is where a credential travels
// when it is not a header: Graph's pre-authenticated storage URLs and a
// storage redirect's presigned query, an API key in a literature query, a
// password in user info. Even where nothing cappy sends puts one there, a
// query carries paging cursors and window bounds, and the discipline is the
// point.
func RedactURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "[unparseable url]"
	}
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	parsed.RawFragment = ""
	parsed.User = nil
	return parsed.String()
}

// RedactErr rewrites a transport error through RedactURL. *url.Error
// stringifies as "Get \"<full url>\": ...", which would reintroduce one wrap
// further out exactly what RedactURL removed. Any other error is returned as
// it is.
func RedactErr(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	return fmt.Errorf("%s %s: %w", urlErr.Op, RedactURL(urlErr.URL), urlErr.Err)
}
