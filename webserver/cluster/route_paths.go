package cluster

// Cluster management routes that keep compatibility aliases.
const (
	slaveTokenPath             = "/api/v1/cluster/slaves/:slave_id/token"
	legacySlaveRotateTokenPath = "/api/v1/cluster/slaves/:slave_id/rotate-token"
)
