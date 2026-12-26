package nswebsockets

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"nighttroop.t1d.nz/data/events"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/server/nightscoutapi/nscollections"
	"nighttroop.t1d.nz/server/nightscoutapi/nsutils"
	"github.com/grahamjenson/nighttroop/modules/socketio"
	"nighttroop.t1d.nz/utils/consts"
	"nighttroop.t1d.nz/utils/httputils"
)

// read counts how many times a record's fields are made
type read struct {
	nsutils.Document
	fields int
}

func (r *read) Fields(v3 bool) map[string]any {
	r.fields++
	return r.Document.Fields(v3)
}

// loopStatus is a Loop's device status kept in a new site, as its record
func loopStatus(t testing.TB) nsutils.Document {
	controlDB, err := testControlDB()
	require.NoError(t, err)
	site, err := controlDB.CreateSite(t.Context())
	require.NoError(t, err)
	siteDB, siteModel, err := controlDB.GetSite(t.Context(), site.SiteDB.Subdomain)
	require.NoError(t, err)
	identity, err := controlDB.Queries.GetSiteIdentity(t.Context(), controldb.GetSiteIdentityParams{SiteID: site.SiteDB.Subdomain, Name: consts.FIRST_PWD_NAME})
	require.NoError(t, err)
	ctx := httputils.SetIdentityModelInSiteContext(httputils.CreateSiteContext(context.Background(), testConfig, controlDB, siteDB, siteModel,
		site.SiteDB.Subdomain, "127.0.0.1", httputils.HTTPActionWrite, httputils.AcceptTypeJSON, httputils.ContentTypeJSON), identity)
	values := make([]any, 72)
	for i := range values {
		values[i] = 114.5 + float64(i)
	}
	record, _, herr := nscollections.NewDeviceStatusCollection().Create(ctx, httputils.GetSiteContext(ctx), map[string]any{
		"device": "loop://iPhone", "created_at": "2023-11-14T22:13:20Z",
		"uploader": map[string]any{"battery": 80, "name": "iPhone", "timestamp": "2023-11-14T22:13:20Z"},
		"pump":     map[string]any{"clock": "2023-11-14T22:13:20Z", "pumpID": "1234", "manufacturer": "Insulet", "model": "Dash", "reservoir": 120.5},
		"loop": map[string]any{"name": "Loop", "version": "3.6.0", "timestamp": "2023-11-14T22:13:20Z", "recommendedBolus": 0.15,
			"iob":       map[string]any{"iob": 1.0870623804830117, "timestamp": "2023-11-14T22:13:20Z"},
			"cob":       map[string]any{"cob": 5.0947962907626785, "timestamp": "2023-11-14T22:13:20Z"},
			"enacted":   map[string]any{"bolusVolume": 0.05, "duration": 30, "rate": 0.65, "received": true, "timestamp": "2023-11-14T22:13:20Z"},
			"predicted": map[string]any{"startDate": "2023-11-14T22:13:20Z", "values": values}},
	})
	require.Nil(t, herr)
	return record
}

// A change of a site with no socket that reads its live updates, as one whose only sockets are AAPS's on /storage and
// /alarm, or one whose followers have left, makes no dataUpdate and no notification: the record's fields are not made
func TestAChangeNobodyGetsMakesNoUpdate(t *testing.T) {
	ws := &Websocket{config: testConfig}
	server := socketio.NewServer(ws.engineConfig())
	record := &read{Document: loopStatus(t)}

	ws.sendDataUpdate(server.Of(socketio.DefaultNamespace), nsutils.Devicestatus, record, events.Created)
	sendTreatmentNotification(server.Of("/alarm"), record)
	require.Zero(t, record.fields)
	require.NoError(t, server.Of(socketio.DefaultNamespace).EmitTo(dataReceivers, "dataUpdate", make(chan int)), "nothing is encoded for nobody")
}

// What each change of a Loop's device status costs a site with no DataReceiver, in the request that uploads it
// Run with go test -run XXX -bench ChangeWithNoDataReceiver -benchmem ./server/nightscoutapi/nsapi/nswebsockets
func BenchmarkChangeWithNoDataReceiver(b *testing.B) {
	ws := &Websocket{config: testConfig}
	main, record := socketio.NewServer(ws.engineConfig()).Of(socketio.DefaultNamespace), loopStatus(b)
	b.ReportAllocs()
	for b.Loop() {
		ws.sendDataUpdate(main, nsutils.Devicestatus, record, events.Created)
	}
}
