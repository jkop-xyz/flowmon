package notify

import (
	"context"
	"errors"
	"fmt"
	"maps"
)

// ErrChannelUnusable is a Channel that can't send: it is off, or its settings or secrets
// are unreadable.
var ErrChannelUnusable = errors.New("the channel can't be used")

// SendMessage sends m through the stored Channel id. A Channel that is off is not used.
func (m *Manager) SendMessage(ctx context.Context, id string, msg Message) error {
	m.mu.Lock()
	e, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return ErrNotFound
	}
	problem, enabled, kind, owner, settings, secrets := e.problem, e.enabled, e.kind, e.owner, maps.Clone(e.settings), maps.Clone(e.secrets)
	m.mu.Unlock()
	if problem != "" {
		return fmt.Errorf("%w: %s", ErrChannelUnusable, problem)
	}
	if !enabled {
		return fmt.Errorf("%w: it is switched off", ErrChannelUnusable)
	}
	pub := m.publicURL()
	ch, err := kinds[kind].New(settings, secrets, Env{Client: m.client, UserAgent: m.userAgent, PublicURL: pub, HideReplyBody: owner != ""})
	if err != nil {
		return err
	}
	return ch.Send(ctx, msg)
}
