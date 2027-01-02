package scandevices

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/trakrf/platform/backend/internal/middleware"
	modelerrors "github.com/trakrf/platform/backend/internal/models/errors"
	"github.com/trakrf/platform/backend/internal/models/scandevice"
	"github.com/trakrf/platform/backend/internal/util/httputil"
)

// @Summary  Canary tag state of each antenna
// @Description A location's own tag, read on an antenna mapped to that location, is the antenna's canary.
// @Tags     scandevices,internal
// @ID       scandevices.canaries
// @Produce  json
// @Param    scan_device_id path int true "Scan device id"
// @Success  200 {object} scandevice.ReaderCanariesResponse
// @Router   /api/v1/scan-devices/{scan_device_id}/canaries [get]
func (h *Handler) ListCanaries(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	orgID, err := middleware.GetRequestOrgID(r)
	if err != nil {
		httputil.RespondMissingOrgContext(w, r, reqID)
		return
	}
	deviceID, err := httputil.ParseSurrogateID("scan_device_id", chi.URLParam(r, "scan_device_id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, reqID)
		return
	}
	device, err := h.storage.GetScanDeviceByID(r.Context(), orgID, deviceID)
	if err != nil {
		httputil.WriteJSONError(w, r, http.StatusInternalServerError, modelerrors.ErrInternal, err.Error(), reqID)
		return
	}
	if device == nil {
		httputil.Respond404(w, r, "scan device not found", reqID)
		return
	}
	now := time.Now()
	antennas, err := h.storage.ListAntennaSightings(r.Context(), orgID, deviceID, now.Add(-scandevice.CanaryRecentWindow))
	if err != nil {
		httputil.WriteJSONError(w, r, http.StatusInternalServerError, modelerrors.ErrInternal, err.Error(), reqID)
		return
	}
	h.addLiveness(device)
	httputil.WriteJSON(w, http.StatusOK, scandevice.ReaderCanariesResponse{
		Data: scandevice.JudgeCanaries(antennas, device.SilentSince, now),
	})
}
