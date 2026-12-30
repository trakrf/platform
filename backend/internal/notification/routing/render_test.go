package routing

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/models/notificationevent"
	"github.com/trakrf/platform/backend/internal/storage"
)

var sampleData = TemplateData{AssetName: "Forklift 7", AssetKey: "ASSET-0007", LocationName: "Dock 4", FromLocationName: "Dock 3", OccurredAt: "20 Oct 2026, 14:05"}

const genericOnly = `
generic:
  email:
    subject: "G {{.AssetName}}"
    body: "gb {{.AssetKey}}"
  sms:
    body: "gs {{.AssetKey}}"
  in_app:
    subject: "GI {{.AssetName}}"
    body: "gib {{.AssetKey}}"
`

func TestRender_PerSource(t *testing.T) {
	r, err := NewTemplateRenderer()
	require.NoError(t, err)

	got, err := r.Render(notificationevent.SourceAlarm, notificationdelivery.ChannelSMS, sampleData)
	require.NoError(t, err)
	assert.Equal(t, "TrakRF: Forklift 7 triggered an alarm at Dock 4 on 20 Oct 2026, 14:05 UTC.", got.Body)

	got, err = r.Render(notificationevent.SourceAlarm, notificationdelivery.ChannelEmail, sampleData)
	require.NoError(t, err)
	assert.Equal(t, "Alarm: Forklift 7", got.Subject)
	assert.Equal(t, `Forklift 7 triggered an alarm.

Where: Dock 4
When: 20 Oct 2026, 14:05 UTC
Asset ID: ASSET-0007

You're receiving this because you're subscribed to alerts for this asset in TrakRF.`, got.Body)
}

func TestRender_GenericFallback(t *testing.T) {
	r, err := parseTemplates([]byte(genericOnly))
	require.NoError(t, err)

	got, err := r.Render(notificationevent.SourceAlarm, notificationdelivery.ChannelEmail, sampleData)
	require.NoError(t, err)
	assert.Equal(t, "G Forklift 7", got.Subject)
}

func TestRender_InAppPerSource(t *testing.T) {
	r, err := NewTemplateRenderer()
	require.NoError(t, err)

	got, err := r.Render(notificationevent.SourceAlarm, notificationdelivery.ChannelInApp, sampleData)
	require.NoError(t, err)
	assert.Equal(t, "Forklift 7 triggered an alarm", got.Subject)
	assert.Equal(t, "At Dock 4 on 20 Oct 2026, 14:05 UTC.", got.Body)

	got, err = r.Render(notificationevent.SourceLocationChange, notificationdelivery.ChannelInApp, sampleData)
	require.NoError(t, err)
	assert.Equal(t, "Forklift 7 moved to Dock 4", got.Subject)
	assert.Equal(t, "From Dock 3, on 20 Oct 2026, 14:05 UTC.", got.Body)

	first := sampleData
	first.FromLocationName = ""
	got, err = r.Render(notificationevent.SourceLocationChange, notificationdelivery.ChannelInApp, first)
	require.NoError(t, err)
	assert.Equal(t, "Forklift 7 is now at Dock 4", got.Subject)
	assert.Equal(t, "On 20 Oct 2026, 14:05 UTC.", got.Body)
}

func TestRender_InAppGenericFallback(t *testing.T) {
	r, err := parseTemplates([]byte(genericOnly))
	require.NoError(t, err)

	got, err := r.Render(notificationevent.SourceLocationChange, notificationdelivery.ChannelInApp, sampleData)
	require.NoError(t, err)
	assert.Equal(t, "GI Forklift 7", got.Subject)
	assert.Equal(t, "gib ASSET-0007", got.Body)
}

func TestNewTemplateData(t *testing.T) {
	asset := storage.AssetIdentity{ID: 1, ExternalKey: "K1", Name: "N1"}

	d := newTemplateData(asset, "", time.Date(2026, 10, 20, 16, 5, 0, 0, time.FixedZone("EAT", 3*3600)))
	assert.Equal(t, "an unknown location", d.LocationName)
	assert.Equal(t, "20 Oct 2026, 13:05", d.OccurredAt)
	assert.Empty(t, d.FromLocationName)
	assert.Equal(t, "N1", d.AssetName)
	assert.Equal(t, "K1", d.AssetKey)
}

