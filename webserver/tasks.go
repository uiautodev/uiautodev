package webserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/cluster"
	"github.com/uiautodev/uiautodev/webserver/device"
)

// TaskType names the work an asynchronous task performs.
type TaskType string

const (
	// TaskTypeAppInstall streams a package to a device and installs it.
	TaskTypeAppInstall TaskType = "app-install"
)

func (t TaskType) Valid() bool {
	return t == TaskTypeAppInstall
}

// TaskStatus is the lifecycle state of a task.
type TaskStatus string

const (
	TaskStatusQueued    TaskStatus = "queued"
	TaskStatusRunning   TaskStatus = "running"
	TaskStatusSucceeded TaskStatus = "succeeded"
	TaskStatusFailed    TaskStatus = "failed"
)

func (s TaskStatus) Valid() bool {
	switch s {
	case TaskStatusQueued, TaskStatusRunning, TaskStatusSucceeded, TaskStatusFailed:
		return true
	default:
		return false
	}
}

// Terminal reports whether the task finished successfully or not.
func (s TaskStatus) Terminal() bool {
	return s == TaskStatusSucceeded || s == TaskStatusFailed
}

// TaskStage refines a running task with the phase its implementation reached.
type TaskStage string

const (
	TaskStageDownloading TaskStage = "downloading"
	TaskStageInstalling  TaskStage = "installing"
	TaskStageFinalizing  TaskStage = "finalizing"
)

func (s TaskStage) Valid() bool {
	switch s {
	case TaskStageDownloading, TaskStageInstalling, TaskStageFinalizing:
		return true
	default:
		return false
	}
}

// TaskProgress is the live progress of a running task. Percent reaches 100
// before the task necessarily finishes; Stage finalizing means the bytes
// arrived and the device is still committing the install.
type TaskProgress struct {
	Percent int       `json:"percent"`
	Stage   TaskStage `json:"stage,omitempty"`
}

// TaskInput holds the type-specific input that describes a task.
type TaskInput struct {
	FileName string `json:"file_name,omitempty" example:"app-release.apk"`
	// URL is the package source for a server-side download; empty for an
	// uploaded package.
	URL string `json:"url,omitempty" example:"https://example.com/app-release.apk"`
}

// Task is one asynchronous operation tracked by the server.
type Task struct {
	ID         string       `json:"id" example:"tsk_1a2b3c4d5e6f7081"`
	Type       TaskType     `json:"type"`
	DeviceID   string       `json:"device_id" example:"emulator-5554"`
	Status     TaskStatus   `json:"status"`
	Progress   TaskProgress `json:"progress"`
	Input      TaskInput    `json:"input"`
	Error      string       `json:"error,omitempty" example:"install failed: INSTALL_FAILED_VERSION_DOWNGRADE"`
	CreatedAt  time.Time    `json:"created_at"`
	StartedAt  *time.Time   `json:"started_at,omitempty"`
	FinishedAt *time.Time   `json:"finished_at,omitempty"`
}

// maxRetainedTasks is a hard upper bound on finished task history. Queued and
// running tasks are never pruned and do not consume this budget; the normal
// retention rule is terminalTaskRetention.
const maxRetainedTasks = 1000

// terminalTaskRetention keeps a finished task queryable for a while so a
// client polling the result of an install does not turn a successful install
// into a spurious 404. It is a variable so tests can shorten it.
var terminalTaskRetention = 10 * time.Minute

type taskRequest struct {
	DeviceID   string
	Type       TaskType
	FileName   string
	LocalPath  string
	RemoteURL  string
	Temporary  bool
	Reserved   bool
	OnStart    func()
	OnProgress func(sent, total int64)
}

type taskJob struct {
	task       Task
	localPath  string
	remoteURL  string
	temporary  bool
	onStart    func()
	onProgress func(sent, total int64)
	done       chan struct{}
}

