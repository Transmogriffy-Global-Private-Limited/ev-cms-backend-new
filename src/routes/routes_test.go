package routes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/inbox"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notify"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notifysettings"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	apidocs "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/docs/contracts/openapi"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/activity"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/broadcast"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowboard"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowfleet"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cowpricing"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpo"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpoanalytics"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/cpomailbox"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/customerblock"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverauth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverduty"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/integrations"
	cmsmail "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/mail"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/office"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/operationalrealtime"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/webpush"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/platformops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/roaming"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/subscriptions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/superadmin"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/support"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletadjust"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type pingerStub struct {
	err error
}

func TestCredentialRoutesAreRegisteredAndProtected(t *testing.T) {
	t.Parallel()

	router := newCredentialRouteTestRouter(t)

	protected := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/auth/me"},
		{http.MethodPost, "/api/v1/auth/logout"},
		{http.MethodPost, "/api/v1/auth/logout-all"},
		{http.MethodGet, "/api/v1/auth/sessions"},
		{http.MethodDelete, "/api/v1/auth/sessions/00000000-0000-0000-0000-000000000001"},
		{http.MethodPost, "/api/v1/auth/password/change"},
		{http.MethodPost, "/api/v1/platform/cpos"},
		{http.MethodGet, "/api/v1/platform/cpos"},
		{http.MethodGet, "/api/v1/platform/cpos/slug-availability?slug=example-cpo"},
		{http.MethodGet, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001"},
		{http.MethodPut, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/profile"},
		{http.MethodPost, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/activate"},
		{http.MethodPost, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/suspend"},
		{http.MethodPut, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/app-id"},
		{http.MethodGet, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/primary-admin"},
		{http.MethodPut, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/primary-admin"},
		{http.MethodPost, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/primary-admin/resend-onboarding"},
		{http.MethodPost, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/administrative-sessions/revoke"},
		{http.MethodGet, "/api/v1/platform/events"},
		{http.MethodGet, "/api/v1/platform/realtime/stream"},
		{http.MethodGet, "/api/v1/platform/audit-logs"},
		{http.MethodGet, "/api/v1/platform/workers"},
		{http.MethodGet, "/api/v1/platform/administrators"},
		{http.MethodPost, "/api/v1/platform/administrators"},
		{http.MethodPost, "/api/v1/platform/administrators/00000000-0000-0000-0000-000000000001/activate"},
		{http.MethodPost, "/api/v1/platform/administrators/00000000-0000-0000-0000-000000000001/deactivate"},
		{http.MethodGet, "/api/v1/platform/security/locked-identities"},
		{http.MethodGet, "/api/v1/platform/security/events"},
		{http.MethodPost, "/api/v1/platform/security/users/00000000-0000-0000-0000-000000000001/unlock"},
		{http.MethodPost, "/api/v1/platform/security/users/00000000-0000-0000-0000-000000000001/sessions/revoke"},
		{http.MethodGet, "/api/v1/platform/mail/jobs"},
		{http.MethodGet, "/api/v1/platform/mail/jobs/00000000-0000-0000-0000-000000000001"},
		{http.MethodPost, "/api/v1/platform/mail/jobs/00000000-0000-0000-0000-000000000001/retry"},
		{http.MethodPost, "/api/v1/platform/mail/jobs/00000000-0000-0000-0000-000000000001/cancel"},
		{http.MethodGet, "/api/v1/platform/mail/metrics"},
		{http.MethodPost, "/api/v1/platform/mail/reconcile"},
		{http.MethodPost, "/api/v1/platform/mail/retention"},
		{http.MethodGet, "/api/v1/platform/announcements"},
		{http.MethodPost, "/api/v1/platform/announcements"},
		{http.MethodGet, "/api/v1/platform/notifications"},
		{http.MethodPost, "/api/v1/platform/notifications/00000000-0000-0000-0000-000000000001/read"},
		{http.MethodGet, "/api/v1/platform/overview"},
		{http.MethodGet, "/api/v1/platform/status"},
		{http.MethodGet, "/api/v1/cpo/notifications"},
		{http.MethodPost, "/api/v1/cpo/charging-sessions/00000000-0000-0000-0000-000000000001/close"},
		{http.MethodGet, "/api/v1/cpo/cow/paired-chargers"},
		{http.MethodPost, "/api/v1/cpo/notifications/00000000-0000-0000-0000-000000000001/read"},
		{http.MethodGet, "/api/v1/platform/plans"},
		{http.MethodPost, "/api/v1/platform/plans"},
		{http.MethodGet, "/api/v1/platform/plans/00000000-0000-0000-0000-000000000001"},
		{http.MethodPut, "/api/v1/platform/plans/00000000-0000-0000-0000-000000000001/draft"},
		{http.MethodPost, "/api/v1/platform/plans/00000000-0000-0000-0000-000000000001/publish"},
		{http.MethodPost, "/api/v1/platform/plans/00000000-0000-0000-0000-000000000001/archive"},
		{http.MethodPost, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/subscription"},
		{http.MethodGet, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/subscription"},
		{http.MethodPost, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/subscription/renew"},
		{http.MethodPost, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/subscription/change-plan"},
		{http.MethodPost, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/subscription/activate"},
		{http.MethodPost, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/subscription/pause"},
		{http.MethodPost, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/subscription/resume"},
		{http.MethodPost, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/subscription/mark-past-due"},
		{http.MethodPost, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/subscription/expire"},
		{http.MethodPost, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/subscription/cancel"},
		{http.MethodGet, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/subscription/history"},
		{http.MethodGet, "/api/v1/cpo/integrations"},
		{http.MethodGet, "/api/v1/cpo/cow/drivers"},
		{http.MethodPost, "/api/v1/cpo/cow/drivers"},
		{http.MethodPut, "/api/v1/cpo/cow/drivers/00000000-0000-0000-0000-000000000001/details"},
		{http.MethodGet, "/api/v1/cpo/cow/drivers/00000000-0000-0000-0000-000000000001/documents"},
		{http.MethodPost, "/api/v1/cpo/cow/drivers/00000000-0000-0000-0000-000000000001/documents"},
		{http.MethodDelete, "/api/v1/cpo/cow/drivers/00000000-0000-0000-0000-000000000001/documents/00000000-0000-0000-0000-000000000002"},
		{http.MethodGet, "/api/v1/cpo/cow/drivers/00000000-0000-0000-0000-000000000001/documents/00000000-0000-0000-0000-000000000002/files/front"},
		{http.MethodGet, "/api/v1/cpo/cow/drivers/00000000-0000-0000-0000-000000000001"},
		{http.MethodGet, "/api/v1/cpo/cow/drivers/00000000-0000-0000-0000-000000000001/duty"},
		{http.MethodPost, "/api/v1/cpo/cow/drivers/00000000-0000-0000-0000-000000000001/end-duty"},
		{http.MethodPost, "/api/v1/cpo/cow/drivers/00000000-0000-0000-0000-000000000001/mode-switch"},
		{http.MethodPost, "/api/v1/cpo/cow/drivers/00000000-0000-0000-0000-000000000001/suspend"},
		{http.MethodPost, "/api/v1/cpo/cow/drivers/00000000-0000-0000-0000-000000000001/reinstate"},
		{http.MethodGet, "/api/v1/cpo/cow/duty-policy"},
		{http.MethodPut, "/api/v1/cpo/cow/duty-policy"},
		{http.MethodGet, "/api/v1/cpo/cow/zones"},
		{http.MethodPost, "/api/v1/cpo/cow/zones"},
		{http.MethodGet, "/api/v1/cpo/cow/zone-lookup"},
		{http.MethodGet, "/api/v1/cpo/cow/zones/00000000-0000-0000-0000-000000000001"},
		{http.MethodPut, "/api/v1/cpo/cow/zones/00000000-0000-0000-0000-000000000001"},
		{http.MethodPost, "/api/v1/cpo/cow/zones/00000000-0000-0000-0000-000000000001/status"},
		{http.MethodGet, "/api/v1/cpo/cow/zones/00000000-0000-0000-0000-000000000001/versions"},
		{http.MethodGet, "/api/v1/cpo/cow/vehicles"},
		{http.MethodPost, "/api/v1/cpo/cow/vehicles"},
		{http.MethodGet, "/api/v1/cpo/cow/vehicles/00000000-0000-0000-0000-000000000001"},
		{http.MethodPut, "/api/v1/cpo/cow/vehicles/00000000-0000-0000-0000-000000000001"},
		{http.MethodPost, "/api/v1/cpo/cow/vehicles/00000000-0000-0000-0000-000000000001/status"},
		{http.MethodPost, "/api/v1/cpo/cow/vehicles/00000000-0000-0000-0000-000000000001/retire"},
		{http.MethodGet, "/api/v1/cpo/cow/pairable-chargers"},
		{http.MethodGet, "/api/v1/cpo/cow/units"},
		{http.MethodPost, "/api/v1/cpo/cow/units"},
		{http.MethodGet, "/api/v1/cpo/cow/units/00000000-0000-0000-0000-000000000001"},
		{http.MethodPut, "/api/v1/cpo/cow/units/00000000-0000-0000-0000-000000000001"},
		{http.MethodGet, "/api/v1/cpo/cow/units/00000000-0000-0000-0000-000000000001/history"},
		{http.MethodPost, "/api/v1/cpo/cow/units/00000000-0000-0000-0000-000000000001/status"},
		{http.MethodPost, "/api/v1/cpo/cow/units/00000000-0000-0000-0000-000000000001/retire"},
		{http.MethodPost, "/api/v1/cpo/cow/units/00000000-0000-0000-0000-000000000001/assign-zone"},
		{http.MethodPost, "/api/v1/cpo/cow/units/00000000-0000-0000-0000-000000000001/unassign-zone"},
		{http.MethodPost, "/api/v1/cpo/cow/units/00000000-0000-0000-0000-000000000001/telemetry"},
		{http.MethodGet, "/api/v1/cpo/cow/units/00000000-0000-0000-0000-000000000001/telemetry"},
		{http.MethodGet, "/api/v1/cpo/cow/units/00000000-0000-0000-0000-000000000001/telemetry/history"},
		{http.MethodGet, "/api/v1/cpo/cow/telemetry"},
		{http.MethodGet, "/api/v1/cpo/cow/fixed-units"},
		{http.MethodPut, "/api/v1/cpo/cow/units/00000000-0000-0000-0000-000000000001/fixed-spot"},
		{http.MethodPost, "/api/v1/cpo/cow/units/00000000-0000-0000-0000-000000000001/fixed-spot/clear"},
		{http.MethodPost, "/api/v1/cpo/cow/units/00000000-0000-0000-0000-000000000001/driver"},
		{http.MethodPost, "/api/v1/cpo/cow/units/00000000-0000-0000-0000-000000000001/driver/unassign"},
		{http.MethodGet, "/api/v1/cpo/cow/units/00000000-0000-0000-0000-000000000001/driver"},
		{http.MethodGet, "/api/v1/cpo/cow/units/00000000-0000-0000-0000-000000000001/driver/history"},
		{http.MethodGet, "/api/v1/cpo/cow/drivers/00000000-0000-0000-0000-000000000001/units/history"},
		{http.MethodGet, "/api/v1/cpo/cow/zones/00000000-0000-0000-0000-000000000001/price-sheets"},
		{http.MethodPost, "/api/v1/cpo/cow/zones/00000000-0000-0000-0000-000000000001/price-sheets"},
		{http.MethodGet, "/api/v1/cpo/cow/zones/00000000-0000-0000-0000-000000000001/pricing-readiness"},
		{http.MethodGet, "/api/v1/cpo/cow/price-sheets/00000000-0000-0000-0000-000000000001"},
		{http.MethodPost, "/api/v1/cpo/cow/price-sheets/00000000-0000-0000-0000-000000000001/versions"},
		{http.MethodGet, "/api/v1/cpo/cow/price-sheets/00000000-0000-0000-0000-000000000001/versions"},
		{http.MethodPost, "/api/v1/cpo/cow/price-sheets/00000000-0000-0000-0000-000000000001/status"},
		{http.MethodGet, "/api/v1/cpo/cow/roaming-policy"},
		{http.MethodPut, "/api/v1/cpo/cow/roaming-policy"},
		{http.MethodGet, "/api/v1/cpo/cow/zones/00000000-0000-0000-0000-000000000001/roaming-policy"},
		{http.MethodPut, "/api/v1/cpo/cow/zones/00000000-0000-0000-0000-000000000001/roaming-policy"},
		{http.MethodPost, "/api/v1/cpo/cow/zones/00000000-0000-0000-0000-000000000001/roaming-policy/status"},
		{http.MethodGet, "/api/v1/cpo/cow/roaming-policies/00000000-0000-0000-0000-000000000001/versions"},
		{http.MethodGet, "/api/v1/cpo/integrations/RAZORPAY"},
		{http.MethodPut, "/api/v1/cpo/integrations/RAZORPAY"},
		{http.MethodDelete, "/api/v1/cpo/integrations/RAZORPAY"},
		{http.MethodGet, "/api/v1/cpo/admin/profile"},
		{http.MethodPatch, "/api/v1/cpo/admin/profile"},
		{http.MethodGet, "/api/v1/cpo/organization"},
		{http.MethodGet, "/api/v1/cpo/users/00000000-0000-0000-0000-000000000001"},
		{http.MethodPost, "/api/v1/cpo/chargers"},
		{http.MethodGet, "/api/v1/cpo/chargers"},
		{http.MethodGet, "/api/v1/cpo/chargers/abc123"},
		{http.MethodGet, "/api/v1/cpo/chargers/abc123/image"},
		{http.MethodPatch, "/api/v1/cpo/chargers/abc123"},
		{http.MethodDelete, "/api/v1/cpo/chargers/abc123"},
		{http.MethodPost, "/api/v1/cpo/hubs"},
		{http.MethodGet, "/api/v1/cpo/hubs"},
		{http.MethodGet, "/api/v1/cpo/hubs/00000000-0000-0000-0000-000000000001"},
		{http.MethodPatch, "/api/v1/cpo/hubs/00000000-0000-0000-0000-000000000001"},
		{http.MethodDelete, "/api/v1/cpo/hubs/00000000-0000-0000-0000-000000000001"},
		{http.MethodPost, "/api/v1/cpo/hubs/00000000-0000-0000-0000-000000000001/chargers"},
		{http.MethodPost, "/api/v1/cpo/hubs/00000000-0000-0000-0000-000000000001/gst"},
		{http.MethodGet, "/api/v1/cpo/hubs/00000000-0000-0000-0000-000000000001/gst"},
		{http.MethodPatch, "/api/v1/cpo/hubs/00000000-0000-0000-0000-000000000001/gst"},
		{http.MethodDelete, "/api/v1/cpo/hubs/00000000-0000-0000-0000-000000000001/gst"},
		{http.MethodPost, "/api/v1/cpo/hubs/00000000-0000-0000-0000-000000000001/tariffs"},
		{http.MethodGet, "/api/v1/cpo/hubs/00000000-0000-0000-0000-000000000001/tariffs"},
		{http.MethodGet, "/api/v1/cpo/hubs/00000000-0000-0000-0000-000000000001/tariffs/00000000-0000-0000-0000-000000000002"},
		{http.MethodPatch, "/api/v1/cpo/hubs/00000000-0000-0000-0000-000000000001/tariffs/00000000-0000-0000-0000-000000000002"},
		{http.MethodPost, "/api/v1/cpo/chargers/00000000-0000-0000-0000-000000000001/tariffs"},
		{http.MethodGet, "/api/v1/cpo/chargers/00000000-0000-0000-0000-000000000001/tariffs"},
		{http.MethodGet, "/api/v1/cpo/chargers/00000000-0000-0000-0000-000000000001/tariffs/00000000-0000-0000-0000-000000000002"},
		{http.MethodPatch, "/api/v1/cpo/chargers/00000000-0000-0000-0000-000000000001/tariffs/00000000-0000-0000-0000-000000000002"},
		{http.MethodPost, "/api/v1/cpo/user-groups"},
		{http.MethodGet, "/api/v1/cpo/user-groups"},
		{http.MethodGet, "/api/v1/cpo/user-groups/00000000-0000-0000-0000-000000000001"},
		{http.MethodPatch, "/api/v1/cpo/user-groups/00000000-0000-0000-0000-000000000001"},
		{http.MethodDelete, "/api/v1/cpo/user-groups/00000000-0000-0000-0000-000000000001"},
		{http.MethodPost, "/api/v1/cpo/user-groups/00000000-0000-0000-0000-000000000001/tariffs"},
		{http.MethodGet, "/api/v1/cpo/user-groups/00000000-0000-0000-0000-000000000001/tariffs"},
		{http.MethodGet, "/api/v1/cpo/user-groups/00000000-0000-0000-0000-000000000001/tariffs/00000000-0000-0000-0000-000000000002"},
		{http.MethodPatch, "/api/v1/cpo/user-groups/00000000-0000-0000-0000-000000000001/tariffs/00000000-0000-0000-0000-000000000002"},
		{http.MethodPost, "/api/v1/cpo/gsts"},
		{http.MethodGet, "/api/v1/cpo/gsts"},
		{http.MethodGet, "/api/v1/cpo/gsts/00000000-0000-0000-0000-000000000001"},
		{http.MethodPatch, "/api/v1/cpo/gsts/00000000-0000-0000-0000-000000000001"},
		{http.MethodGet, "/api/v1/cpo/cow/roaming/bookings"},
		{http.MethodGet, "/api/v1/cpo/cow/roaming/bookings/00000000-0000-0000-0000-000000000001"},
		{http.MethodGet, "/api/v1/cpo/cow/roaming/bookings/00000000-0000-0000-0000-000000000001/van-choices"},
		{http.MethodPost, "/api/v1/cpo/cow/roaming/bookings/00000000-0000-0000-0000-000000000001/assign"},
		{http.MethodPost, "/api/v1/cpo/cow/roaming/bookings/00000000-0000-0000-0000-000000000001/reassign"},
		{http.MethodPost, "/api/v1/cpo/cow/roaming/bookings/00000000-0000-0000-0000-000000000001/cancel"},
		{http.MethodGet, "/api/v1/cpo/cow/roaming/problems"},
		{http.MethodGet, "/api/v1/cpo/cow/roaming/driver-offer-counts"},
		{http.MethodGet, "/api/v1/cpo/cow/roaming/driver-offers"},
		{http.MethodGet, "/api/v1/cpo/cow/van-board"},
		{http.MethodGet, "/api/v1/cpo/cow/driver-board"},
		{http.MethodGet, "/api/v1/cpo/activity-log"},
		{http.MethodGet, "/api/v1/cpo/cow/roaming-settings"},
		{http.MethodPut, "/api/v1/cpo/cow/roaming-settings"},
		{http.MethodGet, "/api/v1/cpo/cow/zones/00000000-0000-0000-0000-000000000001/roaming-settings"},
		{http.MethodPut, "/api/v1/cpo/cow/zones/00000000-0000-0000-0000-000000000001/roaming-settings"},
		{http.MethodGet, "/api/v1/cpo/cow/roaming-settings/00000000-0000-0000-0000-000000000001/versions"},
		{http.MethodPost, "/api/v1/cpo/customers/00000000-0000-0000-0000-000000000001/wallet-adjustments"},
		{http.MethodPost, "/api/v1/cpo/customers/00000000-0000-0000-0000-000000000001/block"},
		{http.MethodPost, "/api/v1/cpo/customers/00000000-0000-0000-0000-000000000001/unblock"},
		{http.MethodGet, "/api/v1/cpo/analytics/overview"},
		{http.MethodGet, "/api/v1/cpo/analytics/trends"},
		{http.MethodGet, "/api/v1/cpo/analytics/chargers"},
		{http.MethodGet, "/api/v1/cpo/analytics/hubs"},
		{http.MethodGet, "/api/v1/cpo/analytics/busiest-hours"},
		{http.MethodGet, "/api/v1/cpo/analytics/uptime"},
		{http.MethodGet, "/api/v1/cpo/analytics/customers"},
		{http.MethodGet, "/api/v1/cpo/analytics/money"},
		{http.MethodGet, "/api/v1/cpo/analytics/vans"},
		{http.MethodGet, "/api/v1/cpo/reports/charging-sessions/download"},
		{http.MethodGet, "/api/v1/cpo/charging-sessions/00000000-0000-0000-0000-000000000001/debit-notes/00000000-0000-0000-0000-000000000002"},
		{http.MethodGet, "/api/v1/cpo/charging-sessions/00000000-0000-0000-0000-000000000001/credit-notes/00000000-0000-0000-0000-000000000002"},
		{http.MethodGet, "/api/v1/cpo/cow/roaming/bookings/00000000-0000-0000-0000-000000000001/debit-notes/00000000-0000-0000-0000-000000000002"},
		{http.MethodGet, "/api/v1/cpo/cow/roaming/bookings/00000000-0000-0000-0000-000000000001/credit-notes/00000000-0000-0000-0000-000000000002"},
		{http.MethodGet, "/api/v1/cpo/notification-rules"},
		{http.MethodPut, "/api/v1/cpo/notification-rules/charging_started"},
		{http.MethodGet, "/api/v1/cpo/office-messages"},
		{http.MethodPost, "/api/v1/cpo/office-messages/00000000-0000-0000-0000-000000000001/read"},
		{http.MethodPost, "/api/v1/cpo/office-messages/read-all"},
		{http.MethodGet, "/api/v1/cpo/notification-choices"},
		{http.MethodPut, "/api/v1/cpo/notification-choices/daily_summary"},
		{http.MethodGet, "/api/v1/cpo/customer-news"},
		{http.MethodPost, "/api/v1/cpo/customer-news"},
		{http.MethodPost, "/api/v1/cpo/customer-news/count"},
		{http.MethodGet, "/api/v1/cpo/customer-news/00000000-0000-0000-0000-000000000001"},
		{http.MethodPut, "/api/v1/cpo/customer-news/00000000-0000-0000-0000-000000000001"},
		{http.MethodPost, "/api/v1/cpo/customer-news/00000000-0000-0000-0000-000000000001/cancel"},
		{http.MethodGet, "/api/v1/cpo/mailbox"},
		{http.MethodPut, "/api/v1/cpo/mailbox"},
		{http.MethodPost, "/api/v1/cpo/mailbox/test"},
		{http.MethodDelete, "/api/v1/cpo/mailbox"},
		{http.MethodGet, "/api/v1/cpo/browser-popups/key"},
		{http.MethodPost, "/api/v1/cpo/browser-popups/subscribe"},
		{http.MethodPost, "/api/v1/cpo/browser-popups/unsubscribe"},
		{http.MethodGet, "/api/v1/app/me"},
		{http.MethodPatch, "/api/v1/app/profile"},
		{http.MethodPost, "/api/v1/app/vehicles"},
		{http.MethodGet, "/api/v1/app/vehicles"},
		{http.MethodGet, "/api/v1/app/vehicles/00000000-0000-0000-0000-000000000001"},
		{http.MethodPatch, "/api/v1/app/vehicles/00000000-0000-0000-0000-000000000001"},
		{http.MethodDelete, "/api/v1/app/vehicles/00000000-0000-0000-0000-000000000001"},
		{http.MethodGet, "/api/v1/app/hubs"},
		{http.MethodGet, "/api/v1/app/hubs/00000000-0000-0000-0000-000000000001"},
		{http.MethodGet, "/api/v1/app/hubs/00000000-0000-0000-0000-000000000001/price"},
		{http.MethodGet, "/api/v1/app/chargers"},
		{http.MethodGet, "/api/v1/app/chargers/locations"},
		{http.MethodGet, "/api/v1/app/chargers/abc123"},
		{http.MethodGet, "/api/v1/app/chargers/abc123/image"},
		{http.MethodGet, "/api/v1/app/chargers/abc123/price"},
		{http.MethodGet, "/api/v1/app/wallet"},
		{http.MethodGet, "/api/v1/app/wallet/transactions"},
		{http.MethodPost, "/api/v1/app/wallet/recharge/orders"},
		{http.MethodPost, "/api/v1/app/wallet/recharge/verify"},
		{http.MethodGet, "/api/v1/app/favorites"},
		{http.MethodPut, "/api/v1/app/favorite-hubs/00000000-0000-0000-0000-000000000001"},
		{http.MethodDelete, "/api/v1/app/favorite-hubs/00000000-0000-0000-0000-000000000001"},
		{http.MethodPut, "/api/v1/app/favorite-chargers/abc123"},
		{http.MethodDelete, "/api/v1/app/favorite-chargers/abc123"},
		{http.MethodGet, "/api/v1/app/auth/sessions"},
		{http.MethodDelete, "/api/v1/app/auth/sessions/00000000-0000-0000-0000-000000000001"},
		{http.MethodPost, "/api/v1/app/auth/logout"},
		{http.MethodPost, "/api/v1/app/auth/logout-all"},
		{http.MethodPost, "/api/v1/app/auth/password/change"},
	}
	for _, route := range protected {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(
			route.method,
			route.path,
			bytes.NewBufferString(`{}`),
		)
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Errorf(
				"%s %s got status %d, want 401",
				route.method,
				route.path,
				recorder.Code,
			)
		}
	}

	// Driver self-signup, the Driver application and the CPO application
	// review were removed (CPO-managed onboarding); they must stay gone.
	removed := []struct{ method, path string }{
		{http.MethodPost, "/api/v1/driver/auth/signup"},
		{http.MethodPost, "/api/v1/driver/auth/signup/verify"},
		{http.MethodPost, "/api/v1/driver/auth/signup/resend"},
		{http.MethodGet, "/api/v1/driver/application"},
		{http.MethodPut, "/api/v1/driver/application"},
		{http.MethodPost, "/api/v1/driver/application/submit"},
		{http.MethodPost, "/api/v1/driver/application/withdraw"},
		{http.MethodGet, "/api/v1/driver/application/history"},
		{http.MethodGet, "/api/v1/driver/application/documents"},
		{http.MethodPut, "/api/v1/driver/application/documents/PAN"},
		{http.MethodDelete, "/api/v1/driver/application/documents/PAN"},
		{http.MethodGet, "/api/v1/driver/application/documents/PAN/files/front"},
		{http.MethodGet, "/api/v1/cpo/cow/driver-applications"},
		{http.MethodGet, "/api/v1/cpo/cow/driver-applications/00000000-0000-0000-0000-000000000001"},
		{http.MethodPost, "/api/v1/cpo/cow/driver-applications/00000000-0000-0000-0000-000000000001/start-review"},
		{http.MethodPost, "/api/v1/cpo/cow/driver-applications/00000000-0000-0000-0000-000000000001/request-changes"},
		{http.MethodPost, "/api/v1/cpo/cow/driver-applications/00000000-0000-0000-0000-000000000001/approve"},
		{http.MethodPost, "/api/v1/cpo/cow/driver-applications/00000000-0000-0000-0000-000000000001/reject"},
		{http.MethodGet, "/api/v1/cpo/cow/driver-applications/00000000-0000-0000-0000-000000000001/documents/PAN/files/front"},
		{http.MethodPost, "/api/v1/cpo/cow/driver-applications/00000000-0000-0000-0000-000000000001/documents/PAN/verify"},
		{http.MethodPost, "/api/v1/cpo/cow/driver-applications/00000000-0000-0000-0000-000000000001/documents/PAN/reject"},
	}
	for _, route := range removed {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(route.method, route.path, bytes.NewBufferString(`{}`)))
		if recorder.Code != http.StatusNotFound {
			t.Errorf("removed %s %s got status %d, want 404", route.method, route.path, recorder.Code)
		}
	}

	public := []string{
		"/api/v1/auth/login",
		"/api/v1/auth/2fa/verify",
		"/api/v1/auth/2fa/resend",
		"/api/v1/auth/refresh",
		"/api/v1/auth/password/forgot",
		"/api/v1/auth/password/reset",
		"/api/v1/app/auth/signup",
		"/api/v1/app/auth/signup/verify",
		"/api/v1/app/auth/signup/resend",
		"/api/v1/app/auth/login",
		"/api/v1/app/auth/login/verify",
		"/api/v1/app/auth/login/resend",
		"/api/v1/app/auth/refresh",
		"/api/v1/app/auth/password/forgot",
		"/api/v1/app/auth/password/reset/resend",
		"/api/v1/app/auth/password/reset",
	}
	for _, path := range public {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(
			http.MethodPost,
			path,
			bytes.NewBufferString(`{`),
		)
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest {
			t.Errorf("POST %s got status %d, want 400", path, recorder.Code)
		}
		if recorder.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("POST %s did not set no-store", path)
		}
	}
}

func TestRetiredBillingAndDormantEntitlementRoutesAreNotRegistered(t *testing.T) {
	t.Parallel()

	router := newCredentialRouteTestRouter(t)
	routes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/billing-account"},
		{http.MethodGet, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/invoices"},
		{http.MethodGet, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/payments"},
		{http.MethodGet, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/billing-timeline"},
		{http.MethodGet, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/entitlements"},
		{http.MethodPut, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/entitlement-overrides/chargers.manage"},
		{http.MethodDelete, "/api/v1/platform/cpos/00000000-0000-0000-0000-000000000001/entitlement-overrides/chargers.manage"},
	}
	for _, route := range routes {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(route.method, route.path, nil)
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusNotFound {
			t.Errorf(
				"%s %s got status %d, want 404",
				route.method,
				route.path,
				recorder.Code,
			)
		}
	}
}

func TestTenantOrganizationProfileIsNotRegistered(t *testing.T) {
	t.Parallel()

	router := newCredentialRouteTestRouter(t)
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(method, "/api/v1/cpo/profile", nil)
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusNotFound {
			t.Errorf(
				"%s /api/v1/cpo/profile got status %d, want 404",
				method,
				recorder.Code,
			)
		}
	}
}

func newCredentialRouteTestRouter(t *testing.T) *gin.Engine {
	t.Helper()
	return newCredentialRouteTestRouterWithLog(t, io.Discard, false)
}

func newCredentialRouteTestRouterWithLog(
	t *testing.T,
	requestLogWriter io.Writer,
	debugLogging bool,
) *gin.Engine {
	t.Helper()
	tokenManager, err := security.NewTokenManager(
		"routes-test",
		"routes-test-api",
		15*time.Minute,
		[]byte(strings.Repeat("s", 32)),
		[]byte(strings.Repeat("e", 32)),
	)
	if err != nil {
		t.Fatalf("create token manager: %v", err)
	}
	mailBox, err := security.NewSecretBox(
		"routes-test-v1",
		[]byte(strings.Repeat("m", 32)),
	)
	if err != nil {
		t.Fatalf("create mail secret box: %v", err)
	}
	authService, err := auth.NewService(
		nil,
		config.Auth{
			AccessTTL:         15 * time.Minute,
			SessionTTL:        24 * time.Hour,
			OTPExpiry:         10 * time.Minute,
			OTPResendCooldown: time.Minute,
			OTPHMACKey:        []byte(strings.Repeat("o", 32)),
			LoginMaxAttempts:  5,
			LoginLockDuration: 15 * time.Minute,
			RateLimitWindow:   15 * time.Minute,
			RateLimitMax:      20,
		},
		false,
		cmsmail.NewOutbox(mailBox),
		tokenManager,
	)
	if err != nil {
		t.Fatalf("create auth service: %v", err)
	}
	credentialBox, err := security.NewSecretBox(
		"routes-test-v1",
		[]byte(strings.Repeat("c", 32)),
	)
	if err != nil {
		t.Fatalf("create credential secret box: %v", err)
	}
	customerAuthService, err := customerauth.NewService(
		nil, config.Auth{}, false, cmsmail.NewOutbox(mailBox), tokenManager,
	)
	if err != nil {
		t.Fatalf("create customer auth service: %v", err)
	}
	router := New(
		pingerStub{},
		authService,
		customerAuthService,
		cpo.NewService(nil, cmsmail.NewOutbox(mailBox), true, "dummy.connection.url"),
		integrations.NewService(nil, credentialBox),
		platformops.NewService(nil, config.Platform{}),
		subscriptions.NewService(nil, nil),
		support.NewService(nil),
		true,
		true,
		requestLogWriter,
		debugLogging,
		superadmin.NewService(nil, nil, cmsmail.NewOutbox(mailBox), false),
	)
	driverAuthService, err := driverauth.NewService(
		nil, config.Auth{}, false, cmsmail.NewOutbox(mailBox), tokenManager,
	)
	if err != nil {
		t.Fatalf("create driver auth service: %v", err)
	}
	dutyService := driverduty.NewService(nil)
	RegisterDriverRoutes(router, driverAuthService, dutyService)
	RegisterDriverStreamRoutes(router, driverAuthService, operationalrealtime.New(nil, config.Platform{}),
		func(context.Context, uuid.UUID, uuid.UUID) (map[notify.Topic]bool, error) { return nil, nil })
	RegisterCPODutyRoutes(router, authService, dutyService)
	fleetService := cowfleet.NewService(nil)
	RegisterCPOFleetRoutes(router, authService, fleetService)
	RegisterCPOPricingRoutes(router, authService, cowpricing.NewService(nil))
	RegisterDriverFleetRoutes(router, driverAuthService, fleetService)
	roamingService := roaming.NewService(nil, nil, customerAuthService, config.Roaming{})
	RegisterRoamingRoutes(router, customerAuthService, driverAuthService, roamingService)
	RegisterCPORoamingRoutes(router, authService, roamingService)
	RegisterCPONotificationCenterRoutes(router, authService, &notifysettings.Service{}, &office.Service{}, &broadcast.Service{}, &cpomailbox.Service{}, &webpush.Service{})
	RegisterCPOCustomerAccountRoutes(router, authService, walletadjust.NewService(nil), customerblock.NewService(nil))
	RegisterCPOAnalyticsRoutes(router, authService, cpoanalytics.NewService(nil))
	RegisterCPOBoardRoutes(router, authService, cowboard.NewService(nil, fleetService))
	RegisterCPOActivityRoutes(router, authService, activity.NewService(nil))
	RegisterNotificationRoutes(router, customerAuthService, driverAuthService, inbox.NewService(nil), notifysettings.NewService(nil, nil))
	return router
}

func TestDebugRequestLoggerIncludesHandledAuthenticationFailure(t *testing.T) {
	var output bytes.Buffer
	router := newCredentialRouteTestRouterWithLog(t, &output, true)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)

	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", recorder.Code)
	}
	if _, err := uuid.Parse(recorder.Header().Get("X-Request-ID")); err != nil {
		t.Fatalf("response request ID is not a UUID: %v", err)
	}
	lines := bytes.Split(bytes.TrimSpace(output.Bytes()), []byte("\n"))
	if len(lines) != 3 {
		t.Fatalf("log lines = %d, want start, handled error, and completion\n%s", len(lines), output.String())
	}
	var handled map[string]any
	if err := json.Unmarshal(lines[1], &handled); err != nil {
		t.Fatalf("decode handled-error log: %v", err)
	}
	if handled["event"] != "http_error_handled" ||
		handled["component"] != "auth" ||
		handled["status"] != float64(http.StatusUnauthorized) ||
		handled["error_code"] != "unauthorized" ||
		handled["error_type"] != "*auth.APIError" ||
		handled["error_class"] != "application" {
		t.Fatalf("unexpected handled authentication log: %#v", handled)
	}
	var record map[string]any
	if err := json.Unmarshal(lines[2], &record); err != nil {
		t.Fatalf("decode request log: %v", err)
	}
	if record["route"] != "/api/v1/auth/me" ||
		record["status"] != float64(http.StatusUnauthorized) ||
		record["error_code"] != "unauthorized" {
		t.Fatalf("unexpected authentication request log: %#v", record)
	}
}

func TestPermissiveCORSAllowsRemoteBrowserPreflight(t *testing.T) {
	t.Parallel()

	router := newCredentialRouteTestRouter(t)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodOptions, "/api/v1/app/auth/login", nil)
	request.Header.Set("Origin", "http://192.0.2.10:5173")
	request.Header.Set("Access-Control-Request-Method", http.MethodPost)
	request.Header.Set(
		"Access-Control-Request-Headers",
		"authorization,content-type,x-cpo-app-id,x-client-version",
	)

	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusNoContent {
		t.Fatalf("preflight got status %d, want 204", recorder.Code)
	}
	if got := recorder.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("allow origin = %q, want *", got)
	}
	if got := recorder.Header().Get("Access-Control-Allow-Headers"); got !=
		"authorization,content-type,x-cpo-app-id,x-client-version" {
		t.Errorf("allow headers = %q, want requested headers", got)
	}
	if got := recorder.Header().Get("Access-Control-Expose-Headers"); got != "X-Request-ID" {
		t.Errorf("expose headers = %q, want X-Request-ID", got)
	}
}

func TestDisabledCORSDoesNotAddCrossOriginHeaders(t *testing.T) {
	t.Parallel()

	router := gin.New()
	router.Use(permissiveCORSMiddleware(false))
	router.GET("/test", func(ctx *gin.Context) {
		ctx.Status(http.StatusNoContent)
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/test", nil)
	request.Header.Set("Origin", "http://192.0.2.10:5173")
	router.ServeHTTP(recorder, request)

	if got := recorder.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("disabled CORS set allow origin %q", got)
	}
}

func TestOpenAPIContractMatchesRuntimeRoutesAndServesUI(t *testing.T) {
	t.Parallel()

	loader := openapi3.NewLoader()
	document, err := loader.LoadFromData(apidocs.Specification())
	if err != nil {
		t.Fatalf("parse embedded OpenAPI contract: %v", err)
	}
	if err := document.Validate(context.Background()); err != nil {
		t.Fatalf("validate embedded OpenAPI contract: %v", err)
	}

	router := newCredentialRouteTestRouter(t)
	runtimeOperations := make(map[string]struct{})
	parameter := regexp.MustCompile(`:([A-Za-z0-9_]+)`)
	for _, route := range router.Routes() {
		if route.Path == "/openapi.yaml" ||
			route.Path == "/docs" ||
			strings.HasPrefix(route.Path, "/docs/") {
			continue
		}
		path := parameter.ReplaceAllString(route.Path, `{$1}`)
		runtimeOperations[route.Method+" "+path] = struct{}{}
	}

	specOperations := make(map[string]struct{})
	for path, item := range document.Paths.Map() {
		operations := map[string]bool{
			http.MethodGet:    item.Get != nil,
			http.MethodPost:   item.Post != nil,
			http.MethodPut:    item.Put != nil,
			http.MethodDelete: item.Delete != nil,
			http.MethodPatch:  item.Patch != nil,
		}
		for method, present := range operations {
			if present {
				specOperations[method+" "+path] = struct{}{}
			}
		}
	}
	if difference := operationDifference(runtimeOperations, specOperations); len(difference) > 0 {
		t.Fatalf("runtime routes missing from OpenAPI: %s", strings.Join(difference, ", "))
	}
	if difference := operationDifference(specOperations, runtimeOperations); len(difference) > 0 {
		t.Fatalf("OpenAPI operations missing from runtime: %s", strings.Join(difference, ", "))
	}

	tests := []struct {
		path       string
		wantStatus int
		contains   string
	}{
		{"/openapi.yaml", http.StatusOK, "openapi: 3.1.0"},
		{"/docs", http.StatusTemporaryRedirect, ""},
		{"/docs/", http.StatusOK, "Swagger UI"},
		{"/docs/specs/cpo.yaml", http.StatusOK, "openapi: 3.1.0"},
	}
	for _, test := range tests {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, test.path, nil)
		router.ServeHTTP(recorder, request)
		if recorder.Code != test.wantStatus {
			t.Errorf("GET %s got status %d, want %d", test.path, recorder.Code, test.wantStatus)
		}
		if test.contains != "" && !strings.Contains(recorder.Body.String(), test.contains) {
			t.Errorf("GET %s response did not contain %q", test.path, test.contains)
		}
	}
}

func TestCPOOpenAPISecurityRequiresBearerAndMatchingAppID(t *testing.T) {
	t.Parallel()

	loader := openapi3.NewLoader()
	document, err := loader.LoadFromData(apidocs.Specification())
	if err != nil {
		t.Fatalf("parse embedded OpenAPI contract: %v", err)
	}
	for path, item := range document.Paths.Map() {
		if !strings.HasPrefix(path, "/api/v1/cpo/") {
			continue
		}
		operations := map[string]*openapi3.Operation{
			http.MethodGet: item.Get, http.MethodPost: item.Post, http.MethodPut: item.Put,
			http.MethodPatch: item.Patch, http.MethodDelete: item.Delete,
		}
		for method, operation := range operations {
			if operation == nil {
				continue
			}
			if operation.Security == nil || len(*operation.Security) != 1 {
				t.Errorf("%s %s security = %#v, want one AND requirement", method, path, operation.Security)
				continue
			}
			requirement := (*operation.Security)[0]
			if len(requirement) != 2 || requirement["BearerAuth"] == nil || requirement["CPOAppID"] == nil {
				t.Errorf("%s %s security = %#v, want BearerAuth AND CPOAppID", method, path, requirement)
			}
		}
	}
}

func operationDifference(left, right map[string]struct{}) []string {
	result := make([]string, 0)
	for operation := range left {
		if _, exists := right[operation]; !exists {
			result = append(result, operation)
		}
	}
	sort.Strings(result)
	return result
}

func (stub pingerStub) PingContext(context.Context) error {
	return stub.err
}

func TestHealthRoutes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		pinger     DatabasePinger
		path       string
		wantStatus int
	}{
		{
			name:       "live process",
			pinger:     pingerStub{},
			path:       "/health/live",
			wantStatus: http.StatusOK,
		},
		{
			name:       "ready database",
			pinger:     pingerStub{},
			path:       "/health/ready",
			wantStatus: http.StatusOK,
		},
		{
			name:       "unavailable database",
			pinger:     pingerStub{err: errors.New("database unavailable")},
			path:       "/health/ready",
			wantStatus: http.StatusServiceUnavailable,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			New(test.pinger, nil, nil, nil, nil, nil, nil, nil, false, false, io.Discard, false).
				ServeHTTP(recorder, request)

			if recorder.Code != test.wantStatus {
				t.Fatalf("got status %d, want %d", recorder.Code, test.wantStatus)
			}
		})
	}
}

func TestAPIDocumentationRoutesCanBeDisabled(t *testing.T) {
	t.Parallel()

	router := New(pingerStub{}, nil, nil, nil, nil, nil, nil, nil, false, false, io.Discard, false)
	for _, path := range []string{"/docs", "/docs/", "/docs/specs/cpo.yaml", "/openapi.yaml"} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusNotFound {
			t.Errorf("GET %s got status %d, want 404", path, recorder.Code)
		}
	}

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/health/live", nil)
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Errorf("health route got status %d with docs disabled, want 200", recorder.Code)
	}
}

func TestAdministrativeLoginOpenAPIUsesAppIDHeader(t *testing.T) {
	document, err := openapi3.NewLoader().LoadFromData(apidocs.Specification())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CPOLoginRequest", "PlatformLoginRequest"} {
		schema := document.Components.Schemas[name].Value
		if len(schema.Properties) != 3 || len(schema.Required) != 3 || schema.Properties["cpo_id"] != nil {
			t.Fatalf("%s must accept only email, password and scope", name)
		}
		if schema.AdditionalProperties.Has == nil || *schema.AdditionalProperties.Has {
			t.Fatalf("%s must reject unknown fields", name)
		}
	}
	operation := document.Paths.Value("/api/v1/auth/login").Post
	for _, parameter := range operation.Parameters {
		p := parameter.Value
		if p.Name == "X-CPO-App-ID" && p.In == "header" && !p.Required && p.Schema.Value.Pattern == "^[a-z0-9_-]{16,100}$" {
			return
		}
	}
	t.Fatal("login must document the scope-dependent App-ID header")
}

func TestChargerOperationOpenAPIIncludesDurableDispatchStates(t *testing.T) {
	document, err := openapi3.NewLoader().LoadFromData(apidocs.Specification())
	if err != nil {
		t.Fatal(err)
	}
	check := func(values []any) {
		t.Helper()
		for _, wanted := range []string{"PERSISTED", "DISPATCH_CLAIMED", "DELIVERY_ATTEMPTED", "HAL_ACCEPTED", "OCPP_CONFIRMED", "RECONCILIATION_REQUIRED", "CONFIRMED_ABSENT"} {
			found := false
			for _, value := range values {
				if value == wanted {
					found = true
				}
			}
			if !found {
				t.Errorf("missing operation state %s", wanted)
			}
		}
	}
	for _, name := range []string{"ChargerOperationResponse", "ChargerOperationHistoryItem"} {
		check(document.Components.Schemas[name].Value.Properties["state"].Value.Enum)
	}
	for _, parameter := range document.Paths.Value("/api/v1/cpo/operations/charger-operations").Get.Parameters {
		if parameter.Value.Name == "state" {
			check(parameter.Value.Schema.Value.Enum)
			return
		}
	}
	t.Fatal("operation history state filter missing")
}