func TestRender_AssetNameIsNotATemplate(t *testing.T) {
	r, err := NewTemplateRenderer()
	require.NoError(t, err)

	d := sampleData
	d.AssetName = "{{.AssetKey}}"
	got, err := r.Render(notificationevent.SourceAlarm, notificationdelivery.ChannelSMS, d)
	require.NoError(t, err)
	assert.Contains(t, got.Body, "{{.AssetKey}}")
}

func TestParseTemplates_Rejects(t *testing.T) {
	cases := map[string]string{
		"missing generic.sms": `
generic:
  email:
    subject: "s"
    body: "b"
  in_app:
    subject: "s"
    body: "b"
`,
		"missing generic.in_app": `
generic:
  email:
    subject: "s"
    body: "b"
  sms:
    body: "b"
`,
		"in_app without subject": `
generic:
  email:
    subject: "s"
    body: "b"
  sms:
    body: "b"
  in_app:
    body: "b"
`,
		"in_app without body": `
generic:
  email:
    subject: "s"
    body: "b"
  sms:
    body: "b"
  in_app:
    subject: "s"
`,
		"email without subject": `
generic:
  email:
    body: "b"
  sms:
    body: "b"
`,
		"unknown top-level key": genericOnly + `
geofence:
  sms:
    body: "b"
`,
		"unknown channel": genericOnly + `
alarm:
  fax:
    body: "b"
`,
		"unparseable template": `
generic:
  email:
    subject: "s"
    body: "{{.AssetName"
  sms:
    body: "b"
`,
		"unknown field": `
generic:
  email:
    subject: "s"
    body: "{{.Nope}}"
  sms:
    body: "b"
  in_app:
    subject: "s"
    body: "b"
`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := parseTemplates([]byte(src))
			assert.Error(t, err)
		})
	}
}

func TestNewTemplateRenderer_EmbeddedIsValid(t *testing.T) {
	_, err := NewTemplateRenderer()
	assert.NoError(t, err)
}

func TestRender_LocationChange(t *testing.T) {
	r, err := NewTemplateRenderer()
	require.NoError(t, err)

	got, err := r.Render(notificationevent.SourceLocationChange, notificationdelivery.ChannelEmail, sampleData)
	require.NoError(t, err)
	assert.Equal(t, "Location changed: Forklift 7 is now at Dock 4", got.Subject)
	assert.Equal(t, `Forklift 7 has changed location.

From: Dock 3
To: Dock 4
When: 20 Oct 2026, 14:05 UTC
Asset ID: ASSET-0007

You're receiving this because you're subscribed to alerts for this asset in TrakRF.`, got.Body)

	got, err = r.Render(notificationevent.SourceLocationChange, notificationdelivery.ChannelSMS, sampleData)
	require.NoError(t, err)
	assert.Equal(t, "TrakRF: Forklift 7 moved from Dock 3 to Dock 4 on 20 Oct 2026, 14:05 UTC.", got.Body)
}

func TestRender_FirstLocationHasNoFrom(t *testing.T) {
	r, err := NewTemplateRenderer()
	require.NoError(t, err)
	d := sampleData
	d.FromLocationName = ""

	got, err := r.Render(notificationevent.SourceLocationChange, notificationdelivery.ChannelEmail, d)
	require.NoError(t, err)
	assert.Contains(t, got.Body, "Forklift 7 now has a location.\n\nTo: Dock 4\n")
	assert.NotContains(t, got.Body, "From:")

	got, err = r.Render(notificationevent.SourceLocationChange, notificationdelivery.ChannelSMS, d)
	require.NoError(t, err)
	assert.Equal(t, "TrakRF: Forklift 7 is now at Dock 4 on 20 Oct 2026, 14:05 UTC.", got.Body)
}
