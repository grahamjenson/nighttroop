package control_sites_templ

import (
	"context"
	"strconv"
	"strings"

	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/models/controlmodels"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/display"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
)

// serverConfig is the server's config, which has the default of a control setting, or nil with no control context
func serverConfig(ctx context.Context) *config.ServerConfig {
	if controlContext := httputils.GetControlContext(ctx); controlContext != nil && controlContext.ControlDB != nil {
		return controlContext.ControlDB.ServerConfig
	}
	return nil
}

// sizeOf is a size in KB as people read it, such as 20.0 MB
func sizeOf(kb int64) string { return display.Bytes(float64(kb) * 1024) }

// mbOf is a size in KB as the MB typed in the form, and nothing for none
func mbOf(kb *int64) string {
	if kb == nil {
		return ""
	}
	return strconv.FormatFloat(float64(*kb)/1024, 'f', -1, 64)
}

// daysOf is a number of days as typed in the form, and nothing for none
func daysOf(days *int) string {
	if days == nil {
		return ""
	}
	return strconv.Itoa(*days)
}

// recordsOf is a number of records as typed in the form, and nothing for none
func recordsOf(records *int64) string {
	if records == nil {
		return ""
	}
	return strconv.FormatInt(*records, 10)
}

// recordsText is a number of records as people read it, such as 10,000
func recordsText(ctx context.Context, records int64) string {
	return display.Number(ctx, strconv.FormatInt(records, 10))
}

// controlSettingsConfirm is what an admin is asked before a site's control settings become set: the question, then a
// paragraph for each setting that changes, saying what the change does to the site, by the site as it is now. Fewer
// hot days delete rows, more grow its DB, a lower DB size limit can put the site over it at once, a higher one lets
// it take more of the server's disk, fewer workflow records delete the oldest records of each of its workflows, and
// more grow the workflow DB.
func controlSettingsConfirm(ctx context.Context, site *controlmodels.Site, set controldb.ControlSettings) string {
	cfg, was := serverConfig(ctx), site.ControlSettings
	text := []string{i18n.T(ctx, "control.site.control_settings.confirm", i18n.Data{"Site": site.ID})}
	days := i18n.Data{"From": was.HotDays(cfg), "To": set.HotDays(cfg)}
	switch {
	case set.HotDays(cfg) < was.HotDays(cfg):
		text = append(text, i18n.T(ctx, "control.site.control_settings.warn_fewer_hot_days", days))
	case set.HotDays(cfg) > was.HotDays(cfg):
		text = append(text, i18n.T(ctx, "control.site.control_settings.warn_more_hot_days", days))
	}
	sizes := i18n.Data{"From": sizeOf(was.MaxDBSizeKB()), "To": sizeOf(set.MaxDBSizeKB()), "Refused": sizeOf(controldb.WritesRefusedSizeFactor * set.MaxDBSizeKB())}
	switch size := site.EstimatedDbSizeKb; {
	case set.MaxDBSizeKB() < was.MaxDBSizeKB() && size != nil && *size > set.MaxDBSizeKB():
		sizes["Size"] = sizeOf(*size)
		text = append(text, i18n.T(ctx, "control.site.control_settings.warn_over_limit", sizes))
	case set.MaxDBSizeKB() < was.MaxDBSizeKB():
		text = append(text, i18n.T(ctx, "control.site.control_settings.warn_lower_limit", sizes))
	case set.MaxDBSizeKB() > was.MaxDBSizeKB():
		text = append(text, i18n.T(ctx, "control.site.control_settings.warn_higher_limit", sizes))
	}
	records := i18n.Data{"From": recordsText(ctx, was.WorkflowRecords()), "To": recordsText(ctx, set.WorkflowRecords())}
	switch {
	case set.WorkflowRecords() < was.WorkflowRecords():
		text = append(text, i18n.T(ctx, "control.site.control_settings.warn_fewer_workflow_records", records))
	case set.WorkflowRecords() > was.WorkflowRecords():
		text = append(text, i18n.T(ctx, "control.site.control_settings.warn_more_workflow_records", records))
	}
	if len(text) == 1 {
		text = append(text, i18n.T(ctx, "control.site.control_settings.no_change"))
	}
	return strings.Join(text, "\n\n")
}
