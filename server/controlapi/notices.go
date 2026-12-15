package controlapi

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/models/controlmodels"
	"nighttroop.t1d.nz/server/components/control_templ/control_notices_templ"
	"nighttroop.t1d.nz/server/controlapi/controlcollections"
	"nighttroop.t1d.nz/utils"
	"nighttroop.t1d.nz/utils/apiutils"
	"nighttroop.t1d.nz/utils/httputils"
	"nighttroop.t1d.nz/utils/i18n"
	"nighttroop.t1d.nz/utils/types"
)

// noticeForm is a notice as an admin makes it: its sites as one text, split at commas and spaces, its channels, and
// how many days it lasts
type noticeForm struct {
	Message  string              `json:"message"`
	Level    string              `json:"level"`
	Sites    string              `json:"sites"`
	Channels []string            `json:"channels"`
	Days     types.FlexibleInt64 `json:"days"`
}

// NoticesHandler is every notice, newest first
func NoticesHandler(w http.ResponseWriter, r *http.Request) {
	controlContext, acceptType := httputils.GetControlContext(r.Context()), httputils.GetAcceptType(r)
	rows, err := controlContext.ControlDB.Queries.AllNotices(r.Context())
	notices, herr := apiutils.Searched(rows, err, "notices", controlmodels.NoticeFromDB)
	if herr != nil {
		controlcollections.WriteError(w, r, acceptType, herr)
		return
	}
	controlcollections.WriteResponse(w, r, acceptType, http.StatusOK, notices, control_notices_templ.Notices(notices))
}

// CreateNoticeHandler makes a notice that its channels show until it expires. Only admins can, and only so many,
// each with a message, for a time, for sites that are named as a site is, and in the channels there are. With no
// channel, it is a banner on its sites' pages.
func CreateNoticeHandler(w http.ResponseWriter, r *http.Request) {
	controlContext, acceptType := httputils.GetControlContext(r.Context()), httputils.GetAcceptType(r)
	form, herr := apiutils.ExtractModelFromRequest[noticeForm](httputils.GetContentType(r), r)
	if herr != nil {
		controlcollections.WriteError(w, r, acceptType, herr)
		return
	}
	message, level := strings.TrimSpace(form.Message), form.Level
	if level == "" {
		level = controlmodels.NoticeLevels[0]
	}
	sites := strings.FieldsFunc(form.Sites, func(c rune) bool { return c == ',' || c == ' ' || c == '\n' || c == '\t' })
	slices.Sort(sites)
	sites = slices.Compact(sites)
	if sites == nil {
		sites = []string{}
	}
	if len(form.Channels) == 0 {
		form.Channels = controlmodels.NoticeChannels[:1]
	}
	// Each channel once, in the order of NoticeChannels
	channels := slices.DeleteFunc(slices.Clone(controlmodels.NoticeChannels), func(c string) bool { return !slices.Contains(form.Channels, c) })
	var refused string
	switch {
	case message == "" || len(message) > controlmodels.NoticeMessageLimit.MaxLength:
		refused = "errors.control.notice_message"
	case !slices.Contains(controlmodels.NoticeLevels, level):
		refused = "errors.control.notice_level"
	case form.Days < 1 || form.Days > controlmodels.MaxNoticeDays:
		refused = "errors.control.notice_days"
	case len(sites) > controlmodels.MaxNoticeSites || slices.ContainsFunc(sites, func(id string) bool { return !utils.SyntacticallyValidateSiteID(id) }):
		refused = "errors.control.notice_sites"
	case slices.ContainsFunc(form.Channels, func(c string) bool { return !slices.Contains(controlmodels.NoticeChannels, c) }):
		refused = "errors.control.notice_channels"
	}
	if refused == "" {
		if count, err := controlContext.ControlDB.Queries.CountNotices(r.Context()); err != nil || count >= controlmodels.MaxNotices {
			refused = "errors.control.notice_most"
		}
	}
	if refused != "" {
		controlcollections.WriteError(w, r, acceptType, apiutils.ErrBadBodyWithHint(i18n.NewError(refused, i18n.Data{"Max": controlmodels.MaxNotices,
			"Days": controlmodels.MaxNoticeDays, "Sites": controlmodels.MaxNoticeSites, "Length": controlmodels.NoticeMessageLimit.MaxLength})))
		return
	}
	siteIDs, _ := json.Marshal(sites)
	channelsJSON, _ := json.Marshal(channels)
	row, err := controlContext.ControlDB.Queries.CreateNotice(r.Context(), controldb.CreateNoticeParams{Message: message, Level: level,
		SiteIdsJson: string(siteIDs), ChannelsJson: string(channelsJSON), ExpiresAt: time.Now().AddDate(0, 0, int(form.Days)).UnixMilli(), CreatedByIdentityName: controlContext.IdentityModel.Name})
	if herr := apiutils.ErrorFor(err, "notices"); herr != nil {
		controlcollections.WriteError(w, r, acceptType, herr)
		return
	}
	notice := controlmodels.NoticeFromDB(row)
	controlcollections.WriteResponse(w, r, acceptType, http.StatusCreated, notice, control_notices_templ.Added(notice))
}

// DeleteNoticeHandler deletes a notice, so no channel shows it. Only admins can.
func DeleteNoticeHandler(w http.ResponseWriter, r *http.Request) {
	controlContext, acceptType := httputils.GetControlContext(r.Context()), httputils.GetAcceptType(r)
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	var deleted int64
	if err == nil {
		deleted, err = controlContext.ControlDB.Queries.DeleteNotice(r.Context(), controldb.DeleteNoticeParams{ID: id})
	}
	if err != nil || deleted == 0 {
		controlcollections.WriteError(w, r, acceptType, apiutils.ErrNotFound)
		return
	}
	controlcollections.WriteResponse(w, r, acceptType, http.StatusOK, map[string]string{"status": "deleted"}, control_notices_templ.Deleted())
}
