package controlmodels

import (
	"encoding/json"
	"slices"

	"nighttroop.t1d.nz/data/sql/controldb"
)

// The most a control admin can make of notices, so they cannot fill the table or a site's pages
const (
	// MaxNotices is the most a server has at once, MaxNoticeDays the longest one lasts, and
	// MaxNoticeSites the most sites one can list
	MaxNotices     = 20
	MaxNoticeDays  = 90
	MaxNoticeSites = 100
)

// NoticeLevels are how a notice is shown, the first as one made without a level
var NoticeLevels = []string{"info", "warning"}

// The channels a notice is seen in: a banner on its sites' pages, a banner on the control site's pages, and its
// sites' API (GET /api/v1/notices) for their apps to show
const (
	NoticeSiteBanner    = "site_banner"
	NoticeControlBanner = "control_banner"
	NoticeApps          = "apps"
)

// NoticeChannels are the channels a notice can be seen in, the first as one made without a channel
var NoticeChannels = []string{NoticeSiteBanner, NoticeControlBanner, NoticeApps}

// NoticeMessageLimit is what a notice's message takes, as its table checks
var NoticeMessageLimit, _ = controldb.ColumnLimitOf("site_notices", "Message")

// Notice is a message a control admin writes for sites until it expires, seen in each of its channels
type Notice struct {
	ID      int64  `json:"id"`
	Message string `json:"message"`
	Level   string `json:"level"`
	// SiteIDs are the sites it is shown on, and none is every site
	SiteIDs []string `json:"site_ids"`
	// Channels are where it is seen, at least one of NoticeChannels
	Channels              []string `json:"channels"`
	ExpiresAt             int64    `json:"expires_at"`
	CreatedByIdentityName string   `json:"created_by_identity_name"`
	CreatedAt             int64    `json:"created_at"`
}

func NoticeFromDB(row *controldb.SiteNotice) *Notice {
	notice := &Notice{ID: row.ID, Message: row.Message, Level: row.Level, SiteIDs: []string{}, ExpiresAt: row.ExpiresAt,
		CreatedByIdentityName: row.CreatedByIdentityName, CreatedAt: row.CreatedAt}
	_ = json.Unmarshal([]byte(row.SiteIdsJson), &notice.SiteIDs)
	notice.Channels = NoticeChannelsOf(row)
	return notice
}

// NoticeChannelsOf is the channels a notice's row is seen in
func NoticeChannelsOf(row *controldb.SiteNotice) []string {
	channels := []string{}
	_ = json.Unmarshal([]byte(row.ChannelsJson), &channels)
	return channels
}

// NoticeFor is whether a notice's row is for a site, as it lists none or lists it, and is seen in a channel
func NoticeFor(row *controldb.SiteNotice, siteID, channel string) bool {
	var siteIDs []string
	if err := json.Unmarshal([]byte(row.SiteIdsJson), &siteIDs); err != nil {
		return false
	}
	return (siteID == "" || len(siteIDs) == 0 || slices.Contains(siteIDs, siteID)) && slices.Contains(NoticeChannelsOf(row), channel)
}
