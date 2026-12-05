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
	"strings"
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
	TaskStageInstalling TaskStage = "installing"
	TaskStageFinalizing TaskStage = "finalizing"
)

func (s TaskStage) Valid() bool {
	return s == TaskStageInstalling || s == TaskStageFinalizing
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
	FileName string `json:"file_name,omitempty"`
}

// Task is one asynchronous operation tracked by the server.
type Task struct {
	ID         string       `json:"id"`
	Type       TaskType     `json:"type"`
	DeviceID   string       `json:"device_id"`
	Status     TaskStatus   `json:"status"`
	Progress   TaskProgress `json:"progress"`
	Input      TaskInput    `json:"input"`
	Error      string       `json:"error,omitempty"`
	CreatedAt  time.Time    `json:"created_at"`
	StartedAt  *time.Time   `json:"started_at,omitempty"`
	FinishedAt *time.Time   `json:"finished_at,omitempty"`
}

// maxRetainedTasks bounds finished task history. Running and queued tasks are
// never pruned.
const maxRetainedTasks = 100

type taskRequest struct {
	DeviceID   string
	Type       TaskType
	FileName   string
	LocalPath  string
	Temporary  bool
	OnStart    func()
	OnProgress func(sent, total int64)
}

type taskJob struct {
	task       Task
	localPath  string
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
}

var appTasks = newTaskManager()

func newTaskManager() *taskManager {
	return &taskManager{
		jobs:    make(map[string]*taskJob),
		queues:  make(map[string][]string),
		running: make(map[string]bool),
	}
}

func (m *taskManager) enqueue(req taskRequest) *Task {
	job := &taskJob{
		task: Task{
			ID:        newTaskID(),
			Type:      req.Type,
			DeviceID:  req.DeviceID,
			Status:    TaskStatusQueued,
			Input:     TaskInput{FileName: req.FileName},
			CreatedAt: time.Now().UTC(),
		},
		localPath:  req.LocalPath,
		temporary:  req.Temporary,
		onStart:    req.OnStart,
		onProgress: req.OnProgress,
		done:       make(chan struct{}),
	}

	m.mu.Lock()
	m.jobs[job.task.ID] = job
	m.order = append(m.order, job.task.ID)
	m.queues[req.DeviceID] = append(m.queues[req.DeviceID], job.task.ID)
	if !m.running[req.DeviceID] {
		m.running[req.DeviceID] = true
		go m.drain(req.DeviceID)
	}
	snapshot := job.task
	m.mu.Unlock()
	return &snapshot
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
		job.task.Progress = TaskProgress{Stage: TaskStageInstalling}
		onStart := job.onStart
		m.mu.Unlock()

		if onStart != nil {
			onStart()
		}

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
	_, controller, err := appControllerLookup(job.task.DeviceID)
	if err != nil {
		return err
	}
	return device.InstallAppWithProgress(controller, job.localPath, func(sent, total int64) {
		m.updateProgress(job, sent, total)
		if job.onProgress != nil {
			job.onProgress(sent, total)
		}
	})
}

func (m *taskManager) updateProgress(job *taskJob, sent, total int64) {
	percent := 0
	stage := TaskStageInstalling
	if total > 0 {
		percent = int(sent * 100 / total)
		if percent > 100 {
			percent = 100
		}
		if sent >= total {
			stage = TaskStageFinalizing
		}
	}
	m.mu.Lock()
	if job.task.Status == TaskStatusRunning {
		job.task.Progress = TaskProgress{Percent: percent, Stage: stage}
	}
	m.mu.Unlock()
}

// wait blocks until the task finishes and returns its final snapshot.
func (m *taskManager) wait(id string) (Task, bool) {
	m.mu.Lock()
	job, ok := m.jobs[id]
	m.mu.Unlock()
	if !ok {
		return Task{}, false
	}
	<-job.done
	return m.get(id)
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

// pending counts queued and running tasks.
func (m *taskManager) pending() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, job := range m.jobs {
		if !job.task.Status.Terminal() {
			count++
		}
	}
	return count
}

func (m *taskManager) pruneLocked() {
	if len(m.order) <= maxRetainedTasks {
		return
	}
	remove := len(m.order) - maxRetainedTasks
	kept := make([]string, 0, len(m.order))
	for _, id := range m.order {
		if remove > 0 {
			if job := m.jobs[id]; job != nil && job.task.Status.Terminal() {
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
// Tasks from a nested master already carry a global ID.
func globalTaskDeviceID(slaveID, deviceID string) string {
	if strings.HasPrefix(deviceID, "r-") {
		return deviceID
	}
	return cluster.GlobalDeviceID(slaveID, deviceID)
}
