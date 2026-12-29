// Package jobs has the workflows of the server's jobs. Each job's YAML gives its schedule (triggers: schedule:), so
// the workflow runner (data/db) starts one workflow at each time of the schedule. A job's workflow sends one effect,
// run, which does the work of the job, waits for how it went, and ends.
package jobs

import (
	_ "embed"

	"github.com/grahamjenson/nighttroop/modules/workflow"
)

//go:embed delete_expired_notices.yaml
var deleteExpiredNotices []byte

//go:embed trim_workflows.yaml
var trimWorkflows []byte

//go:embed trim_logs.yaml
var trimLogs []byte

//go:embed measure_sites.yaml
var measureSites []byte

//go:embed summarise_jobs.yaml
var summariseJobs []byte

//go:embed backup_sites.yaml
var backupSites []byte

//go:embed check_alarms.yaml
var checkAlarms []byte

//go:embed sum_refused_requests.yaml
var sumRefusedRequests []byte

// Job is the context of a job's workflow, which keeps nothing: the runner starts each one with an empty context
type Job struct{}

// DeleteExpiredNoticesMachine is the workflow of the job that deletes the notices past the time they expire at
func DeleteExpiredNoticesMachine() (*workflow.Machine[Job], error) { return load(deleteExpiredNotices) }

// TrimWorkflowsMachine is the workflow of the job that deletes the old workflows
func TrimWorkflowsMachine() (*workflow.Machine[Job], error) { return load(trimWorkflows) }

// TrimLogsMachine is the workflow of the job that trims the logs DB
func TrimLogsMachine() (*workflow.Machine[Job], error) { return load(trimLogs) }

// MeasureSitesMachine is the workflow of the job that measures the sites
func MeasureSitesMachine() (*workflow.Machine[Job], error) { return load(measureSites) }

// SummariseJobsMachine is the workflow of the job that summarises the runs of the cron jobs
func SummariseJobsMachine() (*workflow.Machine[Job], error) { return load(summariseJobs) }

// BackupSitesMachine is the workflow of the site job, which backs up the sites
func BackupSitesMachine() (*workflow.Machine[Job], error) { return load(backupSites) }

// CheckAlarmsMachine is the workflow of the job that checks the alarms of every site that can have one
func CheckAlarmsMachine() (*workflow.Machine[Job], error) { return load(checkAlarms) }

// SumRefusedRequestsMachine is the workflow of the job that logs a summary of the requests refused before sign in
func SumRefusedRequestsMachine() (*workflow.Machine[Job], error) { return load(sumRefusedRequests) }

// load is a job's workflow with the task that each job starts by
func load(yml []byte) (*workflow.Machine[Job], error) {
	return workflow.Load(yml, workflow.Funcs[Job]{Tasks: map[string]workflow.Task[Job]{"start": start}})
}

// start sends the job's run
func start(*Job, workflow.Input) (workflow.Result, error) {
	return workflow.Result{Outcome: "started", Sends: []workflow.Send{{Effect: "run"}}}, nil
}
