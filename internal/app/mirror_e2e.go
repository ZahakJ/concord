//go:build e2ehooks

package app

import "github.com/ZahakJ/concord/internal/domain"

// E2ESendWithOrigin sends a message with an origin whatever the policy says:
// the e2e suite's forger. Compiled only with -tags e2ehooks.
func (s *Service) E2ESendWithOrigin(channelID, content, sendID string, in MirrorInput) (domain.Message, error) {
	return s.sendWithOrigin(channelID, content, sendID, in)
}
