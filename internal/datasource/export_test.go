package datasource

// CheckPush runs the check the Manager makes every second, so tests set the clock instead of waiting.
func (m *Manager) CheckPush() { m.checkPush() }
