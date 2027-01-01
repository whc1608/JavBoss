package javdb

import "javboss/internal/jav/scrape/internal/htmlutil"

// SearchMovieURLsFromHTML returns the detail page URLs of search results whose
// code exactly matches code. Relative links resolve against pageURL.
func SearchMovieURLsFromHTML(body []byte, code, pageURL string) ([]string, error) {
	doc, err := htmlutil.ParseHTMLDocument(body)
	if err != nil {
		return nil, err
	}
	return findJavDBSearchResultURLs(doc, code, pageURL), nil
}