// taskManager runs tasks per device in creation order. A device only executes
// one task at a time, so two installs queue instead of racing on the device.
type taskManager struct {
	mu      sync.Mutex
	jobs    map[string]*taskJob
	order   []string
	queues  map[string][]string
	running map[string]bool
	// reserved counts uploads that are still reading their request body. They
	// hold a pending slot so a burst of concurrent uploads cannot bypass the
	// limit before the task exists.
	reserved int
}

var appTasks = newTaskManager()

func newTaskManager() *taskManager {
	return &taskManager{
		jobs:    make(map[string]*taskJob),
		queues:  make(map[string][]string),
		running: make(map[string]bool),
	}
}

func (m *taskManager) enqueue(req taskRequest) (*Task, error) {
	job := &taskJob{
		task: Task{
			ID:        newTaskID(),
			Type:      req.Type,
			DeviceID:  req.DeviceID,
			Status:    TaskStatusQueued,
			Input:     TaskInput{FileName: req.FileName, URL: req.RemoteURL},
			CreatedAt: time.Now().UTC(),
		},
		localPath:  req.LocalPath,
		remoteURL:  req.RemoteURL,
		temporary:  req.Temporary,
		onStart:    req.OnStart,
		onProgress: req.OnProgress,
		done:       make(chan struct{}),
	}

	m.mu.Lock()
	if req.Reserved {
		if m.reserved > 0 {
			m.reserved--
		} else if m.accountedLocked() >= maxPendingTasks {
			// A reservation should always be there; do not silently exceed the
			// limit if it was lost.
			m.mu.Unlock()
			return nil, errTooManyPending
		}
	} else if m.accountedLocked() >= maxPendingTasks {
		m.mu.Unlock()
		return nil, errTooManyPending
	}
	m.jobs[job.task.ID] = job
	m.order = append(m.order, job.task.ID)
	m.queues[req.DeviceID] = append(m.queues[req.DeviceID], job.task.ID)
	if !m.running[req.DeviceID] {
		m.running[req.DeviceID] = true
		go m.drain(req.DeviceID)
	}
	snapshot := job.task
	m.mu.Unlock()
	return &snapshot, nil
}

// reservePending atomically claims a pending slot before an upload reads its
// body. It returns false when the queue is already full.
func (m *taskManager) reservePending(limit int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.accountedLocked() >= limit {
		return false
	}
	m.reserved++
	return true
}

// releasePending returns a reservation that did not become a task.
func (m *taskManager) releasePending() {
	m.mu.Lock()
	if m.reserved > 0 {
		m.reserved--
	}
	m.mu.Unlock()
}

// accountedLocked counts queued and running tasks plus uploads that reserved a
// slot but have not enqueued yet.
func (m *taskManager) accountedLocked() int {
	count := m.reserved
	for _, job := range m.jobs {
		if !job.task.Status.Terminal() {
			count++
		}
	}
	return count
}

// drain executes queued tasks for one device until its queue is empty.
func (m *taskManager) drain(deviceID string) {
	for {
		m.mu.Lock()
		queue := m.queues[deviceID]
		if len(queue) == 0 {
			m.running[deviceID] = false
			m.mu.Unlock()
			return
		}
		id := queue[0]
		m.queues[deviceID] = queue[1:]
		job := m.jobs[id]
		started := time.Now().UTC()
		job.task.Status = TaskStatusRunning
		job.task.StartedAt = &started
		stage := TaskStageInstalling
		if job.remoteURL != "" {
			stage = TaskStageDownloading
		}
		job.task.Progress = TaskProgress{Stage: stage}
		m.mu.Unlock()

		err := m.execute(job)
		if job.temporary {
			os.Remove(job.localPath)
		}

		finished := time.Now().UTC()
		m.mu.Lock()
		job.task.FinishedAt = &finished
		if err != nil {
			job.task.Status = TaskStatusFailed
			job.task.Progress.Stage = ""
			job.task.Error = err.Error()
		} else {
			job.task.Status = TaskStatusSucceeded
			job.task.Progress = TaskProgress{Percent: 100}
		}
		close(job.done)
		m.pruneLocked()
		m.mu.Unlock()
	}
}

