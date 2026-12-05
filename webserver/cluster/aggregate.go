package cluster

import (
	"context"
	"sort"
)

// SlaveIDs returns the IDs of the slaves the master currently knows about.
func (m *Master) SlaveIDs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.slaves))
	for id := range m.slaves {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// GetJSON reads one slave API resource into out. It lets the master aggregate
// data that lives on its slaves, such as asynchronous task lists.
func (m *Master) GetJSON(ctx context.Context, slaveID, path string, out any) error {
	return m.getJSON(ctx, slaveID, path, out)
}
