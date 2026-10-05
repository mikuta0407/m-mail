package imap

import "github.com/mikuta0407/m-mail/internal/notify"

// Broker returns the notification broker the manager publishes to, so
// components holding the manager (e.g. the outbox worker) can notify
// clients too. It may be nil.
func (m *AccountManager) Broker() *notify.Broker {
	return m.broker
}
