package app

import "strings"

// Page values (internal/store/pagevalues.go): the page's drafts, failed sends
// and settings, kept sealed under this account instead of in the browser.

// PageValues returns every value the page has kept for this account.
func (s *Service) PageValues() (map[string]string, error) {
	return s.store.PageValues()
}

// WritePageValues applies one batch of the page's changes. The words of a
// message whose send has settled (dropOutboxRow) are not written again: such a
// write is late, from a page that did not live to hear the answer. It is taken
// out of set, so the caller does not pass it on to the other pages either.
func (s *Service) WritePageValues(set map[string]string, del []string) error {
	s.settledMu.Lock()
	defer s.settledMu.Unlock()
	for k := range set {
		if id, ok := strings.CutPrefix(k, outboxRowKey); ok {
			_, settled := s.settledSends[id]
			if _, old := s.settledOld[id]; settled || old {
				delete(set, k)
			}
		}
	}
	return s.store.WritePageValues(set, del)
}

// PageKey is the key the page seals its own database's records under.
func (s *Service) PageKey() ([]byte, error) {
	return s.store.PageKey()
}
