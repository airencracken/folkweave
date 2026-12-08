package folkweave

import (
	"net/url"
	"regexp"

	"github.com/airencracken/comfylib/navigation"
)

type readingBack struct {
	URL   string
	Label string
}

var (
	profilePath  = regexp.MustCompile(`^/people/[1-9][0-9]{0,18}$`)
	postAnchor   = regexp.MustCompile(`^post-[1-9][0-9]{0,18}$`)
	inboxAnchor  = regexp.MustCompile(`^inbox-reply-[1-9][0-9]{0,18}$`)
	searchAnchor = regexp.MustCompile(`^result(-[0-9]{1,19}){4}$`)
)

func readingList(raw string) (readingBack, bool) {
	u := navigation.Local(raw)
	if u == nil {
		return readingBack{}, false
	}
	var label string
	anchor := postAnchor
	switch u.Path {
	case "/":
		label = "Back to the timeline"
	case "/saved":
		label = "Back to saved posts"
	case "/on-this-day":
		label = "Back to On this day"
	case "/catch-up":
		label = "Back to Catch up"
	case "/replies":
		label, anchor = "Back to the reply inbox", inboxAnchor
	case "/search":
		label, anchor = "Back to search results", searchAnchor
	default:
		if !profilePath.MatchString(u.Path) {
			return readingBack{}, false
		}
		label = "Back to the member’s posts"
	}
	if u.Fragment != "" && !anchor.MatchString(u.Fragment) {
		return readingBack{}, false
	}
	return readingBack{URL: u.String(), Label: label}, true
}

func postReturn(q url.Values) readingBack {
	if values := q["return_to"]; len(values) == 1 {
		if back, ok := readingList(values[0]); ok {
			return back
		}
	}
	return readingBack{URL: "/", Label: "Back to the timeline"}
}

func readingLink(destination, returnTo string) string {
	if returnTo == "" || returnTo == "/" {
		return destination
	}
	return navigation.Link(destination, returnTo)
}

func listPostLink(destination, origin, anchor string) string {
	if origin == "" {
		return destination
	}
	return readingLink(destination, navigation.Anchor(origin, anchor))
}