func (m *taskManager) execute(job *taskJob) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("task panicked: %v", recovered)
		}
	}()
	if job.task.Type != TaskTypeAppInstall {
		return fmt.Errorf("unsupported task type %q", job.task.Type)
	}
	// onStart belongs inside the recover too: it is a desktop callback and a
	// panic here used to kill the drain goroutine, leaving the device marked
	// running forever with the waiters blocked.
	if job.onStart != nil {
		job.onStart()
	}
	_, controller, err := appControllerLookup(job.task.DeviceID)
	if err != nil {
		return err
	}
	localPath := job.localPath
	if job.remoteURL != "" {
		localPath, err = downloadAppPackage(context.Background(), appPackageHTTPClient, job.remoteURL, controller.PackageExtension(), func(sent, total int64) {
			m.updateStage(job, TaskStageDownloading, sent, total)
		})
		if err != nil {
			return err
		}
		job.localPath = localPath
		m.updateStage(job, TaskStageInstalling, 0, 0)
	}
	return device.InstallAppWithProgress(controller, localPath, func(sent, total int64) {
		m.updateProgress(job, sent, total)
		if job.onProgress != nil {
			job.onProgress(sent, total)
		}
	})
}

func (m *taskManager) updateProgress(job *taskJob, sent, total int64) {
	stage := TaskStageInstalling
	if total > 0 && sent >= total {
		stage = TaskStageFinalizing
	}
	m.updateStage(job, stage, sent, total)
}

func (m *taskManager) updateStage(job *taskJob, stage TaskStage, sent, total int64) {
	percent := 0
	if total > 0 {
		percent = int(sent * 100 / total)
		if percent > 100 {
			percent = 100
		}
	}
	m.mu.Lock()
	if job.task.Status == TaskStatusRunning {
		job.task.Progress = TaskProgress{Percent: percent, Stage: stage}
	}
	m.mu.Unlock()
}

// wait blocks until the task finishes and returns its final snapshot. The job
// itself is used instead of a second map lookup: drain may prune the task
// immediately after closing done, and a wait on a successful install must not
// report it as disappeared.
func (m *taskManager) wait(id string) (Task, bool) {
	m.mu.Lock()
	job, ok := m.jobs[id]
	m.mu.Unlock()
	if !ok {
		return Task{}, false
	}
	return m.waitJob(job), true
}

// waitJob returns the final snapshot of job even if drain already pruned it
// from the map. It never looks the task up again after done closes.
func (m *taskManager) waitJob(job *taskJob) Task {
	<-job.done
	m.mu.Lock()
	snapshot := job.task
	m.mu.Unlock()
	return snapshot
}

func (m *taskManager) get(id string) (Task, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job, ok := m.jobs[id]
	if !ok {
		return Task{}, false
	}
	return job.task, true
}

// list returns tasks newest first. An empty deviceID lists every device.
func (m *taskManager) list(deviceID string) []Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	tasks := make([]Task, 0, len(m.order))
	for i := len(m.order) - 1; i >= 0; i-- {
		job := m.jobs[m.order[i]]
		if job == nil {
			continue
		}
		if deviceID != "" && job.task.DeviceID != deviceID {
			continue
		}
		tasks = append(tasks, job.task)
	}
	return tasks
}

// pending counts queued and running tasks plus uploads that reserved a slot.
func (m *taskManager) pending() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.accountedLocked()
}

// pruneLocked drops finished tasks older than terminalTaskRetention and keeps
// the terminal history under maxRetainedTasks. Pending work never consumes the
// history budget, so a full queue cannot evict a result a client still polls.
func (m *taskManager) pruneLocked() {
	now := time.Now().UTC()
	terminal := 0
	for _, id := range m.order {
		if job := m.jobs[id]; job != nil && job.task.Status.Terminal() {
			terminal++
		}
	}
	remove := terminal - maxRetainedTasks
	kept := make([]string, 0, len(m.order))
	for _, id := range m.order {
		job := m.jobs[id]
		if job != nil && job.task.Status.Terminal() {
			expired := job.task.FinishedAt != nil && now.Sub(*job.task.FinishedAt) > terminalTaskRetention
			if expired || remove > 0 {
				delete(m.jobs, id)
				remove--
				continue
			}
		}
		kept = append(kept, id)
	}
	m.order = kept
}

