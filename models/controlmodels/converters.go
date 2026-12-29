package controlmodels

import (
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/logsdb"
	"nighttroop.t1d.nz/data/sql/workflowdb"
	"nighttroop.t1d.nz/utils/apiutils/apiquery"
)

//go:generate go tool goverter gen .

// goverter:converter
// goverter:output:format function
// goverter:output:file ./z_control_converters.go
type ControlConverter interface {
	// goverter:map . ControlSettings | siteControlSettings
	// goverter:map . MaxDbSizeKb | siteMaxDBSizeKB
	SiteFromDB(source *controldb.Site) *Site
	// goverter:enum no
	// goverter:map TotpSecretEnc HasTotp | HasSecret
	SiteIdentityFromDB(source *controldb.SiteIdentity) *SiteIdentity
	// goverter:enum no
	ControlAdminFromDB(source *controldb.ControlIdentity) *ControlAdmin

	// goverter:useZeroValueOnPointerInconsistency
	QueryToSearchSites(source *apiquery.Query) controldb.SearchSitesParams

	// goverter:map FailedRunIdsJson FailedRunIDs
	JobStatsDailyFromDB(source *workflowdb.JobStatsDaily) *JobStatsDaily

	// goverter:useZeroValueOnPointerInconsistency
	QueryToSearchJobStatsDaily(source *apiquery.Query) workflowdb.SearchJobStatsDailyParams

	JobFromDB(source *workflowdb.Job) *Job

	// goverter:useZeroValueOnPointerInconsistency
	QueryToSearchJobs(source *apiquery.Query) workflowdb.SearchJobsParams

	// goverter:ignore WorkflowStory FailedEffects
	WorkflowFromDB(source *workflowdb.Workflow) *Workflow

	// goverter:useZeroValueOnPointerInconsistency
	// goverter:ignore Failed
	QueryToSearchWorkflows(source *apiquery.Query) workflowdb.SearchWorkflowsParams

	// goverter:enum no
	ConnectorFromDB(source *controldb.SiteConnector) *Connector

	// goverter:useZeroValueOnPointerInconsistency
	QueryToSearchConnectors(source *apiquery.Query) controldb.SearchConnectorsParams

	// goverter:map Attributes | AttributesJSON
	LogFromDB(source *logsdb.Log) *Log

	// goverter:map Attributes | AttributesJSON
	EventFromDB(source *logsdb.Event) *Event

	// goverter:map Attributes | AttributesJSON
	ErrorFromDB(source *logsdb.Error) *Error

	// goverter:useZeroValueOnPointerInconsistency
	QueryToSearchLogs(source *apiquery.Query) logsdb.SearchLogsParams

	// goverter:useZeroValueOnPointerInconsistency
	QueryToSearchEvents(source *apiquery.Query) logsdb.SearchEventsParams

	// goverter:useZeroValueOnPointerInconsistency
	QueryToSearchErrors(source *apiquery.Query) logsdb.SearchErrorsParams
}

func siteControlSettings(source controldb.Site) controldb.ControlSettings {
	return source.ControlSettings()
}

func siteMaxDBSizeKB(source controldb.Site) int64 { return source.MaxDBSizeKB() }
