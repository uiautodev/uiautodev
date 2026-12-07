package webserver

import (
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/cluster"
	"github.com/uiautodev/uiautodev/webserver/device"
)

var activeClusterMaster atomic.Pointer[cluster.Master]

func getActiveClusterMaster() *cluster.Master {
	return activeClusterMaster.Load()
}

func setActiveClusterMaster(master *cluster.Master) {
	activeClusterMaster.Store(master)
}

// releaseOfflineSlaveSessions drops presence sessions for devices that were
// last cached under a slave that just went offline. The devices are unreachable
// until it reconnects, so keeping their sessions would leave them occupied
// after recovery even though nobody could use them in the meantime.
func releaseOfflineSlaveSessions(slaveID string, deviceIDs []string) {
	released := 0
	for _, deviceID := range deviceIDs {
		if !presenceManagerInstance.HasDeviceSessions(deviceID) {
			continue
		}
		presenceManagerInstance.ReleaseOfflineDevice(deviceID)
		released++
	}
	if released > 0 {
		slog.Info("cluster: released sessions of offline slave", "slave", slaveID, "devices", released)
	}
}

var snapshotCache struct {
	mu   sync.Mutex
	at   time.Time
	data cluster.Snapshot
}

// Returns the aggregated device inventory of this cluster node.
//
// Request: query `visited`: comma-separated node ids used to break cycles
// Params: query visited: string "Comma-separated node ids used to break cycles.", query scope: string enum(all) "Set to all to include nested devices."
// Response: APIResponse<cluster.Snapshot>
func clusterDevicesHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		snapshotCache.mu.Lock()
		if time.Since(snapshotCache.at) > 30*time.Second || snapshotCache.data.Devices == nil {
			snapshotCache.data = buildClusterSnapshot()
			snapshotCache.at = time.Now()
		}
		snapshot := snapshotCache.data
		snapshotCache.mu.Unlock()

		master := clusterMasterFrom(c)
		visited := parseVisitedNodeIDs(c)
		nodeID := ""
		if master != nil {
			nodeID = master.NodeID()
		}
		filter := deviceAccessFrom(c)

		devices := make([]cluster.Device, 0, len(snapshot.Devices))
		// A requester whose chain already contains this node is this node
		// itself (or a cycle): local devices would be duplicates.
		if nodeID == "" || !visited[nodeID] {
			for _, dev := range snapshot.Devices {
				if !filter.Allowed(dev.ID) {
					continue
				}
				if nodeID != "" {
					dev.Chain = []string{nodeID}
				}
				devices = append(devices, dev)
			}
		}
		// scope=all also returns devices aggregated from this node's own
		// slaves; upstream masters request it when nested devices are enabled.
		if c.QueryParam("scope") == "all" && master != nil {
			for _, dev := range master.RemoteDevicesFiltered("", visited) {
				if filter.Allowed(dev.ID) {
					devices = append(devices, dev)
				}
			}
		}
		return c.JSON(http.StatusOK, APIResponse{
			Code:    0,
			Message: "ok",
			Data:    cluster.Snapshot{Devices: devices, UpdatedAt: snapshot.UpdatedAt},
		})
	}
}

// buildClusterSnapshot collects every local device for the cluster inventory.
// The result is cached process-wide, so the device access filter is applied by
// clusterDevicesHandler on each response instead of here: a slave with an allow
// or deny list then reports only the permitted devices to its master.
func buildClusterSnapshot() cluster.Snapshot {
	devices := make([]cluster.Device, 0)
	for _, deviceType := range allDeviceTypes() {
		manager := device.NewDeviceManager(deviceType)
		if manager == nil {
			continue
		}
		serials, err := manager.ListSerials()
		if err != nil {
			slog.Warn("cluster: list devices failed", "platform", deviceType.String(), "error", err)
			continue
		}
		for _, serial := range serials {
			id := serialID(deviceType, serial)
			props, _ := localDeviceProps(id, serial)
			devices = append(devices, cluster.Device{
				ID:       id,
				Platform: deviceType.String(),
				Props:    props,
				Disabled: false,
			})
		}
	}
	return cluster.Snapshot{Devices: devices, UpdatedAt: time.Now()}
}

// invalidateClusterSnapshotCache forces the next cluster inventory request to
// rebuild, so freshly warmed device props reach upstream masters sooner.
func invalidateClusterSnapshotCache() {
	snapshotCache.mu.Lock()
	snapshotCache.at = time.Time{}
	snapshotCache.mu.Unlock()
}
