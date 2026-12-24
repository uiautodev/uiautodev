package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"time"
)

// slaveLongRequestTimeout bounds waiting for responses of slave emulator
// operations (create/start/stop/reset), which can exceed the default 30-second
// response header timeout while avdmanager or simctl completes.
const slaveLongRequestTimeout = 30 * time.Minute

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

// SlaveDisplayName returns the configured display name of a known slave.
func (m *Master) SlaveDisplayName(slaveID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	state := m.slaves[slaveID]
	if state == nil {
		return ""
	}
	return state.displayName()
}

// GetJSON reads one slave API resource into out. It lets the master aggregate
// data that lives on its slaves, such as asynchronous task lists.
func (m *Master) GetJSON(ctx context.Context, slaveID, path string, out any) error {
	return m.getJSON(ctx, slaveID, path, out)
}

// DoJSON calls a slave API resource with an arbitrary HTTP method and decodes
// the response envelope into out. Errors returned by the slave keep their HTTP
// status and message in a *SlaveAPIError.
func (m *Master) DoJSON(ctx context.Context, slaveID, method, path string, body, out any) error {
	var reader *bytes.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, err := m.newSlaveRequest(ctx, method, slaveID, path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := m.newClient(slaveID, SessionControl)
	if transport, ok := client.Transport.(*http.Transport); ok && transport != nil {
		clone := transport.Clone()
		clone.ResponseHeaderTimeout = slaveLongRequestTimeout
		client = &http.Client{Transport: clone}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var envelope apiEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		if resp.StatusCode/100 != 2 {
			return &SlaveAPIError{Status: resp.StatusCode}
		}
		return err
	}
	if resp.StatusCode/100 != 2 {
		return &SlaveAPIError{Status: resp.StatusCode, Message: envelope.Message, Data: envelope.Data}
	}
	if envelope.Code != 0 {
		status := envelope.Code
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		return &SlaveAPIError{Status: status, Message: envelope.Message, Data: envelope.Data}
	}
	if out != nil && len(envelope.Data) > 0 {
		return json.Unmarshal(envelope.Data, out)
	}
	return nil
}
