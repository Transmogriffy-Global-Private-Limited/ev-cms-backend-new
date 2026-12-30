package routes

import (
	"context"
	"fmt"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/inbox"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/notifysettings"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/office"
	"io"
	"net/http"
	"time"

	apidocs "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/docs/contracts/openapi"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/activity"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/broadcast"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/chargingtrace"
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
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/halops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/integrations"
	cmsmiddleware "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/middleware"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/platformops"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/roaming"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/subscriptions"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/superadmin"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/support"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/walletadjust"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/webpush"
	"github.com/gin-gonic/gin"
)

type DatabasePinger interface {
	PingContext(context.Context) error
}

// trustLoopbackProxy makes ClientIP the visitor's own address. The web server
// runs on the same machine and appends the visitor to X-Forwarded-For, so that
// header is believed only when the connection comes from loopback, and only its
// last address that is not loopback. Every other forwarding header can be set
// by the visitor and is ignored.
func trustLoopbackProxy(router *gin.Engine) {
	router.RemoteIPHeaders = []string{"X-Forwarded-For"}
	if err := router.SetTrustedProxies([]string{"127.0.0.1", "::1"}); err != nil {
		panic(fmt.Sprintf("trust loopback proxy: %v", err))
	}
}

func New(
	database DatabasePinger,
	authService *auth.Service,
	customerAuthService *customerauth.Service,
	cpoService *cpo.Service,
	integrationService *integrations.Service,
	platformService *platformops.Service,
	subscriptionService *subscriptions.Service,
	supportService *support.Service,
	corsAllowAll bool,
	apiDocsEnabled bool,
	requestLogWriter io.Writer,
	debugLogging bool,
	superadminServices ...*superadmin.Service,
) *gin.Engine {
	router := gin.New()
	router.Use(cmsmiddleware.RequestLogger(requestLogWriter, debugLogging))
	router.Use(cmsmiddleware.Recovery(requestLogWriter))
	router.Use(permissiveCORSMiddleware(corsAllowAll))
	trustLoopbackProxy(router)
	if apiDocsEnabled {
		apidocs.Register(router)
	}

	router.GET("/health/live", func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	router.GET("/health/ready", func(ctx *gin.Context) {
		pingContext, cancel := context.WithTimeout(ctx.Request.Context(), 2*time.Second)
		defer cancel()

		if database == nil || database.PingContext(pingContext) != nil {
			ctx.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready"})
			return
		}
		if platformService != nil {
			ready, err := platformService.RequiredWorkersReady(pingContext)
			if err != nil || !ready {
				ctx.JSON(
					http.StatusServiceUnavailable,
					gin.H{"status": "not_ready"},
				)
				return
			}
		}
		ctx.JSON(http.StatusOK, gin.H{"status": "ready"})
	})

	if authService != nil {
		auth.RegisterRoutes(router.Group("/api/v1/auth"), authService)
	}
	if customerAuthService != nil {
		customerauth.RegisterRoutes(router.Group("/api/v1/app"), customerAuthService)
		halops.RegisterFactRoutes(router.Group("/v1"), customerAuthService.HALFactIngestor())
		chargingtrace.RegisterIngressRoutes(router.Group("/v1"), customerAuthService.HALTraceIngestor())
	}
	if authService != nil && cpoService != nil {
		cpo.RegisterPlatformRoutes(
			router.Group("/api/v1/platform/cpos"),
			authService,
			cpoService,
		)
	}
	if authService != nil && cpoService != nil {
		cpo.RegisterCPORoutes(
			router.Group("/api/v1/cpo"),
			authService,
			cpoService,
		)
	}
	if authService != nil && integrationService != nil {
		integrations.RegisterRoutes(
			router.Group("/api/v1/cpo/integrations"),
			authService,
			integrationService,
		)
	}
	if authService != nil && platformService != nil {
		platformops.RegisterRoutes(
			router.Group("/api/v1/platform"),
			authService,
			platformService,
		)
	}
	if authService != nil && subscriptionService != nil {
		subscriptions.RegisterRoutes(
			router.Group("/api/v1/platform"),
			authService,
			subscriptionService,
		)
	}
	if authService != nil && len(superadminServices) > 0 && superadminServices[0] != nil {
		superadmin.RegisterRoutes(
			router.Group("/api/v1/platform"), authService, superadminServices[0],
		)
		superadmin.RegisterCPONotificationRoutes(
			router.Group("/api/v1/cpo"), authService, superadminServices[0],
		)
	}
	if authService != nil && supportService != nil {
		support.RegisterCPORoutes(router.Group("/api/v1/cpo/support"), authService, supportService)
		support.RegisterCPOCustomerRoutes(router.Group("/api/v1/cpo/customer-support/tickets"), authService, supportService)
		support.RegisterPlatformRoutes(router.Group("/api/v1/platform/support/tickets"), authService, supportService)
	}
	if customerAuthService != nil && supportService != nil {
		support.RegisterCustomerRoutes(router.Group("/api/v1/app"), customerAuthService, supportService)
	}
	return router
}

// RegisterDriverRoutes mounts the CoW Driver plane (login, recovery and duty)
// on an engine built by New. It is separate so New's long-standing signature
// stays unchanged. Drivers are created by CPO staff; there is no Driver
// signup or application route.
func RegisterDriverRoutes(router *gin.Engine, driverAuthService *driverauth.Service, dutyService *driverduty.Service) {
	if router == nil || driverAuthService == nil {
		return
	}
	group := router.Group("/api/v1/driver")
	driverauth.RegisterRoutes(group, driverAuthService)
	if dutyService != nil {
		driverduty.RegisterDriverRoutes(group, driverAuthService, dutyService)
	}
}

// RegisterDriverStreamRoutes mounts the Driver live stream
// (GET /api/v1/driver/realtime/stream): the Driver's own CoW messages.
func RegisterDriverStreamRoutes(router *gin.Engine, driverAuthService *driverauth.Service, feed driverduty.DriverFeed, muted driverduty.MutedTopics) {
	if router == nil || driverAuthService == nil || feed == nil || muted == nil {
		return
	}
	driverduty.RegisterDriverStream(router.Group("/api/v1/driver"), driverAuthService, feed, muted)
}

// RegisterCPODutyRoutes mounts the CPO-side CoW Driver roster, duty, and
// duty-policy routes under /api/v1/cpo/cow.
func RegisterCPODutyRoutes(router *gin.Engine, authService *auth.Service, dutyService *driverduty.Service) {
	if router == nil || authService == nil || dutyService == nil {
		return
	}
	driverduty.RegisterCPORoutes(router.Group("/api/v1/cpo/cow"), authService, dutyService)
}

// RegisterCPOFleetRoutes mounts the CPO-side CoW fleet and Zone routes under
// /api/v1/cpo/cow using its own router.Group.
func RegisterCPOFleetRoutes(router *gin.Engine, authService *auth.Service, fleetService *cowfleet.Service) {
	if router == nil || authService == nil || fleetService == nil {
		return
	}
	cowfleet.RegisterCPORoutes(router.Group("/api/v1/cpo/cow"), authService, fleetService)
}

// RegisterCPOPricingRoutes mounts the CPO-side CoW Zone pricing and Roaming
// policy routes under /api/v1/cpo/cow using its own router.Group.
func RegisterCPOPricingRoutes(router *gin.Engine, authService *auth.Service, pricingService *cowpricing.Service) {
	if router == nil || authService == nil || pricingService == nil {
		return
	}
	cowpricing.RegisterCPORoutes(router.Group("/api/v1/cpo/cow"), authService, pricingService)
}

// RegisterDriverFleetRoutes mounts the Driver app's CoW Unit routes (Unit
// position and battery readings) under /api/v1/driver.
func RegisterDriverFleetRoutes(router *gin.Engine, driverAuthService *driverauth.Service, fleetService *cowfleet.Service) {
	if router == nil || driverAuthService == nil || fleetService == nil {
		return
	}
	cowfleet.RegisterDriverRoutes(router.Group("/api/v1/driver"), driverAuthService, fleetService)
}

// RegisterRoamingRoutes mounts the van booking routes: the customer ones
// under /api/v1/app/cow/roaming and the Driver ones under
// /api/v1/driver/roaming.
func RegisterRoamingRoutes(router *gin.Engine, customerAuthService *customerauth.Service, driverAuthService *driverauth.Service, roamingService *roaming.Service) {
	if router == nil || roamingService == nil {
		return
	}
	if customerAuthService != nil {
		roaming.RegisterCustomerRoutes(router.Group("/api/v1/app"), customerAuthService, roamingService)
	}
	if driverAuthService != nil {
		roaming.RegisterDriverRoutes(router.Group("/api/v1/driver"), driverAuthService, roamingService)
	}
}

// RegisterNotificationRoutes mounts the saved messages and the notification
// settings of the Customer app (/api/v1/app) and the Driver app
// (/api/v1/driver).
func RegisterNotificationRoutes(router *gin.Engine, customerAuthService *customerauth.Service, driverAuthService *driverauth.Service, inboxService *inbox.Service, settings *notifysettings.Service) {
	if router == nil || customerAuthService == nil || driverAuthService == nil || inboxService == nil || settings == nil {
		return
	}
	app, driver := router.Group("/api/v1/app"), router.Group("/api/v1/driver")
	inbox.RegisterCustomerRoutes(app, customerAuthService, inboxService)
	inbox.RegisterDriverRoutes(driver, driverAuthService, inboxService)
	notifysettings.RegisterCustomerRoutes(app, customerAuthService, settings)
	notifysettings.RegisterDriverRoutes(driver, driverAuthService, settings)
}

// RegisterCPORoamingRoutes mounts the CPO staff van booking office routes
// under /api/v1/cpo/cow/roaming using its own router.Group.
func RegisterCPORoamingRoutes(router *gin.Engine, authService *auth.Service, roamingService *roaming.Service) {
	if router == nil || authService == nil || roamingService == nil {
		return
	}
	roaming.RegisterCPORoutes(router.Group("/api/v1/cpo/cow/roaming"), authService, roamingService)
}

func RegisterCPOCustomerAccountRoutes(router *gin.Engine, authService *auth.Service, wallets *walletadjust.Service, blocks *customerblock.Service) {
	if router == nil || authService == nil || wallets == nil || blocks == nil {
		return
	}
	walletadjust.RegisterCPORoutes(router.Group("/api/v1/cpo"), authService, wallets)
	customerblock.RegisterCPORoutes(router.Group("/api/v1/cpo"), authService, blocks)
}

func RegisterCPOAnalyticsRoutes(router *gin.Engine, authService *auth.Service, service *cpoanalytics.Service) {
	if router == nil || authService == nil || service == nil {
		return
	}
	cpoanalytics.RegisterCPORoutes(router.Group("/api/v1/cpo/analytics"), authService, service)
	cpoanalytics.RegisterReportRoutes(router.Group("/api/v1/cpo/reports"), authService, service)
	cpoanalytics.RegisterAlertSettingsRoutes(router.Group("/api/v1/cpo/alert-settings"), authService, service)
}

func RegisterCPOBoardRoutes(router *gin.Engine, authService *auth.Service, service *cowboard.Service) {
	if router == nil || authService == nil || service == nil {
		return
	}
	cowboard.RegisterCPORoutes(router.Group("/api/v1/cpo/cow"), authService, service)
}

func RegisterCPOActivityRoutes(router *gin.Engine, authService *auth.Service, service *activity.Service) {
	if router == nil || authService == nil || service == nil {
		return
	}
	activity.RegisterCPORoutes(router.Group("/api/v1/cpo"), authService, service)
}

func RegisterCPONotificationCenterRoutes(
	router *gin.Engine,
	authService *auth.Service,
	rules *notifysettings.Service,
	officeService *office.Service,
	broadcastService *broadcast.Service,
	mailboxService *cpomailbox.Service,
	webPushService *webpush.Service,
) {
	if router == nil || authService == nil {
		return
	}
	notifysettings.RegisterCPORoutes(router.Group("/api/v1/cpo"), authService, rules)
	office.RegisterCPORoutes(router.Group("/api/v1/cpo"), authService, officeService)
	broadcast.RegisterCPORoutes(router.Group("/api/v1/cpo"), authService, broadcastService)
	cpomailbox.RegisterCPORoutes(router.Group("/api/v1/cpo"), authService, mailboxService)
	webpush.RegisterCPORoutes(router.Group("/api/v1/cpo"), authService, webPushService)
}