func newTaskID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("tsk_%d", time.Now().UnixNano())
	}
	return "tsk_" + hex.EncodeToString(b[:])
}

// Lists asynchronous tasks across all devices.
//
// Request: none
// Response: APIResponse{data: {tasks: []Task}}
//
// Tasks aggregated from a cluster slave report `device_id` in the master's
// global namespace (`r-<slave>-<local>`), the same ID used to reach the device.
func tasksListHandler(c echo.Context) error {
	filter := deviceAccessFrom(c)
	tasks := appTasks.list("")
	tasks = append(tasks, remoteTasks(c.Request().Context())...)
	visible := tasks[:0]
	for _, task := range tasks {
		if filter.Allowed(task.DeviceID) {
			visible = append(visible, task)
		}
	}
	tasks = visible
	sort.SliceStable(tasks, func(i, j int) bool {
		return tasks[i].CreatedAt.After(tasks[j].CreatedAt)
	})
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    map[string]any{"tasks": tasks},
	}, "  ")
}

// Lists asynchronous tasks for one device.
//
// Request: none
// Response: APIResponse{data: {tasks: []Task}}
//
// When the master proxies this route to a slave, each task's `device_id` is
// rewritten to the master's global namespace (`r-<slave>-<local>`).
func deviceTasksListHandler(c echo.Context) error {
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    map[string]any{"tasks": appTasks.list(c.Param("device_id"))},
	}, "  ")
}

// Returns one asynchronous task.
//
// Request: none
// Response: APIResponse<Task>
func taskGetHandler(c echo.Context) error {
	id := c.Param("task_id")
	filter := deviceAccessFrom(c)
	if task, ok := appTasks.get(id); ok {
		if filter.Allowed(task.DeviceID) {
			return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: task}, "  ")
		}
		return taskNotFound(c)
	}
	if task, ok := remoteTask(c.Request().Context(), id); ok {
		if filter.Allowed(task.DeviceID) {
			return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: task}, "  ")
		}
	}
	return taskNotFound(c)
}

func taskNotFound(c echo.Context) error {
	return c.JSONPretty(http.StatusNotFound, APIResponse{
		Code:    http.StatusNotFound,
		Message: "task not found",
	}, "  ")
}

// remoteTasks aggregates task lists from direct cluster slaves.
func remoteTasks(ctx context.Context) []Task {
	master := getActiveClusterMaster()
	if master == nil {
		return nil
	}
	var tasks []Task
	for _, slaveID := range master.SlaveIDs() {
		var payload struct {
			Tasks []Task `json:"tasks"`
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := master.GetJSON(ctx, slaveID, "/api/v1/tasks", &payload)
		cancel()
		if err != nil {
			continue
		}
		for _, task := range payload.Tasks {
			task.DeviceID = globalTaskDeviceID(slaveID, task.DeviceID)
			tasks = append(tasks, task)
		}
	}
	return tasks
}

func remoteTask(ctx context.Context, id string) (Task, bool) {
	master := getActiveClusterMaster()
	if master == nil {
		return Task{}, false
	}
	for _, slaveID := range master.SlaveIDs() {
		var task Task
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := master.GetJSON(ctx, slaveID, "/api/v1/tasks/"+url.PathEscape(id), &task)
		cancel()
		if err != nil {
			continue
		}
		task.DeviceID = globalTaskDeviceID(slaveID, task.DeviceID)
		return task, true
	}
	return Task{}, false
}

// globalTaskDeviceID maps a slave-local device ID into the master namespace.
func globalTaskDeviceID(slaveID, deviceID string) string {
	return cluster.GlobalTaskDeviceID(slaveID, deviceID)
}
