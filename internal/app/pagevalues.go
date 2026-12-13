package app

// Page values (internal/store/pagevalues.go): the page's drafts, failed sends
// and settings, kept sealed under this account instead of in the browser.

// PageValues returns every value the page has kept for this account.
func (s *Service) PageValues() (map[string]string, error) {
	return s.store.PageValues()
}

// WritePageValues applies one batch of the page's changes.
func (s *Service) WritePageValues(set map[string]string, del []string) error {
	return s.store.WritePageValues(set, del)
}

// PageKey is the key the page seals its own database's records under.
func (s *Service) PageKey() ([]byte, error) {
	return s.store.PageKey()
}
