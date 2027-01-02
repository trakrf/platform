//go:build integration

package scandevices_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/models/scandevice"
	"github.com/trakrf/platform/backend/internal/models/scanread"
	"github.com/trakrf/platform/backend/internal/testutil"
)

func TestScanDevicesHandler_Canaries(t *testing.T) {
	ctx := context.Background()
	db := testutil.SetupTestDBFull(t)
	org := testutil.CreateTestAccount(t, db.AdminPool)
	topic := "test-org/dock/reads"
	dev, err := db.Store.CreateScanDevice(ctx, org, scandevice.CreateScanDeviceRequest{
		Name: "Dock", Type: scandevice.DeviceTypeCS463, PublishTopic: &topic,
	})
	require.NoError(t, err)
	var loc int
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`INSERT INTO trakrf.locations (org_id, external_key, name) VALUES ($1, 'dock', 'Dock') RETURNING id`, org).Scan(&loc))
	_, err = db.AdminPool.Exec(ctx, `UPDATE trakrf.scan_points SET location_id = $1 WHERE scan_device_id = $2`, loc, dev.ID)
	require.NoError(t, err)
	_, err = db.AdminPool.Exec(ctx, `INSERT INTO trakrf.tags (org_id, location_id, type, value) VALUES ($1, $2, 'rfid', '1234')`, org, loc)
	require.NoError(t, err)

	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	newScanDevicesHandler(db).RegisterRoutes(r, passThroughGate)
	get := func(id, org int) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, withOrg(httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/scan-devices/%d/canaries", id), nil), org))
		return rec
	}
	state := func() scandevice.AntennaCanary {
		rec := get(dev.ID, org)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body scandevice.ReaderCanariesResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Len(t, body.Data.Antennas, 1)
		return body.Data.Antennas[0]
	}
	read := func(ago time.Duration) {
		_, err := db.Store.PersistReads(ctx, org, dev.ID, 1, time.Now().Add(-ago),
			[]scanread.Read{{EPC: "00001234", AntennaPort: 1, RSSI: -52}})
		require.NoError(t, err)
	}

	require.Equal(t, scandevice.CanaryNone, state().State)
	read(10 * time.Minute)
	require.Equal(t, scandevice.CanarySilent, state().State)
	read(0)
	got := state()
	require.Equal(t, scandevice.CanaryLive, got.State)
	require.Equal(t, -52, *got.Canary.RSSI)

	require.Equal(t, http.StatusNotFound, get(dev.ID+1, org).Code)
	require.Equal(t, http.StatusNotFound, get(dev.ID, org+1).Code)
}
